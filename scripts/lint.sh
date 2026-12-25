#!/usr/bin/env bash

set -euo pipefail

if ! command -v golangci-lint >/dev/null 2>&1; then
	echo "golangci-lint v2 is required; install the version pinned in .depot/workflows/build.yml" >&2
	exit 1
fi

major_version="$(golangci-lint version --short 2>/dev/null | sed -E 's/^v?([0-9]+).*/\1/')"
if [[ "${major_version}" != "2" ]]; then
	echo "golangci-lint v2 is required; found $(golangci-lint version 2>&1)" >&2
	exit 1
fi

echo "Linting entire repository"
exec golangci-lint run ./...
