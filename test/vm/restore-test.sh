#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
# restore-test.sh [distro] - back up a Syntaxis install in one VM and restore it in a clean one.
#
# What it does, as a user would:
#   A. in a new VM: install Syntaxis, add a stand-in model server, make an admin (with 2FA), a user,
#      a stored secret, a note, a session with a file in its workspace; run scripts/backup.sh; copy the
#      backup out and destroy the VM.
#   B. in a second, clean VM: follow docs/backup-restore.md: put the backup's env in place, run
#      scripts/install.sh, run scripts/restore.sh. Check the stack is healthy, the admin signs in with
#      the old password and 2FA, the secret is readable (it reaches the session's shell), the note, the
#      session and its file are back, the update service runs, and doctor is clean of key errors.
#   Then restore with a different master key and check that is refused, that a server started with a
#   different key cannot read what the old one stored, and that doctor reports it (security.master-key).
# Results go to $SYX_VM_HOME/results/restore-<timestamp>/. The VMs are destroyed when everything passes.
#
# Environment: SYX_INSTALL_VERSION (a published tag to install; default: build the images from this
# checkout, which takes longer), SYX_SUITE_MEM (MB, 4096),
# SYX_KEEP=1 (keep the VMs).
set -uo pipefail

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO=${SYX_REPO:-$(cd "$HERE/../.." && pwd)}
VMCTL=$HERE/vmctl.sh
HOME_DIR=${SYX_VM_HOME:-$HOME/.local/share/syntaxis-vm}
# empty: build the images from this checkout, so the backup scripts and the server are the ones under test
VERSION=${SYX_INSTALL_VERSION:-}
VER_ARG=${VERSION:+--version $VERSION}
MEM=${SYX_SUITE_MEM:-4096}
distro=${1:-debian12}
A=restore-a-$distro
B=restore-b-$distro
out=$HOME_DIR/results/restore-$(date +%Y%m%d-%H%M%S)
mkdir -p "$out"
steps=$out/steps.txt
rand() { head -c 12 /dev/urandom | base64 | tr -dc 'A-Za-z0-9'; }
ADMIN_PW="Restore-$(rand)-Lamp1!"
USER_PW="Violet-$(rand)-Garden2!"
SECRET_VALUE="secret-$(rand)"
NOTE="note kept across the restore $(rand)"
FILE_TEXT="file kept across the restore $(rand)"
fails=0

ok() { echo "PASS $*" | tee -a "$steps"; }
bad() { echo "FAIL $*" | tee -a "$steps"; fails=$((fails + 1)); }
check() { local d=$1; shift; if "$@" >/dev/null 2>&1; then ok "$d"; else bad "$d"; fi; }

gx() { local vm=$1; shift; "$VMCTL" ssh "$vm" "$@"; }
# api <vm> <admin|user> <adminapi.py args>: the admin app (8081) or the chat app (8080), each with its own state
api() {
	local vm=$1 who=$2 a="" x env
	shift 2
	for x in "$@"; do a+=" $(printf '%q' "$x")"; done
	if [ "$who" = admin ]; then env="SYNTAXIS_ADMIN_URL=http://127.0.0.1:8081 HOME=/home/tester"
	else env="SYNTAXIS_ADMIN_URL=http://127.0.0.1:8080 HOME=/home/tester/ustate"; fi
	gx "$vm" "$env python3 /home/tester/adminapi.py$a"
}
settle() { # wait until the stack answers
	gx "$1" 'i=0; until curl -fsS http://127.0.0.1:8080/healthz >/dev/null 2>&1; do i=$((i + 1)); [ "$i" -ge 90 ] && exit 1; sleep 2; done'
}
prepare_vm() { # prepare_vm <vm>: a clean VM with the checkout and the test tools
	local vm=$1
	"$VMCTL" create "$vm" "$distro" 4 "$MEM" 40G >/dev/null && ok "$vm: create VM" || { bad "$vm: create VM"; return 1; }
	"$VMCTL" start "$vm" --net=nat >/dev/null && ok "$vm: boot (nat, provisioning)" || { bad "$vm: boot"; return 1; }
	gx "$vm" 'if command -v apt-get >/dev/null; then sudo DEBIAN_FRONTEND=noninteractive apt-get update -qq && sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq git curl ca-certificates python3 jq >/dev/null; else sudo dnf install -y -q git curl python3 jq >/dev/null; fi' >/dev/null 2>&1
	check "$vm: git, curl, python3 and jq are installed" gx "$vm" 'command -v git curl python3 jq'
	check "$vm: copy the checkout" bash -c "cd '$REPO' && git ls-files -z --cached --others --exclude-standard | tar --null -T - -czf - | '$VMCTL' ssh '$vm' 'rm -rf syntaxis; mkdir syntaxis && tar xzf - -C syntaxis'"
	"$VMCTL" put "$vm" "$HERE/guest/adminapi.py" adminapi.py >/dev/null
	"$VMCTL" put "$vm" "$HERE/guest/fake-model.py" fake-model.py >/dev/null
	"$VMCTL" put "$vm" "$HERE/guest/terminal.py" terminal.py >/dev/null
	gx "$vm" 'mkdir -p ustate; sudo systemd-run --quiet --unit=fake-model python3 /home/tester/fake-model.py' >/dev/null 2>&1
}
cleanup() {
	if [ "$fails" -eq 0 ] && [ "${SYX_KEEP:-0}" != 1 ]; then
		"$VMCTL" destroy "$A" >/dev/null 2>&1
		"$VMCTL" destroy "$B" >/dev/null 2>&1
	else
		echo "VMs $A and $B kept for inspection if they exist ($out)"
	fi
}
trap cleanup EXIT

