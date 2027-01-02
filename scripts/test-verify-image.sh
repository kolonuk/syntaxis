#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-or-later
# Tests scripts/verify-image.sh against real images: one signed by another project's
# release workflow, which passes only when
# that signer is the one expected, and an unsigned Syntaxis release. Needs Docker and the internet.
set -eu
cd "$(dirname "$0")/.."
SIGNED=ghcr.io/aquasecurity/trivy:0.77.0 UNSIGNED=ghcr.io/kolonuk/syntaxis:0.3.0
docker pull -q "$SIGNED" >/dev/null & docker pull -q "$UNSIGNED" >/dev/null & wait
docker image inspect "$SIGNED" "$UNSIGNED" >/dev/null
fail() { echo "FAILED: $*" >&2; exit 1; }
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
# each check asks a public log and takes a while, so they run side by side; a file says "accepted"
check() { name=$1; shift; if sh scripts/verify-image.sh "$@" >"$T/$name.log" 2>&1; then : >"$T/$name"; fi; }
VERIFY_IDENTITY=https://github.com/aquasecurity/trivy/.github/workflows/reusable-release.yaml@refs/tags/v0.77.0 check right v0.77.0 "$SIGNED" &
check other v0.77.0 "$SIGNED" &
check unsigned v0.3.0 "$UNSIGNED" &
check missing v0.3.0 ghcr.io/kolonuk/syntaxis:no-such-tag &
wait
[ -e "$T/right" ] || { cat "$T/right.log" >&2; fail "a correctly signed image was refused"; }
[ ! -e "$T/other" ] || fail "an image signed by someone else was accepted"
[ ! -e "$T/unsigned" ] || fail "an unsigned image was accepted"
[ ! -e "$T/missing" ] || fail "an image that is not here was accepted"
echo "signature check: OK"
