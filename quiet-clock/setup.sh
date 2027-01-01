#!/bin/sh
# Run inside a fresh disposable Ubuntu VM as its ordinary user.
set -eu
umask 077
cd /tmp/quiet
mkdir results
openssl req -new -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj /CN=test-ca -days 1 -keyout ca.key -out ca.crt
for role in server client; do
  openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj /CN="$role" -keyout "$role.key" -out "$role.csr"
  printf 'extendedKeyUsage=%sAuth\nsubjectAltName=IP:127.0.0.1\n' "$role" >ext
  openssl x509 -req -in "$role.csr" -CA ca.crt -CAkey ca.key -CAcreateserial -days 1 -extfile ext -out "$role.crt"
done
port=29480
for rate in stock slow fast; do
  port=$((port+1))
  cat >"$rate.json" <<EOF
{"listen":"127.0.0.1:$port","state_dir":"state-$rate","tls":{"certificate":"server.crt","private_key":"server.key","client_ca":"ca.crt"}}
EOF
  sudo systemd-run --unit="quiet-$rate" --uid="$(id -u)" --property=Delegate=yes --property=KillMode=process "/tmp/quiet/agent$rate" serve --config "/tmp/quiet/$rate.json"
done
