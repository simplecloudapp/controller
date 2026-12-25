#!/usr/bin/env bash

set -euo pipefail

go test -count=1 -run '^TestForbiddenDatabaseDependencies' ./internal/architecture
echo "database dependency guard: 0 db.Queries and 0 db.Querier references outside internal/db and cmd"
