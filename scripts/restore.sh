#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-or-later
# Restores a backup made by scripts/backup.sh into a new Syntaxis install. Run as root from the
# checkout, after scripts/install.sh has installed and started the stack with the backup's .env
# in place (see docs/backup-restore.md for the whole procedure).
#
#   sudo sh scripts/restore.sh DIR
#
# It replaces the database and the workspace volumes of this install with the backup's, so use it
# on a new install, not on one that holds data you want to keep. It refuses to run when this
# install's master key differs from the backup's, because the restored secrets and two-factor
# settings could not be read with another key.
set -eu
cd "$(dirname "$0")/.."

say() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }
getenv() { sed -n "s/^$1=//p" "${2:-.env}" | tail -n 1; }

[ "$(id -u)" = 0 ] || die "run as root (sudo sh scripts/restore.sh DIR)"
[ $# -eq 1 ] || die "usage: sudo sh scripts/restore.sh DIR"
DIR=${1%/}
for f in syntaxis.db env SHA256SUMS; do
  [ -f "$DIR/$f" ] || die "$DIR is not a backup made by scripts/backup.sh (no $f)"
done
[ -f .env ] || die "run this from the Syntaxis checkout that scripts/install.sh was run in"
[ -f docker-compose.yml ] || die "run this from the Syntaxis checkout that scripts/install.sh was run in"
command -v docker >/dev/null 2>&1 || die "Docker is not installed"

say "Checking the backup"
( cd "$DIR" && sha256sum -c --quiet SHA256SUMS ) || die "the backup is damaged: a file does not match SHA256SUMS"
head -c 15 "$DIR/syntaxis.db" | grep -q 'SQLite format 3' || die "$DIR/syntaxis.db is not a SQLite file"

key=$(getenv SYNTAXIS_MASTER_KEY); old=$(getenv SYNTAXIS_MASTER_KEY "$DIR/env")
keyfile=$(getenv SYNTAXIS_MASTER_KEY_FILE); oldfile=$(getenv SYNTAXIS_MASTER_KEY_FILE "$DIR/env")
if [ "$key" != "$old" ] || [ "$keyfile" != "$oldfile" ]; then
  die "the master key in .env is not the backup's. Copy $DIR/env to .env, run scripts/install.sh again, then restore (docs/backup-restore.md)"
fi
[ -n "$key$keyfile" ] || die "the backup's env has no master key"

CID=$(docker compose ps -aq syntaxis 2>/dev/null || true)
[ -n "$CID" ] || die "Syntaxis is not installed here; run scripts/install.sh first"
VOL=$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}' "$CID")
[ -n "$VOL" ] || die "cannot find the data volume of the Syntaxis container"
IMG=$(getenv SYNTAXIS_SANDBOX_IMAGE); IMG=${IMG:-syntaxis-sandbox:latest}
docker image inspect "$IMG" >/dev/null 2>&1 || die "the sandbox image $IMG is not on this machine"
tools() { docker run --rm --user 0 --network none "$@"; }

say "Stopping Syntaxis"
docker compose stop syntaxis

say "Restoring the database"
ABS=$(cd "$DIR" && pwd)
tools -v "$VOL":/d -v "$ABS":/b:ro "$IMG" sh -c \
  'cp /b/syntaxis.db /d/syntaxis.db && rm -f /d/syntaxis.db-wal /d/syntaxis.db-shm && chown 65532:65532 /d/syntaxis.db && chmod 644 /d/syntaxis.db'

say "Restoring the workspace volumes"
n=0
for f in "$ABS"/volumes/*.tar; do
  [ -e "$f" ] || break
  v=$(basename "$f" .tar)
  case "$v" in syntaxis-ws-u[0-9]*) ;; *) die "unexpected volume name $v in the backup" ;; esac
  u=${v#syntaxis-ws-u}; u=${u%%-*} # syntaxis-ws-u<user id>, or syntaxis-ws-u<user id>-s<workspace>
  docker volume create --label io.syntaxis.managed=true --label "io.syntaxis.user=$u" "$v" >/dev/null
  tools -i -v "$v":/w "$IMG" tar -C /w -xpf - < "$f"
  echo "    $v"
  n=$((n + 1))
done

say "Starting Syntaxis"
docker compose up -d syntaxis docker-socket-proxy >/dev/null
port=$(getenv SYNTAXIS_CHAT_PORT); port=${port:-8080}
i=0
until curl -fsS "http://127.0.0.1:$port/healthz" >/dev/null 2>&1; do
  i=$((i + 1)); [ "$i" -ge 60 ] && { docker compose logs --tail 50 syntaxis; die "Syntaxis did not become healthy after the restore"; }
  sleep 2
done
say "Restored the database and $n workspace volume(s) from $DIR"
echo "Sign in with your old accounts. Open Health in the admin app and check it has no error about the master key."
