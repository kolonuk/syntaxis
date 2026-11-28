#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
# browser-test.sh [distro] - run the web app's browser tests against a real install in a fresh VM.
#
# 1. make a VM with internet access, copy this working tree in and run scripts/install.sh, which
#    builds the images from the tree (so the web app tested is the one in the tree)
# 2. start the stand-in model server (web/e2e/stand-in-model.mjs) in a container on the guest, as a
#    model server on the Docker host would be (Syntaxis reaches the Docker host, not the LAN)
# 3. forward the guest's chat (8080) and admin (8081) ports to this container
# 4. run every Playwright spec: sign-in pages, every admin and settings screen, and the session
#    screen with a real gVisor sandbox, in light and dark and at desktop and phone widths
# Results go to $SYX_VM_HOME/results/browser-<timestamp>/. The VM is destroyed when everything passes.
#
# Environment: SYX_KEEP=1 (keep the VM), SYX_BROWSER_REUSE=1 (use the VM from an earlier run: the
# tree is copied again and the images rebuilt, which is quicker than a new install),
# SYX_SUITE_MEM (MB, 6144), SYX_BROWSER_ARGS (extra arguments for playwright test, for example
# "e2e/session.spec.ts -g dark").
set -uo pipefail

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO=${SYX_REPO:-$(cd "$HERE/../.." && pwd)}
VMCTL=$HERE/vmctl.sh
HOME_DIR=${SYX_VM_HOME:-$HOME/.local/share/syntaxis-vm}
distro=${1:-debian12}
name=browser-$distro
MEM=${SYX_SUITE_MEM:-6144}
out=$HOME_DIR/results/browser-$(date +%Y%m%d-%H%M%S)
mkdir -p "$out"
WORK=$(mktemp -d)
MODEL_PORT=11499
fwd_pid=""

gx() { "$VMCTL" ssh "$name" "$@"; }
log() { echo "== $* ($(date +%T))"; }

cleanup() {
	[ -z "$fwd_pid" ] || kill "$fwd_pid" 2>/dev/null
	rm -rf "$WORK"
	if [ "${rc:-1}" -eq 0 ] && [ "${SYX_KEEP:-0}" != 1 ]; then "$VMCTL" destroy "$name" >/dev/null 2>&1; else echo "VM $name kept ($out)"; fi
}
rc=1
trap cleanup EXIT

reuse=0
vms=$("$VMCTL" list 2>/dev/null)
if [ "${SYX_BROWSER_REUSE:-0}" = 1 ] && grep -q "^  $name " <<<"$vms"; then reuse=1; fi
if [ "$reuse" = 0 ]; then
	log "create and boot $name"
	"$VMCTL" destroy "$name" >/dev/null 2>&1
	"$VMCTL" create "$name" "$distro" 4 "$MEM" 40G >/dev/null || exit 1
	"$VMCTL" start "$name" --net=nat >/dev/null || exit 1
else
	log "reusing $name"
	"$VMCTL" start "$name" --net=nat >/dev/null 2>&1
fi

log "copy the working tree and install (builds the images from it)"
(cd "$REPO" && git ls-files -z --cached --others --exclude-standard | tar --null -T - -czf - | gx 'rm -rf syntaxis.new; mkdir syntaxis.new && tar xzf - -C syntaxis.new') || exit 1
gx 'if [ -d syntaxis ]; then sudo rsync -a --exclude .env --exclude data syntaxis.new/ syntaxis/ 2>/dev/null || { sudo cp -a syntaxis.new/. syntaxis/; }; rm -rf syntaxis.new; else mv syntaxis.new syntaxis; fi' || exit 1
gx 'cd syntaxis && sudo sh scripts/install.sh --yes --url http://localhost:8080 --admin-email admin@example.com --llm 192.0.2.10' >"$out/install.log" 2>&1 || { tail -20 "$out/install.log"; exit 1; }
gx 'i=0; until curl -fsS http://127.0.0.1:8080/healthz >/dev/null 2>&1 && sudo nft list table inet syntaxis_sandbox >/dev/null 2>&1; do i=$((i+1)); [ $i -ge 90 ] && exit 1; sleep 2; done; sleep 20' || { echo "the stack did not settle"; exit 1; }

# a new admin each run: the setup link of a new address works once and needs no password to be known
email=e2e-admin-$(head -c 4 /dev/urandom | od -An -tx1 | tr -d ' \n')@example.com
token=$(gx "cd syntaxis && sudo docker compose exec -T syntaxis syntaxis admin setup-link $email E2E" 2>/dev/null | grep -o '#setup=[A-Za-z0-9_-]*' | head -1 | cut -d= -f2)
[ -n "$token" ] || { echo "no admin setup link"; exit 1; }

log "start the stand-in model and forward the ports"
"$VMCTL" put "$name" "$REPO/web/e2e/stand-in-model.mjs" stand-in-model.mjs >/dev/null || exit 1
gx "sudo docker rm -f stand-in >/dev/null 2>&1; sudo docker run -d --name stand-in --network host --restart unless-stopped -e STAND_IN_DELAY_MS=${STAND_IN_DELAY_MS:-3000} -v \$HOME/stand-in-model.mjs:/m.mjs:ro node:22-slim node /m.mjs $MODEL_PORT" >/dev/null || exit 1
guest_ip=$(gx "hostname -I | awk '{print \$1}'" | tr -d '\r')
"$VMCTL" forward "$name" 18080:8080 18081:8081 &
fwd_pid=$!
for _ in $(seq 1 30); do curl -fsS http://127.0.0.1:18080/healthz >/dev/null 2>&1 && break; sleep 1; done
curl -fsS http://127.0.0.1:18080/healthz >/dev/null || { echo "the forwarded port does not answer"; exit 1; }

log "run the browser tests"
# the web folder is copied out because the tree is mounted read-only and npm needs to write
(cd "$REPO/web" && tar --exclude=node_modules --exclude=test-results -cf - .) | tar -xf - -C "$WORK"
(cd "$WORK" && npm ci --silent --no-audit --no-fund) >"$out/npm.log" 2>&1 || { tail -5 "$out/npm.log"; exit 1; }
cd "$WORK" || exit 1
# shellcheck disable=SC2086
BASE_URL=http://127.0.0.1:18080 ADMIN_URL=http://127.0.0.1:18081 E2E_ADMIN_EMAIL=$email E2E_SETUP_TOKEN=$token \
	E2E_MODEL_URL=http://$guest_ip:$MODEL_PORT npx playwright test --trace off ${SYX_BROWSER_ARGS:-} 2>&1 | tee "$out/playwright.log"
rc=${PIPESTATUS[0]}
if [ "$rc" -eq 0 ]; then echo "ALL PASSED"; else echo "FAILED (exit $rc)"; mkdir -p "$out/artifacts"; cp -r "$WORK/test-results" "$out/artifacts/" 2>/dev/null; fi
exit "$rc"
