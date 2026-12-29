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
$apt install ca-certificates curl git jq openssl nginx

id git >/dev/null 2>&1 || adduser --system --shell /bin/bash --gecos 'Git' --group --disabled-password --home /home/git git
install -d -m 0750 -o git -g git /var/lib/gitea /var/lib/gitea/custom /var/lib/gitea/data /var/lib/gitea/log
install -d -m 0750 -o root -g git /etc/gitea
if [ ! -x /usr/local/bin/gitea ]; then
  version=$($get https://dl.gitea.com/gitea/version.json | jq -er .latest.version)
  file="gitea-$version-linux-$(dpkg --print-architecture)"
  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT
  cd "$work"
  $get -O "https://dl.gitea.com/gitea/$version/$file"
  $get -O "https://dl.gitea.com/gitea/$version/$file.sha256"
  sha256sum -c "$file.sha256"
  install -m 0755 "$file" /usr/local/bin/gitea
  cd /
fi
secret() { /usr/local/bin/gitea generate secret "$1"; }
if [ ! -e /etc/gitea/app.ini ]; then
  (umask 027; cat > /etc/gitea/app.ini.new <<INI
APP_NAME = Gitea
RUN_USER = git
RUN_MODE = prod
WORK_PATH = /var/lib/gitea

[server]
HTTP_ADDR = 127.0.0.1
HTTP_PORT = 3000
DOMAIN = $addr
ROOT_URL = https://$host/
LFS_START_SERVER = true
LFS_JWT_SECRET = $(secret JWT_SECRET)

[database]
DB_TYPE = sqlite3
PATH = /var/lib/gitea/data/gitea.db

[repository]
ROOT = /var/lib/gitea/data/repositories

[security]
INSTALL_LOCK = true
SECRET_KEY = $(secret SECRET_KEY)
INTERNAL_TOKEN = $(secret INTERNAL_TOKEN)

[oauth2]
JWT_SECRET = $(secret JWT_SECRET)

[service]
DISABLE_REGISTRATION = true

[log]
MODE = console
LEVEL = info
INI
  )
  chgrp git /etc/gitea/app.ini.new
  mv /etc/gitea/app.ini.new /etc/gitea/app.ini
fi
gitea() { runuser -u git -- env HOME=/home/git /usr/local/bin/gitea --config /etc/gitea/app.ini "$@"; }
gitea migrate
# "admin" is a name Gitea reserves.
if ! gitea admin user list --admin | awk '{print $2}' | grep -qx nebla; then
  # The password must not reach the log: the inner shell reads it because runuser logs its own command line, and the pipe
  # is there because the journal keeps the command line of whatever prints to it.
  runuser -u git -- sh -c 'HOME=/home/git exec /usr/local/bin/gitea --config /etc/gitea/app.ini admin user create --admin --username nebla \
    --password "$NEBLA_APP_PASSWORD" --email nebla@example.com --must-change-password=false' 2>&1 | cat
fi
cat > /etc/systemd/system/gitea.service <<'UNIT'
[Unit]
Description=Gitea
After=network.target

[Service]
User=git
Group=git
WorkingDirectory=/var/lib/gitea
Environment=HOME=/home/git GITEA_WORK_DIR=/var/lib/gitea
ExecStart=/usr/local/bin/gitea web --config /etc/gitea/app.ini
Restart=always

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable gitea
systemctl restart gitea
$get --retry-connrefused --retry-delay 2 --retry 30 -o /dev/null http://127.0.0.1:3000/api/healthz

# HTTPS with this server's own certificate. nginx answers only once the app is set up.
if [ ! -e /etc/ssl/private/nebla-app.key ]; then
  (umask 077; openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 825 -subj "/CN=nebla-app" \
    -addext "subjectAltName=IP:$addr" -keyout /etc/ssl/private/nebla-app.key.new -out /etc/ssl/certs/nebla-app.crt)
  mv /etc/ssl/private/nebla-app.key.new /etc/ssl/private/nebla-app.key
fi

cat > /etc/nginx/conf.d/nebla-upgrade.conf <<'NGINX'
map $http_upgrade $connection_upgrade {
  default upgrade;
  '' close;
}
NGINX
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
  client_max_body_size 512m;
  location / {
    proxy_pass http://127.0.0.1:3000;
    proxy_http_version 1.1;
    proxy_set_header Host $http_host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $remote_addr;
    proxy_set_header X-Forwarded-Proto https;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection $connection_upgrade;
  }
}
NGINX
systemctl unmask nginx
rm -f /etc/nginx/sites-enabled/default
ln -sf ../sites-available/nebla-app /etc/nginx/sites-enabled/nebla-app
nginx -t
systemctl enable nginx
systemctl restart nginx
