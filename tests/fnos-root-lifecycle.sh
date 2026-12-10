#!/usr/bin/env bash
# Root lifecycle integration with fake systemd, ONLY in a disposable container.
set -euo pipefail
[[ ${QUARKDRIVE_DISPOSABLE_TEST_CONTAINER:-} = 1 && -f /.dockerenv && $(id -u) = 0 ]]
PACKAGE=${1:?stage directory}
useradd -M quarkdrive
mkdir -p /var/apps/quarkdrive /var/lib/quarkdrive-test /srv/quarkdrive-test
cp -a "$PACKAGE/cmd" /var/apps/quarkdrive/
cp "$PACKAGE/manifest" /var/apps/quarkdrive/manifest
ln -s "$PACKAGE/app" /var/apps/quarkdrive/target
chown quarkdrive:quarkdrive /srv/quarkdrive-test
cat > /usr/bin/systemctl <<'SH'
#!/bin/sh
printf '%s\n' "$*" >> /tmp/systemctl-calls
case "$1:$3" in is-active:quarkdrive-updater.service) test -f /tmp/updater-pid && kill -0 "$(cat /tmp/updater-pid)" 2>/dev/null; exit $?;; esac
if [ "$1" = stop ] && [ "$2" = quarkdrive-updater.service ]; then
  kill "$(cat /tmp/updater-pid)"; rm -f /tmp/updater-pid; exit 0
fi
exit 3
SH
cat > /usr/bin/systemd-run <<'SH'
#!/bin/sh
while [ "$1" != -- ]; do shift; done
shift
"$@" >/tmp/updater-log 2>&1 &
echo "$!" >/tmp/updater-pid
SH
chmod 755 /usr/bin/systemctl /usr/bin/systemd-run
export TRIM_APPDEST=/var/apps/quarkdrive/target TRIM_PKGVAR=/var/lib/quarkdrive-test
export TRIM_DATA_SHARE_PATHS=/srv/quarkdrive-test TRIM_TEMP_LOGFILE=/tmp/root-lifecycle-error
MAIN=/var/apps/quarkdrive/cmd/main
trap '"$MAIN" stop >/dev/null 2>&1 || true' EXIT
"$MAIN" start
"$MAIN" status
python3 - <<'PY'
import os, socket, json, time, stat
pid=open('/var/lib/quarkdrive-test/quarkdrive.pid').read().strip()
uid=[x for x in open('/proc/'+pid+'/status') if x.startswith('Uid:')][0].split()[1]
assert uid!='0',uid
for _ in range(30):
    if os.path.exists('/run/quarkdrive-updater/control.sock'): break
    time.sleep(.1)
st=os.stat('/run/quarkdrive-updater/control.sock'); assert st.st_uid==0 and stat.S_IMODE(st.st_mode)==0o660
assert stat.S_IMODE(os.stat('/var/lib/quarkdrive-updater').st_mode)==0o700
assert os.path.islink('/var/apps/quarkdrive/target/app.sock')
s=socket.socket(socket.AF_UNIX);s.connect('/var/apps/quarkdrive/target/app.sock')
s.sendall(b'GET /app/quarkdrive/api/v1/health HTTP/1.1\r\nHost: nas\r\nX-Trim-Userid: test\r\nX-Trim-Isadmin: true\r\nConnection: close\r\n\r\n')
b=b''
while chunk:=s.recv(65536): b+=chunk
assert b.startswith(b'HTTP/1.1 200'),b
assert json.loads(b.split(b'\r\n\r\n')[1])['mode']=='fnos'
print('Root helper ownership/socket, non-root web PID and gateway symlink health: passed')
PY
"$MAIN" stop
if "$MAIN" status; then exit 1; else [[ $? = 3 ]]; fi
! grep -q 'stop quarkdrive-update-worker' /tmp/systemctl-calls
# Simulate an in-place upgrade that retains an unwritable log and private
# data from a different service UID.
LEGACY_LOG="$TRIM_PKGVAR/quarkdrive.log"
DATA="$TRIM_PKGVAR/data"
KEY="$DATA/credential.key"
STATE="$DATA/state.json"
UPLOAD="$DATA/upload-cache/0123456789abcdef0123456789abcdef.bin"
DOWNLOAD="$TRIM_DATA_SHARE_PATHS/existing-download"
mkdir -p "$DATA/upload-cache"
printf '%s\n' '{"tasks":[{"id":"0123456789abcdef0123456789abcdef","kind":"upload","status":"PAUSED"}],"settings":{"concurrent":2}}' > "$STATE"
printf '%s\n' 'pending upload' > "$UPLOAD"
printf '%s\n' 'existing download' > "$DOWNLOAD"
data_before=$(sha256sum "$KEY" "$STATE" "$UPLOAD" "$DOWNLOAD")
chown -R 12345:12345 "$DATA"
chmod 700 "$DATA" "$DATA/upload-cache"
chmod 600 "$KEY" "$STATE" "$UPLOAD"
printf '%s\n' 'existing log' > "$LEGACY_LOG"
chown root:root "$LEGACY_LOG"
chmod 400 "$LEGACY_LOG"
printf '%s\n' 'stale' > "$TRIM_PKGVAR/quarkdrive.pid"
chmod 600 "$TRIM_PKGVAR/quarkdrive.pid"
# An unsafe parent also disables the updater. Web must still start.
chmod 777 "$PACKAGE/app/bin"
"$MAIN" start
"$MAIN" status
test "$(cat "$LEGACY_LOG")" = 'existing log'
test "$(sha256sum "$KEY" "$STATE" "$UPLOAD" "$DOWNLOAD")" = "$data_before"
for item in "$DATA" "$KEY" "$STATE" "$UPLOAD"; do
  test "$(stat -c %U:%G "$item")" = quarkdrive:quarkdrive
done
find "$TRIM_PKGVAR" -maxdepth 1 -name 'quarkdrive-startup.*.log' -user quarkdrive -perm 600 -size +0c | grep -q .
test ! -e /tmp/updater-pid
chmod 755 "$PACKAGE/app/bin"
echo 'Migrated the legacy UID and preserved the log, key, state, upload and download: passed'
"$MAIN" stop
mv "$KEY" "$KEY.saved"
EXTERNAL=/tmp/quarkdrive-external
printf '%s\n' 'outside application data' > "$EXTERNAL"
chmod 644 "$EXTERNAL"
for link_option in -s -P; do
  ln "$link_option" "$EXTERNAL" "$KEY"
  if "$MAIN" start; then exit 1; fi
  grep -Fq 'credential.key' "$TRIM_TEMP_LOGFILE"
  test "$(stat -c %u:%a "$EXTERNAL")" = 0:644
  test "$(stat -c %U "$DATA")" = quarkdrive
  rm "$KEY"
done
mv "$KEY.saved" "$KEY"
"$MAIN" start
"$MAIN" status
echo 'Rejected symbolic and hard-linked keys and recovered on retry: passed'
