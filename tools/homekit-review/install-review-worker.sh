#!/bin/bash
# Review-only installation on an isolated Linux host. Never an automatic
# production install, and never run an unreviewed checkout as root.
set -euo pipefail
umask 022
export PATH=/usr/bin:/bin
unset PYTHONPATH PYTHONHOME PIP_CONFIG_FILE
[[ $# = 2 && $EUID = 0 ]] || { echo "usage: root install-review-worker.sh /var/lib/thingspanel-hap-review-NAME /trusted/wheelhouse" >&2; exit 2; }
destination="$1"
wheelhouse="$2"
[[ "$destination" =~ ^/var/lib/thingspanel-hap-review-[a-z0-9-]+$ && "$wheelhouse" = /* && -d "$wheelhouse" ]] || { echo "invalid destination or wheelhouse" >&2; exit 2; }
[[ ! -e "$destination" && ! -L "$destination" ]] || { echo "destination already exists; no overwrite" >&2; exit 2; }
# CI's /opt can be managed/writable by the runner. Never weaken trust
# to accommodate it. Check each ancestor of the protected installation.
for ancestor in / /var /var/lib; do
    [[ -d "$ancestor" && ! -L "$ancestor" && "$(stat -c '%u' "$ancestor")" = 0 ]] || { echo "untrusted installation ancestor: $ancestor" >&2; exit 2; }
    mode="$(stat -c '%a' "$ancestor")"
    (( (8#$mode & 0022) == 0 )) || { echo "writable installation ancestor: $ancestor" >&2; exit 2; }
done
[[ -x /usr/bin/python3.12 ]] || { echo "trusted system CPython 3.12 required" >&2; exit 2; }
source_dir="$(cd -- "$(dirname -- "$0")" && pwd -P)"
# The caller is an operator who has already verified the exact source commit
# and wheelhouse. pip checks every artifact again; no network or build isolation.
mkdir -m 0755 "$destination"
trap 'echo "incomplete review installation; operator must inspect and remove before retry" >&2' ERR
install -m 0444 "$source_dir"/{transport.py,hap_client.py,requirements-runtime.lock,requirements-build.lock} "$destination"/
/usr/bin/python3.12 -I -m venv "$destination/venv"
py="$destination/venv/bin/python"
"$py" -I -m pip --isolated --disable-pip-version-check install --no-index --find-links "$wheelhouse" --require-hashes --no-deps -r "$destination/requirements-build.lock"
"$py" -I -m pip --isolated --disable-pip-version-check install --no-index --find-links "$wheelhouse" --require-hashes --no-deps --no-build-isolation -r "$destination/requirements-runtime.lock"
"$py" -I -m pip --isolated --disable-pip-version-check check
# Runtime user can execute/read but not alter any file or directory. Do not
# change target permissions of interpreter symlinks into the system runtime.
chown -hR root:root "$destination"
find "$destination" -type f -exec chmod a-w {} +
find "$destination" -type d -exec chmod a-w {} +
printf 'review-only worker: %s\n' "$destination"
