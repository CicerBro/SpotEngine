#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
go mod verify
export SPOT_TEST_DATABASE_URL="${SPOT_TEST_DATABASE_URL:-${DATABASE_URL:?provide an isolated PostgreSQL 19 DATABASE_URL}}"
go generate ./categories
go run ./scripts/check-boundaries.go
go vet ./...
go test -race ./...
npm ci --no-audit --no-fund
npm run types:check
npm run check
npm run build
node scripts/check-binary.mjs
