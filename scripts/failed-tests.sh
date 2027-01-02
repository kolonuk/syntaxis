#!/bin/sh
# SPDX-License-Identifier: GPL-2.0-or-later
# Prints everything each failed test wrote, from a `go test -json` run, and any data race:
#   scripts/failed-tests.sh results.json
set -eu
jq -rs '
  ([.[] | select(.Action=="fail" and .Test!=null) | .Package + " " + .Test] | unique) as $failed
  | .[] | select(.Action=="output")
  | select((.Test!=null and ((.Package + " " + .Test) as $t | $failed | index($t))) or (.Output | test("DATA RACE|panic:|build failed")))
  | .Output' "$1" | grep -v '^$' | tail -n 400
