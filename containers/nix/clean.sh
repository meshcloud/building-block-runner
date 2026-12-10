#!/bin/sh
# Removes every store path that no profile and no gcroot needs, such as the derivations of a build-time evaluation.
# The eval cache goes too: without the derivations, Nix evaluates a package again despite a cache hit.
set -eu

nix store gc --quiet --option keep-derivations false
rm -rf "${HOME}/.cache/nix"
