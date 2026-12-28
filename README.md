# SpotEngine

SpotEngine is a self-hosted Spotnet client built with Laravel Go and PostgreSQL. Browse spots in your browser, download NZB files, or connect a Newznab client such as Sonarr or Radarr.

![SpotEngine showing recent spots, category filters, search and NZB downloads](.github/screenshot.png)

![SpotEngine administration showing operations metrics, provider retrieval progress, spot outcomes and recent runs](.github/screenshot-admin.png)

*The screenshots use fictional listings and operational data.*

## Why SpotEngine?

- **Browse by category.** Narrow down results by format, genre, language or platform. Switch to unread spots to see what's new since your last visit.
- **Search titles and descriptions.** PostgreSQL handles full-text search and category filters. The browser and Newznab API use the same catalog.
- **Start browsing during the first scan.** SpotEngine lists recent posts first and fills in descriptions, images and NZB links in the background.
- **Share an installation.** Each user gets a separate API key, read history and optional two-factor authentication.
- **Run it with Docker Compose.** One application image runs the website, scheduler and mail worker. PostgreSQL also handles the queue, sessions and cache.

## Requirements

- Docker with the Compose plugin, or [Go and Node.js](#run-from-source) for a native build.
- A Usenet provider with NNTP access to the `free.pt` group. Check your provider's TLS port and connection limit.
- An NZB downloader, such as SABnzbd or NZBGet, if you want to download the files described by an NZB.

## Install with Docker Compose

Run these commands from the repository root. Compose builds the frontend and Go application and starts PostgreSQL 19 for you.

### 1. Configure SpotEngine

```sh
cp -n .env.example .env
chmod 600 .env
docker compose build http
docker compose run --rm --no-deps -T http key:generate --show
```

On a new installation, paste the entire printed value, including `base64:`, into `APP_KEY` in `.env`. Keep that key private and back it up. If you already have an application key, keep it.

Enter your provider's details in the same file. For example, a plan with 20 available connections could use these settings.

```dotenv
NNTP_HOST=news.example.com
NNTP_PORT=563
NNTP_TLS=true
NNTP_USERNAME=your-username
NNTP_PASSWORD=your-password
NNTP_CONNECTIONS=20
NNTP_WEB_CONNECTIONS=4
```

The four web connections are part of the total. Leave room for any other clients sharing your Usenet account. See [`.env.example`](.env.example) for fallback provider settings and all other options.

The sample database password is for local use. For a server installation, read [Hosting SpotEngine](#hosting-spotengine) before starting PostgreSQL for the first time.

### 2. Create the database and administrator

```sh
docker compose up -d --wait db
docker compose run --rm http migrate --force
docker compose run --rm http spot:admin:create
```

The last command prompts for your username, display name, email and password. Run it before anyone registers. Public registration is closed by default.

### 3. Start the website and retrieve your first spots

```sh
docker compose up -d --no-build --wait http scheduler mail
docker compose exec http ./app spot:retrieve --initial-scan
```

Open [http://localhost:8000](http://localhost:8000) and sign in. The first scan reads up to 10,000 recent article numbers. Some articles are moderation messages or incomplete posts, so the number of listings will be lower.

The scheduler checks for new spots every 15 minutes and fills in missing details every five minutes. Leave it running. To check progress, open **Admin** or run `docker compose logs -f scheduler`.

## Spot retrieval

In a terminal, `spot:retrieve` shows the current article range and `spot:enrich` shows the batch's position in the run. Both advance the processed count after each batch commits. The average speed and ETA appear after the first commit. The ETA covers the current run, including any `--limit`. Enrichment estimates the remaining queue from pending spots and due retries at startup, plus failed spots if you pass `--retry-failed`.

Both commands show the current NNTP connection limit and report changes as other commands start or stop. With 20 connections and four reserved for web requests, one background command can use up to 16. Two active background commands get eight each. Retrieval checks the group across the pool, splits each batch into non-overlapping XOVER ranges and fetches them in parallel. The checkpoint advances only after the whole batch commits. Enrichment distributes HEAD requests across the pool. `NNTP_PIPELINE=true` lets each connection send up to ten HEAD requests at once. It has no effect on XOVER.

Retrieval reuses each connection's group selection for up to a minute. New and replacement connections select the group before fetching articles. Once the current batch finishes using the connections, retrieval can fetch one batch ahead while PostgreSQL writes the current batch. Writes stay in order. If you interrupt the scan, it resumes at the first uncommitted range.

Enrichment selects the next spots while the current HEAD requests are in flight. It then fetches one batch ahead while it checks the fallback provider, parses headers and writes the current batch. This works with either setting of `NNTP_PIPELINE`. Interrupted batches stay eligible under the same retry rules. Prefetching alone never consumes a retry attempt.

Use `--batch-size` on either command to override the configured batch size for one run. This sets the total across all workers. For example, `--batch-size=4500` with 18 available connections requests 250 article numbers per worker. The separate `--limit` option caps the whole run, including any prefetched articles.

If a compressed XOVER reply has invalid framing, retrieval discards that connection and retries the affected range on a fresh connection without compression. When some logins time out or hit the provider quota, retrieval continues with the healthy connections and backs off before trying to expand the pool again.

Add `-v` for one progress line per committed batch in logs. Retrieval reports GROUP checks, setup time, XOVER, processing and database writes. Enrichment reports candidate selection, primary HEAD requests (including connection setup), processing (including fallback requests) and database writes. These timings overlap. Both commands calculate speed from elapsed time and committed work.

Forward lag counts new articles. Even with zero lag, the provider may have older history. The backfill count includes all remaining article numbers down to the provider's oldest available number, including gaps.

To index older posts, run a backfill. Each run resumes where the last one stopped.

```sh
docker compose exec http ./app spot:retrieve --backfill --initial-scan --limit=100000
```

Keep `--initial-scan` for a fast overview scan. Omit it to fetch full headers during retrieval. If you want to fill in missing details immediately, run `docker compose exec http ./app spot:enrich`.

Manual `spot:enrich` runs continue until there are no eligible spots left. Use `--limit=5000` to stop after 5,000 attempts, or `--batch-size=500` to control how many spots commit at a time. The scheduler uses `spot:enrich --scheduled` to apply the configured enrichment limit. Both modes respect the due retry quota and skip exhausted retries unless you pass `--retry-failed`.

### Admin settings

Open **Admin → Settings** to adjust the two batch sizes, enrichment and retry limits, or the four retention periods. Each manual or scheduled run reads these settings once. A change takes effect on the next run without a restart. Saving a shorter retention period leaves existing data in place until the next daily or manual cleanup. The change history records the administrator, time and previous and new values.

An explicit command flag takes priority over an admin setting. **Reset to default** removes the database override when you save, so that field follows the environment again. The table shows the built-in defaults. Initial scan depth and browser caching remain environment-only.

| Setting | Default | What it controls |
| --- | --- | --- |
| `RETRIEVE_INITIAL_ARTICLES` | 10,000 | How far back the first scan starts |
| `RETRIEVE_BATCH_SIZE` | 500 | Batch size for full retrieval and enrichment. If the overview environment variable is unset, it inherits this environment value |
| `RETRIEVE_OVERVIEW_BATCH_SIZE` | 4,500 | Article numbers per overview-only batch, including `--initial-scan` |
| `ENRICH_LIMIT` | 5,000 | Maximum spots to attempt per scheduled enrichment run |
| `ENRICH_RETRY_LIMIT` | 1,000 | Maximum due retries per manual or scheduled enrichment run |
| `CACHE_IMAGE_RETENTION_DAYS` | 30 | How long to keep images on the server |
| `CACHE_IMAGE_BROWSER_DAYS` | 30 | How many days browsers can privately cache spot images. Set to `0` to disable browser caching |
| `CACHE_NZB_RETENTION_DAYS` | 30 | How long to keep cached NZBs |
| `DOWNLOAD_RETENTION_DAYS` | 90 | How long to keep download history |
| `RUN_RETENTION_DAYS` | 90 | How long to keep finished retrieval and enrichment runs |

The scheduler prunes expired files and history daily. Cached files can be fetched again while the provider still has the articles.

### Legacy signatures and moderation

SpotEngine uses [Spotweb's public keys](https://github.com/spotweb/spotweb/blob/a0613bc7562fa9154d3993f3edbeea838b2bfb69/lib/services/Upgrade/Services_Upgrade_Settings.php#L189-L201) in their original roles. Keys 3 and 4 check legacy spot headers. Only key 2 (Team ONG) has global removal authority by default. A personal `DISPOSE` must pass signature and proof-of-work checks and match the verified owner of the target. SpotEngine gives these targets priority within each enrichment queue and still respects retry deadlines and limits.

Self-signed posts (key 7) require proof of work. The SHA-1 digest of the case-sensitive Message-ID including angle brackets must start with two zero bytes. A valid header signature can establish ownership for personal removals even when the XML signature fails. SpotEngine compares full public key fingerprints. A verified XML owner takes precedence, and only verified XML can grant an allowlist exception.

**Authorized removals are permanent.** Legacy signatures carry a risk of forgery. Verification uses OpenSSL 3 or 4 on Linux or Homebrew OpenSSL on macOS. The Docker image includes OpenSSL. Unsupported signatures remain untrusted.

| Setting | Default | Effect |
| --- | --- | --- |
| `SPOTNET_VERIFY_LEGACY_POSTER_SIGNATURES` | `true` | Verify 384-bit and 512-bit poster signatures for ownership, personal removals and allowlists. The old `SPOTNET_VERIFY_LEGACY_USERS` setting applies only when the new one is unset. |
| `SPOTNET_MODERATOR_KEYS` | `team-ong` | Use `none` to disable global moderation or a JSON array of trusted public keys to replace the default. An empty environment value takes the default. |

After changing trust settings, replay previously scanned articles and enrich outstanding targets.

```sh
./app spot:retrieve --replay-moderation
./app spot:enrich --moderation-only
```

Replay reads previously scanned overview ranges from newest to oldest on the configured provider and group. It preserves both checkpoints and never imports new spots. It removes matching historical key 7 posts that fail proof of work and rechecks pending or previously unauthorized personal removals against signed original headers. Applied decisions remain permanent. Rerun after interruption. Use `--limit` to restrict the replay to the newest article numbers. Targeted enrichment processes all eligible moderation targets unless you pass `--limit`. The usual retry policy applies.

## Newznab API

Open **Profile → Manage Newznab API key**, confirm your password and copy your key. In your client, add a **Newznab** indexer using your SpotEngine base URL, the API path `/api` and your personal key. If the client runs in another container, use an address it can reach. Its `localhost` points to the client itself.

Check available categories at [`/api?t=caps`](http://localhost:8000/api?t=caps). All other actions require the case-sensitive `apikey` parameter.

| Action | Purpose |
| --- | --- |
| `search` | Search by text and category |
| `tvsearch` | Find series, seasons and episodes |
| `movie` | Find films by title or external ID |
| `music` | Search the music catalog |
| `details` | Read a spot's details |
| `get` | Download its NZB |

External ID searches match identifiers found in the indexed posts. A title search can still find a release when the poster omitted an IMDb, TMDB or TVDB link.

## Hosting SpotEngine

- Set `APP_ENV=production`, `APP_DEBUG=false` and `APP_URL` to the public HTTPS address. The [nginx example](deploy/nginx.conf) proxies requests to port 8000. Set `TRUSTED_PROXIES` to the proxy address seen by SpotEngine. Keep API keys and password reset links out of access logs.
- Choose a unique `POSTGRES_PASSWORD` before creating the database. Update `DATABASE_URL` for host commands. Compose connects to `db` internally. Set `COMPOSE_DATABASE_URL` explicitly if the password needs URL encoding or you use an external PostgreSQL 19 server.
- For password reset emails, set `MAILTRAP_API_KEY` and a verified `MAIL_FROM_ADDRESS`. Outside production, set `MAILTRAP_SANDBOX_ID` as well. The mail worker delivers queued messages.
- To allow sign-ups, set `REGISTRATION_OPEN=true`. After changing application settings in `.env`, recreate the services with `docker compose up -d --no-build --wait http scheduler mail`.
- Back up PostgreSQL and keep the matching `APP_KEY` separately. The database contains user API keys. Protect it and its backups accordingly.

### Updating

After pulling the latest code, rebuild the image and update the database before replacing the running services.

```sh
docker compose build http
docker compose run --rm http migrate --force
docker compose exec mail ./app queue:restart
docker compose up -d --no-build --wait http scheduler mail
docker compose ps
```

Check [`/ready`](http://localhost:8000/ready) to confirm the website can reach the database and find its tables.

## Run from source

Use Go 1.27.5, Node.js 26 with npm and PostgreSQL 19. The commands below use Compose for PostgreSQL only. Configure your NNTP settings as described above.

```sh
cp -n .env.example .env
chmod 600 .env
docker compose up -d --wait db
npm ci
npm run build
./app key:generate
./app migrate
./app spot:admin:create
./app spot:retrieve --initial-scan
./app
```

Skip key generation and administrator creation on an existing installation. Run `./app schedule:work` and `./app queue:work` in separate terminals for background retrieval and email.

For development, `npm run dev` starts the web server, queue worker and Vite with live reload. Run the scheduler separately. Use `scripts/build.sh` to rebuild only the stripped Go executable.

## Testing

Run `scripts/ci.sh` with `DATABASE_URL` set to an isolated PostgreSQL 19 database. The test role needs permission to create temporary databases. The script runs Go tests with the race detector, checks the frontend and builds the application.

## License

SpotEngine uses the [PolyForm Noncommercial license](LICENSE.md). The [Laravel Go starter license](LICENSE.laravel.md) is included separately.
