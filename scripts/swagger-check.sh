#!/usr/bin/env bash

set -euo pipefail

# Regenerate the OpenAPI spec with the swag version pinned in go.mod and fail
# if it differs from the committed one. The controller serves the committed
# spec, so a stale or differently generated spec would ship as is.
generated="$(mktemp -d)"
trap 'rm -rf "${generated}"' EXIT

if ! go tool swag init -q -g internal/web/docs.go -o "${generated}/docs" --v3.1 \
	>"${generated}/swag.log" 2>&1; then
	cat "${generated}/swag.log" >&2
	exit 1
fi

if ! diff -r "${generated}/docs" internal/web/docs >/dev/null; then
	diff -ru internal/web/docs "${generated}/docs" 2>/dev/null | head -n 60 >&2 || true
	echo "internal/web/docs is stale; run make swagger and commit the result" >&2
	exit 1
fi
echo "swagger check: internal/web/docs matches the generated spec"
