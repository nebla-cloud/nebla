#!/bin/bash
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
apt="apt-get -y -o DPkg::Lock::Timeout=600"
get="curl -fsSL --retry 5"

# The address people open the app at: IPv4 if there is one.
addr=$(ip -4 route get 192.0.2.1 2>/dev/null | sed -n 's/.* src \([^ ]*\).*/\1/p')
[ -n "$addr" ] || addr=$(ip -6 route get 2001:db8::1 2>/dev/null | sed -n 's/.* src \([^ ]*\).*/\1/p')
[ -n "$addr" ] || { echo "this server has no address" >&2; exit 1; }
host=$addr
case $addr in *:*) host="[$addr]" ;; esac

# Keeps nginx's start page off the network until the app is ready.
systemctl mask --now nginx 2>/dev/null || true
$apt update
$apt install bzip2 ca-certificates curl openssl nginx mariadb-server php-cli php-fpm php-apcu php-bcmath php-curl php-gd php-gmp php-intl \
  php-mbstring php-mysql php-xml php-zip

# The web server's own user signs in to the database through its socket, so there is no password.
systemctl enable --now mariadb
mariadb <<'SQL'
CREATE DATABASE IF NOT EXISTS app CHARACTER SET utf8mb4;
CREATE USER IF NOT EXISTS 'www-data'@'localhost' IDENTIFIED VIA unix_socket;
GRANT ALL ON app.* TO 'www-data'@'localhost';
SQL

site=/var/www/nextcloud
occ() { runuser -u www-data -- php -d apc.enable_cli=1 -d memory_limit=512M "$site/occ" --no-interaction "$@"; }
if [ ! -e "$site/occ" ]; then
  work=$(mktemp -d /var/www/.nextcloud.XXXXXX)
  trap 'rm -rf "$work"' EXIT
  cd "$work"
  $get -O https://download.nextcloud.com/server/releases/latest.tar.bz2
  $get -O https://download.nextcloud.com/server/releases/latest.tar.bz2.sha256
  grep ' latest.tar.bz2$' latest.tar.bz2.sha256 | sha256sum -c -
  tar -xjf latest.tar.bz2
  chown -R www-data:www-data nextcloud
  mv nextcloud "$site"
  cd /
fi
install -d -m 0750 -o www-data -g www-data /var/lib/nextcloud
if ! occ status | grep -q 'installed: true'; then
  # The password must not reach the log: the inner shell reads it because runuser logs its own command line, and the pipe
  # is there because the journal keeps the command line of whatever prints to it.
  runuser -u www-data -- sh -c 'php -d apc.enable_cli=1 -d memory_limit=512M /var/www/nextcloud/occ --no-interaction maintenance:install \
    --database=mysql --database-name=app --database-user=www-data --database-pass= --database-host=localhost:/run/mysqld/mysqld.sock \
    --admin-user=admin --admin-pass="$NEBLA_APP_PASSWORD" --data-dir=/var/lib/nextcloud' 2>&1 | cat
fi
occ config:system:set trusted_domains 0 --value="$host"
occ config:system:set overwrite.cli.url --value="https://$host"
occ config:system:set memcache.local --value='\OC\Memcache\APCu'
occ background:cron

php=$(php -r 'echo PHP_MAJOR_VERSION.".".PHP_MINOR_VERSION;')
printf 'memory_limit = 512M\nupload_max_filesize = 2G\npost_max_size = 2G\n' > "/etc/php/$php/fpm/conf.d/90-nextcloud.ini"
systemctl restart "php$php-fpm"
cat > /etc/systemd/system/nextcloud-cron.service <<'UNIT'
[Unit]
Description=Nextcloud background jobs

[Service]
Type=oneshot
User=www-data
ExecStart=/usr/bin/php -d apc.enable_cli=1 -d memory_limit=512M -f /var/www/nextcloud/cron.php
UNIT
cat > /etc/systemd/system/nextcloud-cron.timer <<'UNIT'
[Unit]
Description=Nextcloud background jobs

