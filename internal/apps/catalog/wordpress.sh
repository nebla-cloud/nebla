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
$apt install ca-certificates curl openssl nginx mariadb-server php-cli php-fpm php-mysql php-curl php-gd php-intl php-mbstring php-xml php-zip

# The web server's own user signs in to the database through its socket, so there is no password.
systemctl enable --now mariadb
mariadb <<'SQL'
CREATE DATABASE IF NOT EXISTS app CHARACTER SET utf8mb4;
CREATE USER IF NOT EXISTS 'www-data'@'localhost' IDENTIFIED VIA unix_socket;
GRANT ALL ON app.* TO 'www-data'@'localhost';
SQL

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
$get -o "$work/wp" https://raw.githubusercontent.com/wp-cli/builds/gh-pages/phar/wp-cli.phar
sum=$($get https://raw.githubusercontent.com/wp-cli/builds/gh-pages/phar/wp-cli.phar.sha512)
echo "$sum  $work/wp" | sha512sum -c -
install -m 0755 "$work/wp" /usr/local/bin/wp

site=/var/www/wordpress
install -d -o www-data -g www-data "$site" /var/www/.wp-cli
wp() { runuser -u www-data -- env HOME=/var/www WP_CLI_CACHE_DIR=/var/www/.wp-cli /usr/local/bin/wp --path="$site" "$@"; }
[ -e "$site/wp-includes/version.php" ] || wp core download
wp core verify-checksums
[ -e "$site/wp-config.php" ] || wp config create --dbname=app --dbuser=www-data --dbpass= --dbhost=localhost:/run/mysqld/mysqld.sock
if ! wp core is-installed; then
  echo "$NEBLA_APP_PASSWORD" | wp core install --url="https://$host" --title=WordPress --admin_user=admin \
    --admin_email=admin@example.com --skip-email --prompt=admin_password >/dev/null
fi
rm -rf /var/www/.wp-cli

# HTTPS with this server's own certificate. nginx answers only once the app is set up.
if [ ! -e /etc/ssl/private/nebla-app.key ]; then
  (umask 077; openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 825 -subj "/CN=nebla-app" \
    -addext "subjectAltName=IP:$addr" -keyout /etc/ssl/private/nebla-app.key.new -out /etc/ssl/certs/nebla-app.crt)
  mv /etc/ssl/private/nebla-app.key.new /etc/ssl/private/nebla-app.key
fi

php=$(php -r 'echo PHP_MAJOR_VERSION.".".PHP_MINOR_VERSION;')
systemctl enable --now "php$php-fpm"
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
  root /var/www/wordpress;
  index index.php;
  client_max_body_size 64m;
  location / { try_files $uri $uri/ /index.php?$args; }
  location ~ /\. { deny all; }
  location ~* ^/wp-content/uploads/.*\.php$ { deny all; }
  location ~ \.php$ {
    try_files $uri =404;
    include fastcgi_params;
    fastcgi_param SCRIPT_FILENAME $document_root$fastcgi_script_name;
    fastcgi_pass unix:/run/php/php@PHP@-fpm.sock;
  }
}
NGINX
sed -i "s#@PHP@#$php#" /etc/nginx/sites-available/nebla-app
systemctl unmask nginx
rm -f /etc/nginx/sites-enabled/default
ln -sf ../sites-available/nebla-app /etc/nginx/sites-enabled/nebla-app
nginx -t
systemctl enable nginx
systemctl restart nginx