# ---------------------------------------------------------------- A: the install that is backed up
echo "== restore test on $distro, ${VERSION:-this checkout built from source} ($(date +%T))"
prepare_vm "$A" || exit 1

echo "-- A: install ($(date +%T))"
gx "$A" "cd syntaxis && sudo sh scripts/install.sh --yes --url http://localhost:8080 --admin-email admin@example.com $VER_ARG" >"$out/a-install.log" 2>&1
check "A: the installer installs ${VERSION:-this checkout}" grep -q '#setup=' "$out/a-install.log"
tok=$(grep -o '#setup=[A-Za-z0-9_-]*' "$out/a-install.log" | head -1 | cut -d= -f2)
check "A: the admin setup link works" api "$A" admin setup "$tok" "$ADMIN_PW"
check "A: the admin signs in and sets up 2FA" api "$A" admin login admin@example.com "$ADMIN_PW"
[ "$fails" -eq 0 ] || { echo "stopping: the first install did not work"; exit 1; }

echo "-- A: make data ($(date +%T))"
gateway=$(gx "$A" "sudo docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}'" | tr -d '\r')
check "A: a model server is added" api "$A" admin post /providers "{\"name\":\"stand-in\",\"kind\":\"ollama\",\"base_url\":\"http://$gateway:11999\",\"concurrency\":1}"
check "A: its model is found" api "$A" admin post /providers/1/refresh
check "A: its model is switched on" api "$A" admin post /models/1/enabled '{"enabled":true}'
check "A: file uploads are switched on" api "$A" admin put /settings '{"uploads_enabled":"true"}'
invite=$(api "$A" admin post /users '{"email":"user@example.com","name":"Test User"}' | jq -r .invite_url | sed 's/.*token=//')
check "A: a user is invited" test -n "$invite"
check "A: the user accepts the invitation" api "$A" user post /invite/accept "{\"token\":\"$invite\",\"password\":\"$USER_PW\"}"
check "A: the user signs in and sets up 2FA" api "$A" user login user@example.com "$USER_PW"
check "A: the user stores a secret" api "$A" user put /secrets/RESTORE_TEST_SECRET "{\"value\":\"$SECRET_VALUE\"}"
check "A: the user adds a note" api "$A" user post /memory "{\"scope\":\"user\",\"content\":\"$NOTE\"}"
sid=$(api "$A" user post /sessions '{"title":"restore test","model":"stand-in/test-model:7b"}' | jq -r .id)
check "A: the user starts a session" test -n "$sid" -a "$sid" != null
upload() { # upload <vm> <session>: put the test file in the session's workspace as the user
	gx "$1" "printf '%s' '$FILE_TEXT' > /tmp/restore-test.txt; curl -fsS -b /home/tester/ustate/.syx-admin/cookies.txt -H \"X-CSRF-Token: \$(cat /home/tester/ustate/.syx-admin/csrf)\" -H 'Origin: http://127.0.0.1:8080' --data-binary @/tmp/restore-test.txt 'http://127.0.0.1:8080/api/sessions/$2/files/upload?name=restore-test.txt&dir='"
}
check "A: a file is uploaded to the session's workspace" upload "$A" "$sid"
text() { api "$1" user get "/sessions/$2/files/content?path=restore-test.txt" | jq -r .text; }
# the stored secret reaches the user's shell in the session's sandbox; reading it there proves it was decrypted
shell_secret() { gx "$1" "SYNTAXIS_ADMIN_URL=http://127.0.0.1:8080 HOME=/home/tester/ustate python3 /home/tester/terminal.py $2 'printenv RESTORE_TEST_SECRET'"; }
check "A: the file reads back" test "$(text "$A" "$sid")" = "$FILE_TEXT"
check "A: the secret reaches the session's shell" grep -qx "$SECRET_VALUE" < <(shell_secret "$A" "$sid")