[Timer]
OnBootSec=5min
OnUnitActiveSec=5min

[Install]
WantedBy=timers.target
UNIT
systemctl daemon-reload
systemctl enable --now nextcloud-cron.timer

# HTTPS with this server's own certificate. nginx answers only once the app is set up.
if [ ! -e /etc/ssl/private/nebla-app.key ]; then
  (umask 077; openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 825 -subj "/CN=nebla-app" \
    -addext "subjectAltName=IP:$addr" -keyout /etc/ssl/private/nebla-app.key.new -out /etc/ssl/certs/nebla-app.crt)
  mv /etc/ssl/private/nebla-app.key.new /etc/ssl/private/nebla-app.key
fi

cat > /etc/nginx/sites-available/nebla-app <<'NGINX'
server {
  listen 80 default_server;
  listen [::]:80 default_server;
  return 301 https://$host$request_uri;
}
server {
  listen 443 ssl default_server;
  listen [::]:443 ssl default_server;
  server_tokens off;
  ssl_certificate /etc/ssl/certs/nebla-app.crt;
  ssl_certificate_key /etc/ssl/private/nebla-app.key;
  root /var/www/nextcloud;
  index index.php index.html /index.php$request_uri;
  client_max_body_size 2g;
  client_body_timeout 300s;
  fastcgi_buffers 64 4K;
  add_header Referrer-Policy "no-referrer" always;
  add_header X-Content-Type-Options "nosniff" always;
  add_header X-Frame-Options "SAMEORIGIN" always;
  add_header X-Permitted-Cross-Domain-Policies "none" always;
  add_header X-Robots-Tag "noindex, nofollow" always;
  include mime.types;
  types { text/javascript mjs; }
  location = /robots.txt { allow all; }
  location ^~ /.well-known {
    location = /.well-known/carddav { return 301 /remote.php/dav/; }
    location = /.well-known/caldav { return 301 /remote.php/dav/; }
    return 301 /index.php$request_uri;
  }
  location ~ ^/(?:build|tests|config|lib|3rdparty|templates|data)(?:$|/) { return 404; }
  location ~ ^/(?:\.|autotest|occ|issue|indie|db_|console) { return 404; }
  location ~ \.php(?:$|/) {
    rewrite ^/(?!index|remote|public|cron|core\/ajax\/update|status|ocs\/v[12]|updater\/.+|ocs-provider\/.+|.+\/richdocumentscode(_arm64)?\/proxy) /index.php$request_uri;
    fastcgi_split_path_info ^(.+?\.php)(/.*)$;
    set $path_info $fastcgi_path_info;
    try_files $fastcgi_script_name =404;
    include fastcgi_params;
    fastcgi_param SCRIPT_FILENAME $document_root$fastcgi_script_name;
    fastcgi_param PATH_INFO $path_info;
    fastcgi_param HTTPS on;
    fastcgi_param modHeadersAvailable true;
    fastcgi_param front_controller_active true;
    fastcgi_pass unix:/run/php/php@PHP@-fpm.sock;
    fastcgi_intercept_errors on;
    fastcgi_request_buffering off;
    fastcgi_read_timeout 300s;
  }
  location ~ \.(?:css|js|mjs|svg|gif|ico|jpg|png|webp|wasm|tflite|map|ogg|flac|woff2?)$ { try_files $uri /index.php$request_uri; }
  location /remote { return 301 /remote.php$request_uri; }
  location / { try_files $uri $uri/ /index.php$request_uri; }
}
NGINX
sed -i "s#@PHP@#$php#" /etc/nginx/sites-available/nebla-app
systemctl unmask nginx
rm -f /etc/nginx/sites-enabled/default
ln -sf ../sites-available/nebla-app /etc/nginx/sites-enabled/nebla-app
nginx -t
systemctl enable nginx
systemctl restart nginx
