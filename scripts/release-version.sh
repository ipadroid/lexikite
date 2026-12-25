#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
version=$(cat VERSION)
if [[ ! "$version" =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  echo 'VERSION must contain a version such as 0.1.0.' >&2
  exit 1
fi
if [[ $# -gt 0 && "$1" != "v$version" ]]; then
  echo "Tag $1 does not match v$version." >&2
  exit 1
fi
printf '%s\n' "$version"
