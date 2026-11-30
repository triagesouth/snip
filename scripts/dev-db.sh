#!/usr/bin/env sh
# local postgres for dev, data goes to .pgdata/
#   ./scripts/dev-db.sh start | stop | status | reset | psql
set -eu
cd "$(dirname "$0")/.."

DATA="$PWD/.pgdata"
PORT=5433
[ -n "${PG_BIN:-}" ] && PATH="$PG_BIN:$PATH"

case "${1:-start}" in
  start)
    if [ ! -d "$DATA" ]; then
      # trust is ok, it only listens on localhost
      initdb -D "$DATA" -U snip --auth=trust --encoding=UTF8 --locale=C >/dev/null
      printf "\nport = %s\nlisten_addresses = 'localhost'\n" "$PORT" >> "$DATA/postgresql.conf"
    fi
    pg_ctl -D "$DATA" -l "$DATA/server.log" -w start
    psql -p "$PORT" -U snip -d postgres -tAc "SELECT 1 FROM pg_database WHERE datname = 'snip'" | grep -q 1 \
      || createdb -p "$PORT" -U snip snip
    echo "database: postgres://snip@localhost:$PORT/snip"
    ;;
  stop)   pg_ctl -D "$DATA" -m fast stop ;;
  status) pg_ctl -D "$DATA" status ;;
  reset)
    [ -f "$DATA/postmaster.pid" ] && pg_ctl -D "$DATA" -m fast stop
    rm -rf "$DATA"
    echo "removed $DATA, run 'start' to create a fresh one"
    ;;
  psql)   psql -p "$PORT" -U snip snip ;;
  *) echo "usage: $0 start|stop|status|reset|psql" >&2; exit 1 ;;
esac