[ "$fails" -eq 0 ] || { echo "stopping: the test data could not be made"; exit 1; }
echo "-- A: back up ($(date +%T))"
gx "$A" 'cd syntaxis && sudo sh scripts/backup.sh /home/tester/bk' >"$out/a-backup.log" 2>&1
check "A: scripts/backup.sh finishes" grep -q '^==> Done' "$out/a-backup.log"
gx "$A" 'sudo tar -C /home/tester -cf /home/tester/backup.tar bk && sudo chown tester /home/tester/backup.tar && tar -C /home/tester -cf /home/tester/state.tar .syx-admin ustate/.syx-admin' >/dev/null 2>&1
check "A: the backup is copied out" bash -c "'$VMCTL' get '$A' backup.tar '$out/backup.tar' >/dev/null 2>&1 && '$VMCTL' get '$A' state.tar '$out/state.tar' >/dev/null 2>&1"
check "A: the backup holds the database, env, SHA256SUMS and the workspace volume" bash -c "tar -tf '$out/backup.tar' | grep -q 'bk/syntaxis.db' && tar -tf '$out/backup.tar' | grep -q 'bk/env' && tar -tf '$out/backup.tar' | grep -q 'bk/SHA256SUMS' && tar -tf '$out/backup.tar' | grep -q 'bk/volumes/syntaxis-ws-u'"
"$VMCTL" destroy "$A" >/dev/null 2>&1
[ "$fails" -eq 0 ] || { echo "stopping: the backup did not work"; exit 1; }

# ---------------------------------------------------------------- B: a clean machine
echo "-- B: a clean machine ($(date +%T))"
prepare_vm "$B" || exit 1
"$VMCTL" put "$B" "$out/backup.tar" backup.tar >/dev/null
"$VMCTL" put "$B" "$out/state.tar" state.tar >/dev/null
gx "$B" 'sudo tar -C /home/tester -xf backup.tar && tar -C /home/tester -xf state.tar' >/dev/null 2>&1
check "B: the backup folder is in place" gx "$B" 'sudo test -f /home/tester/bk/syntaxis.db'

echo "-- B: restore, as docs/backup-restore.md says ($(date +%T))"
check "B: the backup's env becomes .env" gx "$B" 'cd syntaxis && sudo cp /home/tester/bk/env .env && sudo chmod 600 .env'
gx "$B" "cd syntaxis && sudo sh scripts/install.sh --yes $VER_ARG" >"$out/b-install.log" 2>&1
check "B: scripts/install.sh installs an empty instance with the old settings" settle "$B"
check "B: the installer kept the backup's master key" gx "$B" 'cd syntaxis && test "$(sudo sed -n s/^SYNTAXIS_MASTER_KEY=//p .env)" = "$(sudo sed -n s/^SYNTAXIS_MASTER_KEY=//p /home/tester/bk/env)"'
check "B: the installer made no admin (there is nothing to sign in to yet)" bash -c "! grep -q '#setup=' '$out/b-install.log'"
gx "$B" 'cd syntaxis && sudo sh scripts/restore.sh /home/tester/bk' >"$out/b-restore.log" 2>&1
check "B: scripts/restore.sh finishes" grep -q '^==> Restored' "$out/b-restore.log"
check "B: the stack is healthy after the restore" settle "$B"

