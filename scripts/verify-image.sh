#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-or-later
# Checks that images already pulled were built and signed by this project's release workflow for one
# version. The installer and the updater run it before they start anything.
#
#   sh scripts/verify-image.sh v1.2.3 IMAGE...
#
# The release workflow signs each image as itself: there is no key, the signature says which workflow
# file and which tag made the image, and it is recorded in a public log. cosign checks that here, in a
# container pinned to a digest. It needs the internet. Releases before v0.3.1 are not signed.
set -eu
[ $# -ge 2 ] || { echo "usage: verify-image.sh VERSION IMAGE..." >&2; exit 2; }
VERSION="v${1#v}"; shift
COSIGN=ghcr.io/sigstore/cosign/cosign@sha256:14c59b6bf8c81a92558aef3628978860e0ca4997797cff8d1bb363d61266134d # v3.1.7
# overridden only by scripts/test-verify-image.sh
IDENTITY=${VERIFY_IDENTITY:-https://github.com/kolonuk/syntaxis/.github/workflows/release.yml@refs/tags/$VERSION}
ISSUER=https://token.actions.githubusercontent.com
for img in "$@"; do
  repo=${img%@*}; case "${repo##*/}" in *:*) repo=${repo%:*} ;; esac
  # the digest of what is on this machine, which is what would run, not of what the tag says now
  ref=$(docker image inspect -f '{{range .RepoDigests}}{{println .}}{{end}}' "$img" 2>/dev/null | grep -F "$repo@sha256:" | head -n 1)
  [ -n "$ref" ] || { echo "error: $img is not on this machine, or was not pulled from a registry" >&2; exit 1; }
  if ! out=$(docker run --rm "$COSIGN" verify --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER" "$ref" 2>&1 >/dev/null); then
    printf '%s\n' "$out" | tail -n 3 >&2
    echo "error: $img is not signed by the Syntaxis release workflow for $VERSION" >&2
    exit 1
  fi
  echo "signature checked: $ref"
done
