# snip

URL shortener with click statistics. Self-hosted, PostgreSQL as the only dependency.

```
$ snip new https://github.com/triagesouth/snip --code repo
http://127.0.0.1:8080/repo

$ snip stats repo --days 3
2026-11-27                                  0
2026-11-28                                  0
2026-11-29  ██████████████████████████████  4 (1 visitor)

top referrers
       2  news.ycombinator.com
       1  reddit.com
       1  direct
```

## Quick start (Windows)

Double-click `start.bat`. It starts the local database, asks for a password, builds and starts the server and opens a second window where you can use the CLI right away.

The password protects creating and deleting links. Redirects stay public. Stop everything with Ctrl+C.

Needs Go and PostgreSQL (see below).

## How it's split up

| Part | Language | |
| --- | --- | --- |
| `server/` | Go | HTTP server: redirects and the REST API, runs the migrations on startup |
| `server/migrations/` | SQL, PL/pgSQL | Schema, code generation, click recording, daily rollups, stats queries |
| `tests/sql/` | SQL | Tests for the database functions, run inside a transaction that gets rolled back |
| `cli/` | Python | `snip` command line client, no dependencies |
| `bench/` | Java | Load tester using virtual threads |

Most of the logic sits in the database. A redirect is a single call to `snip_hit()`, which checks the link, counts the click and stores it in one round trip. Expiry and click limits are part of the `UPDATE` itself, so a link with `max_clicks = 100` stops at exactly 100 even when hundreds of requests come in at the same time.

## Features

- Random codes without look-alike characters (no `0/O`, `1/l/I`), or your own code
- Optional expiry (`2h`, `7d`) and click limit
- Clicks per day, unique visitors per day and top referrers
- Disable a link without deleting it (returns `410 Gone`)
- Visitors are a salted SHA-256 of IP + user agent + date. No IPs are stored and the hash changes every day.
- Raw clicks can be pruned with `snip_prune_clicks()`, the daily totals stay

## Running it

You need Go 1.22+ and PostgreSQL.

Start a local database (data goes to `.pgdata/`):

```powershell
./scripts/dev-db.ps1 start     # Windows
./scripts/dev-db.sh start      # Linux / macOS
```

Start the server:

```sh
cd server
export SNIP_DATABASE_URL=postgres://snip@localhost:5433/snip
export SNIP_TOKEN=some-long-random-string
go run .
```

### Settings

| Variable | Default | |
| --- | --- | --- |
| `SNIP_DATABASE_URL` | - | required, e.g. `postgres://user:pass@host:5432/snip` |
| `SNIP_ADDR` | `127.0.0.1:8080` | listen address |
| `SNIP_BASE_URL` | `http://<SNIP_ADDR>` | used to build the short URLs in API responses |
| `SNIP_TOKEN` | - | required for `/api/*` when set. Redirects are always public. |
| `SNIP_SALT` | random | salt for visitor hashes. Set it, otherwise visitor counts reset on restart. |
| `SNIP_TRUST_PROXY` | - | `1` to read the client IP from `X-Forwarded-For` |
| `SNIP_LOG_REQUESTS` | - | `1` to log every request |

The connection pool size can be set in the URL: `...?pool_max_conns=20`.

## API

All `/api` routes need `Authorization: Bearer <SNIP_TOKEN>` if a token is set.

| Method | Path | |
| --- | --- | --- |
| GET | `/{code}` | redirect (`302`), `404` if unknown, `410` if disabled, expired or out of clicks |
| POST | `/api/links` | `{"url": "...", "code"?: "...", "expires_in"?: "7d", "max_clicks"?: 100}` |
| GET | `/api/links?limit=50` | newest links with status and 24h numbers |
| GET | `/api/links/{code}` | one link |
| PATCH | `/api/links/{code}` | `{"disabled": true}` |
| DELETE | `/api/links/{code}` | delete the link and its stats |
| GET | `/api/links/{code}/stats?days=30` | clicks and visitors per day, top referrers |

## CLI

```sh
python cli/snip_cli.py new https://example.com --expires 7d --max 100
python cli/snip_cli.py ls
python cli/snip_cli.py stats CODE
python cli/snip_cli.py disable CODE
```

Reads `SNIP_URL` and `SNIP_TOKEN` from the environment.

## Load test

```sh
java bench/SnipBench.java http://127.0.0.1:8080/repo -c 64 -n 20000
```

On my machine with a local database: about 870 redirects per second, all hitting the same link (which is the worst case, every request updates the same row). p50 latency 54 ms.

## Tests

```sh
cd server && go test ./...
psql -p 5433 -U snip -d snip -v ON_ERROR_STOP=1 -f tests/sql/functions_test.sql
cd cli && python -m unittest
java bench/SnipBench.java --self-test
```

## License

MIT