echo "-- B: check what came back ($(date +%T))"
check "B: the admin signs in with the old password and the old 2FA" api "$B" admin login admin@example.com "$ADMIN_PW"
check "B: the user signs in with the old password and the old 2FA" api "$B" user login user@example.com "$USER_PW"
check "B: the note is back" bash -c "'$VMCTL' ssh '$B' 'SYNTAXIS_ADMIN_URL=http://127.0.0.1:8080 HOME=/home/tester/ustate python3 /home/tester/adminapi.py get /memory' | jq -e --arg n '$NOTE' 'map(.content) | index(\$n) != null'"
check "B: the session is back" bash -c "'$VMCTL' ssh '$B' 'SYNTAXIS_ADMIN_URL=http://127.0.0.1:8080 HOME=/home/tester/ustate python3 /home/tester/adminapi.py get /sessions' | jq -e --arg id '$sid' 'map(.id) | index(\$id) != null'"
# a restored session has no sandbox yet; opening its terminal starts one on the restored workspace volume
shell_secret "$B" "$sid" >"$out/b-shell-secret.txt" 2>&1
check "B: the stored secret decrypts and reaches the session's shell" grep -qx "$SECRET_VALUE" "$out/b-shell-secret.txt"
shell_file() { gx "$1" "SYNTAXIS_ADMIN_URL=http://127.0.0.1:8080 HOME=/home/tester/ustate python3 /home/tester/terminal.py $2 'cat /workspace/restore-test.txt'"; }
shell_file "$B" "$sid" >"$out/b-shell-file.txt" 2>&1
check "B: the workspace file is back in the sandbox" grep -qxF "$FILE_TEXT" "$out/b-shell-file.txt"
gx "$B" 'cd syntaxis && sudo docker compose logs --no-log-prefix --tail 100 syntaxis' >"$out/b-server-after-restore.log" 2>&1
check "B: the workspace file is back in the Files view" test "$(text "$B" "$sid")" = "$FILE_TEXT"
info=$(api "$B" admin get /update 2>/dev/null)
for _ in 1 2 3 4 5 6 7 8 9 10 11 12; do
	jq -e '.agent.running == true and .agent.protocol == 2' <<<"$info" >/dev/null 2>&1 && break
	sleep 5; info=$(api "$B" admin get /update 2>/dev/null)
done
check "B: the update service runs and announces its protocol" jq -e '.agent.running == true and .agent.protocol == 2' <<<"$info"
gx "$B" 'cd syntaxis && sudo docker compose exec -T syntaxis syntaxis doctor' >"$out/b-doctor.txt" 2>&1
check "B: doctor reports no error" bash -c "! grep -q '^\[ERROR\]' '$out/b-doctor.txt'"
check "B: doctor has no master-key finding" bash -c "! grep -q 'security.master-key' '$out/b-doctor.txt'"

echo "-- B: a different master key ($(date +%T))"
newkey=$(head -c 32 /dev/urandom | base64)
gx "$B" "cd syntaxis && sudo cp .env /home/tester/env.good && sudo sed -i 's#^SYNTAXIS_MASTER_KEY=.*#SYNTAXIS_MASTER_KEY=$newkey#' .env"
gx "$B" 'cd syntaxis && sudo sh scripts/restore.sh /home/tester/bk' >"$out/b-restore-wrongkey.log" 2>&1
check "B: scripts/restore.sh refuses a different master key" bash -c "! grep -q '^==> Restored' '$out/b-restore-wrongkey.log' && grep -qi 'master key' '$out/b-restore-wrongkey.log'"
check "B: the refusal left the running stack alone" settle "$B"
gx "$B" 'cd syntaxis && sudo docker compose up -d --force-recreate syntaxis' >/dev/null 2>&1
settle "$B" >/dev/null 2>&1
if api "$B" admin login admin@example.com "$ADMIN_PW" >/dev/null 2>&1; then bad "B: a server with another master key must not read the admin's 2FA secret"; else ok "B: a server with another master key cannot read the admin's 2FA secret"; fi
gx "$B" 'cd syntaxis && sudo docker compose exec -T syntaxis syntaxis doctor' >"$out/b-doctor-wrongkey.txt" 2>&1
check "B: doctor reports the master key does not fit the data" grep -q '^\[ERROR\] security.master-key' "$out/b-doctor-wrongkey.txt"
gx "$B" 'cd syntaxis && sudo cp /home/tester/env.good .env && sudo docker compose up -d --force-recreate syntaxis' >/dev/null 2>&1
settle "$B" >/dev/null 2>&1
check "B: with the right master key again the admin signs in" api "$B" admin login admin@example.com "$ADMIN_PW"

echo
if [ "$fails" -eq 0 ]; then echo "ALL PASSED"; else echo "$fails FAILED"; exit 1; fi
