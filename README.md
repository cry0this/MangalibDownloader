# MangalibDownloader

Downloader for manga from mangalib.me. Available as an interactive CLI and as a web service with an admin UI.

## CLI

```
MangalibDownloader download [url] [flags]
```

| Flag | Default | Description |
|---|---|---|
| `-p, --downloads-dir` | `downloads` | download directory |
| `-c, --threads` | `2` | concurrent page downloads |
| `-a, --retry-attempts` | `10` | request retry attempts |
| `-d, --retry-delay` | `1000` | retry delay (ms) |
| `-t, --timeout` | `5` | request timeout (s) |
| `-f, --auth-token-file` | `auth-token.txt` | mangalib auth token file |
| `-l, --log-file` | `mangalib-downloader.log` | log file |
| `--debug` | — | debug logging |

## Web server

```
MangalibDownloader serve [flags]
```

Runs a job queue with a web admin UI: paste a manga URL to open its page
with cover and chapter selection, watch live progress, cancel jobs. The
main list groups all downloads by manga: each manga shows a combined
chapter history (chips) and a "More chapters" button to queue additional
chapters without re-entering the URL.

| Flag | Env | Default | Description |
|---|---|---|---|
| `--addr` | `MD_ADDR` | `:8080` | listen address |
| `--data-dir` | `MD_DATA_DIR` | `data` | downloads + job state |
| `--password` | `MD_PASSWORD` | — | UI password (empty disables auth) |
| `--auth-token` | `MD_AUTH_TOKEN` | — | mangalib auth token |
| `--threads` | `MD_THREADS` | `4` | concurrent pages per chapter |
| `--chapter-threads` | `MD_CHAPTER_THREADS` | `2` | concurrent chapters per job (`1` = sequential) |
| `--max-jobs` | `MD_MAX_JOBS` | `2` | concurrent manga jobs |
| `--valkey-addr` | `MD_VALKEY_ADDR` | — | valkey/redis address for tasks and settings storage |

The server logs to stdout/stderr only (no log file); see `docker compose logs`.

Job state and settings persist and survive restarts (interrupted jobs are
marked failed). With `MD_VALKEY_ADDR` set, both are stored in valkey (the
docker compose file runs a valkey container on an internal network only);
otherwise they are kept in `data/jobs.json` and `data/settings.json`.

Runtime settings (auth token, refresh token, threads, chapter threads, max
jobs, timeout, retry attempts, cache max age) are editable on the `/settings` page and apply immediately;
the environment variables serve only as initial defaults on the first start.
`MD_PASSWORD`, `MD_DEBUG`, `MD_ADDR` and `MD_DATA_DIR` are environment-only.

### mangalib OAuth login

Restricted (18+) manga are only returned by the mangalib API for authorized
requests. The web UI can obtain a token automatically:

1. open `/settings` and click "log in via mangalib" (or go to `/auth/login`);
2. log in on auth.lib.social — you are redirected back to `/auth/callback`;
3. the service stores the token pair; the access token is refreshed from the
   refresh token automatically, so restricted manga keep working long-term.

A token can also be pasted into the settings manually: copy the full value
from the browser (DevTools → Application → Local Storage → `auth`, or the
`Authorization` request header) including the `Bearer ` prefix — the prefix is
stripped automatically. Paste the access token into "mangalib auth token" and,
if available, the refresh token into "mangalib refresh token" so the access
token is refreshed automatically.

## Docker

```
docker compose up -d --build
```

Then open http://localhost:8080 (password from `MD_PASSWORD`).

Or build manually:

```
docker build -t mangalib-downloader .
docker run -p 8080:8080 -e MD_PASSWORD=secret -v mangalib-data:/app/data mangalib-downloader
```

The image defaults to `serve` (web mode). CLI mode is available via entrypoint override:

```
docker run --rm --entrypoint mangalib-downloader -v $(pwd)/downloads:/app/data/downloads mangalib-downloader download "https://mangalib.me/ru/manga/..."
```