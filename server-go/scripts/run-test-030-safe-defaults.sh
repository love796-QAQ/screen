#!/usr/bin/env bash
set -euo pipefail

repo=${1:?pass the repository path as argument}
container=role-defaults-pg
docker rm -f "$container" >/dev/null 2>&1 || true
docker run -d --name "$container" -e POSTGRES_USER=tenant_test -e POSTGRES_PASSWORD=secret -e POSTGRES_DB=tenant_isolation_test -p 55432:5432 postgres:16-alpine >/dev/null
until docker exec "$container" psql -U tenant_test -d tenant_isolation_test -c 'SELECT 1' >/dev/null 2>&1; do sleep 1; done
docker exec -i "$container" psql -v ON_ERROR_STOP=1 -U tenant_test -d tenant_isolation_test < "$repo/server/db/schema.sql"
while IFS= read -r migration; do
  docker exec -i "$container" psql -v ON_ERROR_STOP=1 -U tenant_test -d tenant_isolation_test < "$migration"
done < <(find "$repo/server-go/cmd/server/migrations" -maxdepth 1 -type f -name '[0-9][0-9][0-9]_*.sql' ! -name '030_*' | sort)
cd "$repo/server-go/scripts"
docker cp "$repo/server-go/cmd/server/migrations/030_builtin_role_safe_defaults.sql" "$container:/tmp/030_builtin_role_safe_defaults.sql"
docker exec -i "$container" psql -v ON_ERROR_STOP=1 -U tenant_test -d tenant_isolation_test < test-030-safe-defaults.sql
