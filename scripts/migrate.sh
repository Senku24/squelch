#!/bin/sh
# Applies db/migrations/*.up.sql in order, once each, recording them in schema_migrations.
# Uses psql against $DATABASE_URL when psql is installed, otherwise psql inside the compose
# Postgres container. Each migration and its record commit in one transaction.
set -eu
cd "$(dirname "$0")/.."
DATABASE_URL=${DATABASE_URL:-postgres://squelch:squelch@localhost:55432/squelch?sslmode=disable}

psql_run() {
	if command -v psql >/dev/null 2>&1 && psql "$DATABASE_URL" -Atqc 'SELECT 1' >/dev/null 2>&1; then
		psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -q "$@"
	else
		docker compose -f infra/docker-compose.yml exec -T postgres psql -U squelch -d squelch -v ON_ERROR_STOP=1 -q "$@"
	fi
}

psql_run -c "CREATE TABLE IF NOT EXISTS schema_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())"
# Databases migrated before schema_migrations existed: 0001 is recorded if its tables exist.
psql_run -c "INSERT INTO schema_migrations (version)
	SELECT '0001_init' WHERE to_regclass('public.feed') IS NOT NULL
	ON CONFLICT DO NOTHING"

for f in db/migrations/*.up.sql; do
	v=$(basename "$f" .up.sql)
	if [ "$(psql_run -Atc "SELECT 1 FROM schema_migrations WHERE version = '$v'")" = "1" ]; then
		continue
	fi
	echo "Applying $v"
	{ cat "$f"; printf "\nINSERT INTO schema_migrations (version) VALUES ('%s');\n" "$v"; } | psql_run -1 -f -
done
echo "Migrations up to date"
