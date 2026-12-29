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
$apt install ca-certificates curl openssl nginx
install -m 0755 -d /etc/apt/keyrings
$get https://apt.grafana.com/gpg.key -o /etc/apt/keyrings/grafana.asc
chmod a+r /etc/apt/keyrings/grafana.asc
cat > /etc/apt/sources.list.d/grafana.sources <<'SOURCES'
Types: deb
URIs: https://apt.grafana.com
Suites: stable
Components: main
Signed-By: /etc/apt/keyrings/grafana.asc
SOURCES
$apt update
$apt install grafana

install -d /etc/systemd/system/grafana-server.service.d
cat > /etc/systemd/system/grafana-server.service.d/nebla.conf <<UNIT
[Service]
Environment=GF_SERVER_HTTP_ADDR=127.0.0.1
Environment="GF_SERVER_ROOT_URL=https://$host/"
Environment=GF_SECURITY_COOKIE_SECURE=true
UNIT
systemctl daemon-reload
# Grafana only listens on this server until nginx starts, so its default password is never reachable.
systemctl enable grafana-server
systemctl restart grafana-server
$get --retry-connrefused --retry-delay 2 --retry 30 -o /dev/null http://127.0.0.1:3000/api/health
if [ ! -e /var/lib/grafana/.nebla-password-set ]; then
  echo "$NEBLA_APP_PASSWORD" | runuser -u grafana -- grafana cli --homepath /usr/share/grafana --config /etc/grafana/grafana.ini \
    admin reset-admin-password --password-from-stdin
  touch /var/lib/grafana/.nebla-password-set
fi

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
