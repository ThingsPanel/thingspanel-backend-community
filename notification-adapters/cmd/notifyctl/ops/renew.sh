#!/bin/sh
set -eu
umask 077
: "${CREDENTIALS_DIRECTORY:?systemd credential directory required}"
: "${CATALOG_DIR:?catalog directory required}"
: "${NOTIFYCTL:=/usr/local/bin/notifyctl}"
key="$CREDENTIALS_DIRECTORY/catalog-key"
test -f "$CATALOG_DIR/catalog.json"
"$NOTIFYCTL" renew -key "$key" -dir "$CATALOG_DIR" -days 30
"$NOTIFYCTL" verify -key /etc/thingspanel-notification/catalog-root.pub -dir "$CATALOG_DIR"
