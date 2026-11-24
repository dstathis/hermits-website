#!/usr/bin/env bash
set -euo pipefail

# Run the full test suite with a temporary PostgreSQL container.
# Usage: ./scripts/test.sh

cd "$(dirname "$0")/.."

DC="docker compose -p hermits-test -f docker-compose.test.yml"

# set -e aborts this script the moment `go test` fails, so tear the database
# down from an EXIT trap. Otherwise a failing run leaves the container holding
# port 5433 and the next run tests against dirty state.
trap '$DC down' EXIT

echo "==> Starting test database..."
$DC up -d db

echo "==> Waiting for database to be ready..."
for i in $(seq 1 30); do
    if $DC exec -T db pg_isready -U hermits_test >/dev/null 2>&1; then
        break
    fi
    sleep 1
done

export TEST_DATABASE_URL="postgres://hermits_test:hermits_test@localhost:5433/hermits_test?sslmode=disable"

echo "==> Running tests..."
go test -v -count=1 -p 1 ./...
