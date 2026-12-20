#!/bin/sh
# Execute on the catalog-serving Linux host as root. Never provide a key over CLI.
set -eu
umask 077
[ "$(id -u)" = 0 ]
: "${KEY_FILE:?existing private key file required}"
: "${PUBLIC_KEY_FILE:?matching trusted public key required}"
: "${NOTIFYCTL_SOURCE:?built Linux notifyctl path required}"
: "${CATALOG_SOURCE:?existing signed catalog directory required}"
here=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
id tp-notification-sign >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/sbin/nologin tp-notification-sign
install -d -m 755 /etc/thingspanel-notification
# Refuse replacement of an existing custody key.
[ ! -e /etc/thingspanel-notification/catalog-key ]
[ "$(wc -c < "$KEY_FILE" | tr -d ' ')" = 64 ]
[ "$(wc -c < "$PUBLIC_KEY_FILE" | tr -d ' ')" = 32 ]
"$NOTIFYCTL_SOURCE" verify -key "$PUBLIC_KEY_FILE" -dir "$CATALOG_SOURCE"
install -m 600 "$KEY_FILE" /etc/thingspanel-notification/catalog-key
install -m 644 "$PUBLIC_KEY_FILE" /etc/thingspanel-notification/catalog-root.pub
install -d -m 755 -o tp-notification-sign -g tp-notification-sign /var/lib/thingspanel-notification/catalog
cp -R "$CATALOG_SOURCE/." /var/lib/thingspanel-notification/catalog/
chown -R tp-notification-sign:tp-notification-sign /var/lib/thingspanel-notification/catalog
chmod 755 /var/lib/thingspanel-notification/catalog
install -m 755 "$NOTIFYCTL_SOURCE" /usr/local/bin/notifyctl
install -d /usr/local/libexec
install -m 755 "$here/renew.sh" /usr/local/libexec/thingspanel-notification-renew
install -m 644 "$here/"*.service "$here/"*.timer /etc/systemd/system/
systemctl daemon-reload
systemctl start thingspanel-notification-renew.service
systemctl enable --now thingspanel-notification-renew.timer
