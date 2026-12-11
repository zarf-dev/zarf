#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# SPDX-FileCopyrightText: 2021-Present The Zarf Authors
#
# Run from the repository root: bash hack/verify-cli-dependencies.sh
# Check production CLI dependencies, including transitive imports, for every
# release target. Add unwanted package paths to hack/cli-dependency-denylist.txt.

set -euo pipefail

inventory=$(mktemp)
trap 'rm -f "$inventory"' EXIT
status=0

for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  echo "Checking CLI dependencies for $target"
  if ! CGO_ENABLED=0 GOOS="${target%/*}" GOARCH="${target#*/}" \
    go list -deps -f '{{.ImportPath}}{{range .Imports}} {{.}}{{end}}' . > "$inventory"; then
    status=1
    continue
  fi

  if ! awk -v target="$target" '
    NR == FNR {
      if (NF && $1 !~ /^#/) {
        forbidden[$1] = 1
      }
      next
    }
    {
      packages[$1] = 1
      for (i = 2; i <= NF; i++) {
        importers[$i] = importers[$i] (importers[$i] == "" ? "" : ", ") $1
      }
    }
    END {
      for (pkg in packages) {
        for (f in forbidden) {
          if (pkg == f || index(pkg, f "/") == 1) {
            printf "%s: %s (imported by %s)\n", target, pkg, importers[pkg]
            failed = 1
            break
          }
        }
      }
      exit failed
    }
  ' hack/cli-dependency-denylist.txt "$inventory" | sort; then
    status=1
  fi
done

exit "$status"
