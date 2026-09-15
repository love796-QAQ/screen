#!/usr/bin/env bash
set -euo pipefail
repo=${1:?pass repository path}
container=connection-business-auth-pg
docker rm -f "$container" >/dev/null 2>&1 || true
docker run -d --name "$container" -e POSTGRES_USER=tenant_test -e POSTGRES_PASSWORD=secret -e POSTGRES_DB=tenant_isolation_test -p 55434:5432 postgres:16-alpine >/dev/null
trap 'docker rm -f "$container" >/dev/null 2>&1 || true' EXIT
until docker exec "$container" psql -U tenant_test -d tenant_isolation_test -c 'SELECT 1' >/dev/null 2>&1; do sleep 1; done
docker exec -i "$container" psql -v ON_ERROR_STOP=1 -U tenant_test -d tenant_isolation_test < "$repo/server/db/schema.sql"
while IFS= read -r migration; do docker exec -i "$container" psql -v ON_ERROR_STOP=1 -U tenant_test -d tenant_isolation_test < "$migration"; done < <(find "$repo/server-go/cmd/server/migrations" -maxdepth 1 -type f -name '[0-9][0-9][0-9]_*.sql' ! -name '033_*' | sort)
docker cp "$repo/server-go/cmd/server/migrations/033_connection_business_authorization.sql" "$container:/tmp/033_connection_business_authorization.sql"
docker exec -i "$container" psql -v ON_ERROR_STOP=1 -U tenant_test -d tenant_isolation_test < "$repo/server-go/scripts/test-033-connection-business-authorization.sql"
