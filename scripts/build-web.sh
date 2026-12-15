#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."

# Use the same Bun version even on machines with only Node and npm.
bun_version=1.4.5
if command -v bun >/dev/null && [[ "$(bun --version)" == "$bun_version" ]]; then
    runner=(bun)
else
    runner=(npm exec --yes --package="bun@$bun_version" -- bun)
fi

"${runner[@]}" install --frozen-lockfile --ignore-scripts
"${runner[@]}" run build
