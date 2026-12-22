#!/bin/sh
set -eu

if [ -z "${MES_APP_PASSWORD:-}" ]; then
  echo "ERROR: MES_APP_PASSWORD is required to configure least-privilege role mes_app" >&2
  exit 1
fi

psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" -v app_pass="$MES_APP_PASSWORD" <<'EOSQL'
SELECT format('ALTER ROLE mes_app WITH LOGIN PASSWORD %L', :'app_pass') \gexec
EOSQL
