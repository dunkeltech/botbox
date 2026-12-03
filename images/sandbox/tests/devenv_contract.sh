#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only

set -euo pipefail

test "$(id -un)" = bot
devenv --version
nix --version

cd "$(mktemp -d)"
if devenv --offline shell -- true >missing-project.log 2>&1; then
    echo "devenv opened a shell without a project" >&2
    exit 1
fi
grep -Fq 'File devenv.nix does not exist' missing-project.log

devenv --offline init
test -s devenv.nix
test -s devenv.yaml

# A local build exercises the writable store and database under bot's seccomp
# profile. Checking the CLI version alone would pass with a read-only store.
out=$(nix build --offline --impure --no-link --print-out-paths --expr '
  derivation {
    name = "botbox-devenv-contract";
    system = builtins.currentSystem;
    builder = "/bin/sh";
    args = [ "-ec" "printf ready > \"$out\"" ];
  }
')
test "$(cat "$out")" = ready

# Garbage collection must keep the tools that were installed in the image.
nix store gc --offline
test ! -e "$out"
devenv --version
nix --version
