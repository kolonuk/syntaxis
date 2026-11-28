#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-or-later
# Backs up a Syntaxis install made by scripts/install.sh: the database, the workspace volumes and
# the .env file (which holds the master key). Run as root from the checkout, while Syntaxis runs.
#
#   sudo sh scripts/backup.sh [DIR]     # DIR defaults to ./syntaxis-backup-<date>
#
# DIR then holds: syntaxis.db (a consistent copy), env (a copy of .env), volumes/ (one tar file
# per workspace volume), MANIFEST (version and contents) and SHA256SUMS. Restore it on a new
# machine with scripts/restore.sh (see docs/backup-restore.md). DIR holds the master key: keep it
# as private as the server itself.
set -eu
cd "$(dirname "$0")/.."

say() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }
getenv() { sed -n "s/^$1=//p" .env | tail -n 1; }

[ "$(id -u)" = 0 ] || die "run as root (sudo sh scripts/backup.sh)"
[ -f .env ] || die "run this from the Syntaxis checkout that scripts/install.sh was run in"
[ -f docker-compose.yml ] || die "run this from the Syntaxis checkout that scripts/install.sh was run in"
command -v docker >/dev/null 2>&1 || die "Docker is not installed"
CID=$(docker compose ps -q syntaxis 2>/dev/null || true)
[ -n "$CID" ] || die "Syntaxis is not running; start it with 'docker compose up -d' first"
VOL=$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}' "$CID")
[ -n "$VOL" ] || die "cannot find the data volume of the running Syntaxis container"
# the Syntaxis image has no shell: a throwaway container from the sandbox image (it has sh and tar) moves files
IMG=$(getenv SYNTAXIS_SANDBOX_IMAGE); IMG=${IMG:-syntaxis-sandbox:latest}
docker image inspect "$IMG" >/dev/null 2>&1 || die "the sandbox image $IMG is not on this machine"
tools() { docker run --rm --user 0 --network none "$@"; }

DIR=${1:-syntaxis-backup-$(date -u +%Y%m%dT%H%M%SZ)}
if [ -e "$DIR" ] && [ -n "$(ls -A "$DIR" 2>/dev/null)" ]; then die "$DIR exists and is not empty"; fi
umask 077
mkdir -p "$DIR/volumes"

say "Backing up the database"
TMP=backup-$$.db
docker compose exec -T syntaxis syntaxis backup "/data/$TMP" >/dev/null
tools -v "$VOL":/d "$IMG" sh -c "cat /d/$TMP && rm -f /d/$TMP" > "$DIR/syntaxis.db"
head -c 15 "$DIR/syntaxis.db" | grep -q 'SQLite format 3' || die "the database copy is not a SQLite file"

say "Copying .env (it holds the master key)"
cp .env "$DIR/env"
chmod 600 "$DIR/env"

say "Backing up the workspace volumes"
n=0
for v in $(docker volume ls -q --filter label=io.syntaxis.managed=true | grep '^syntaxis-ws-u[0-9]' || true); do
  tools -v "$v":/w:ro "$IMG" tar -C /w -cpf - . > "$DIR/volumes/$v.tar"
  echo "    $v"
  n=$((n + 1))
done

{
  echo "Syntaxis backup, $(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "version: $(docker compose exec -T syntaxis syntaxis version 2>/dev/null | head -n 1)"
  echo "images:  $(getenv SYNTAXIS_IMAGE) and $IMG"
  echo "workspace volumes: $n"
} > "$DIR/MANIFEST"
( cd "$DIR" && find . -type f ! -name SHA256SUMS | sort | xargs sha256sum ) > "$DIR/SHA256SUMS"

say "Done: $DIR"
echo "It holds the master key in env. Keep it private, and keep a second copy of env somewhere else:"
echo "without the master key the secrets and two-factor settings in the database cannot be read."
