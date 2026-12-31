# SpotEngine

SpotEngine is a self-hosted Spotnet client built with Laravel Go and PostgreSQL. Browse spots in your browser, download NZB files, or connect a Newznab client such as Sonarr or Radarr.

![SpotEngine showing recent spots, category filters, search and NZB downloads](.github/screenshot.png)

<details>
<summary>View the operations dashboard</summary>

![SpotEngine administration showing operations metrics, provider retrieval progress, spot outcomes and recent runs](.github/screenshot-admin.png)

</details>

*The screenshots use fictional listings and operational data.*

## Why SpotEngine?

- **Browse by category.** Narrow down results by format, genre, language or platform. Switch to unread spots to see what's new since your last visit.
- **Search the catalog.** PostgreSQL handles title search and category filters. The browser and Newznab API use the same catalog.
- **Start browsing during the first scan.** SpotEngine lists recent posts first and fills in descriptions, images and NZB links in the background.
- **Share an installation.** Each user gets a separate API key, read history and optional two-factor authentication.
- **Run it with Docker Compose.** One application image runs the website, scheduler and queue worker. PostgreSQL also handles the queue, sessions and cache.

## Backfill performance

On an Apple M5 Max with 18 NNTP connections, SpotEngine scanned about **6,000 articles per second**. Scanning all available history took **about 10 minutes**, compared with hours in Spotweb.

Enrichment runs separately from the scan. SpotEngine fetched descriptions, images and NZB links for about **425 spots per second**. Enriching the full history took **about 1 hour and 20 minutes**.

## Requirements

- Docker with the Compose plugin, or [Go and Node.js](#run-from-source) for a native build.
- A Usenet provider with NNTP access to the `free.pt` group. Check your provider's TLS port and connection limit.
- An NZB downloader, such as SABnzbd or NZBGet, if you want to download the files described by an NZB.

## Install with Docker Compose

Run these commands from the repository root. Compose pulls the SpotEngine image from GitHub Container Registry and starts PostgreSQL 19. The web server, scheduler and queue worker share the same image. To pin a version, set `RELEASE` in `.env` to a published tag such as `c481df3`. The default is `latest`.

If the package is private, sign in with `docker login ghcr.io` using an account with read access before pulling the image.

### 1. Configure SpotEngine

```sh
cp -n .env.example .env
chmod 600 .env
docker compose pull http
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
docker compose up -d --no-build --wait http scheduler queue
docker compose exec http ./app spot:retrieve --initial-scan
```

Open [http://localhost:8000](http://localhost:8000) and sign in. The first scan reads up to 10,000 recent article numbers. Some articles are moderation messages or incomplete posts, so the number of listings will be lower.

The scheduler checks for new spots every 15 minutes and fills in missing details every five minutes. Leave it running. To check progress, open **Admin** or run `docker compose logs -f scheduler`.

## Backfill older spots

After the first scan, index the rest of your provider's available history with this command.

```sh
docker compose exec http ./app spot:retrieve --backfill --initial-scan
```

Add `--limit=100000` to scan up to 100,000 article numbers at a time. Each run resumes where the last one stopped. The scheduler fills in missing details in the background.

The [administration guide](DOCUMENTATION.md) covers retrieval, enrichment, batch sizes, retention and moderation.

### Command shortcuts

Run the executable [`spot`](spot) beside `compose.yml` with the `http` service running.

```sh
./spot retrieve
./spot backfill --limit=100000 -v
```

`backfill` resumes the parallel overview scan. Omit `--limit` to scan all remaining history. The scheduler fetches full headers in the background. Use `-v` to see worker counts and timings.

The optional sync commands require a Laravel application with the SpotEngine integration. Set `SPOT_SYNC_DIR` to that project's directory. To run PHP inside its running Compose service, also set `SPOT_SYNC_SERVICE` to the service name.

```sh
export SPOT_SYNC_DIR=/path/to/source-application
./spot user-sync --dry-run
./spot user-sync --limit=100
./spot media-sync --dry-run
./spot media-sync
```

`user-sync` queues provisioning for eligible members. Use `--after-id=N` with the last ID printed to resume, or run `./spot user-sync` for all eligible members. New accounts get **new API keys**. To keep Spotweb keys, import and link verified accounts before provisioning. Already linked accounts keep their keys. Check the source application's queue for completion.

`media-sync` runs `spotengine:sync-metadata`. It mirrors movies, TV shows and aliases, including removal of stale entries. Its dry run reads only the source catalog.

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

Searches match titles. They treat dots, hyphens, slashes and plus signs as spaces, so `The Daily Show` finds `The.Daily.Show.2026.12.27.1080p.WEB-DL`. Put words in quotes to match them in that order.

For movie searches, `imdbid=tt0133093` and `imdbid=0133093` match the same title. Keep all leading zeroes. SpotEngine requires at least seven digits and stores the full identifier as `imdb:tt0133093`.

### Optional movie and TV metadata

By default, ID searches match identifiers in the posts themselves. To also find posts missing those IDs, populate these PostgreSQL tables from your own metadata source. SpotEngine reads them at search time. You can update them without reindexing spots or restarting the server.

| Table | Columns |
| --- | --- |
| `movies` | `id`, `title`, `year`, `imdb_id`, `tmdb_id` |
| `tv_shows` | `id`, `title`, `year`, `imdb_id`, `tmdb_id`, `tvdb_id`, `tvmaze_id` |
| `tv_show_aliases` | `tv_show_id` references `tv_shows.id`, plus one alternate `title` per row |

Supply stable integer IDs or let PostgreSQL generate them. Use full IMDb strings such as `tt0133093`, positive integers for other providers and `NULL` for unknown IDs or years. Each provider ID must be unique within its column in each table. Keep the IDs for a title together on one row. For example, this row lets a search for `tmdbid=603` find a movie posted with only its IMDb link or a title like `The.Matrix.1999.1080p`.

```sql
INSERT INTO movies (title, year, imdb_id, tmdb_id)
VALUES ('The Matrix', 1999, 'tt0133093', 603);
```

All requested IDs must resolve together. A resolved search accepts any linked ID or a matching title phrase. Movies require the release year for title matching. TV searches also check aliases with at least three letters or digits and apply any season, episode or date filters to every result. An explicit conflicting ID for a known provider rules out a spot. If no single row matches all requested IDs, SpotEngine falls back to matching the requested IDs directly.

## Hosting SpotEngine

- Set `APP_ENV=production`, `APP_DEBUG=false` and `APP_URL` to the public HTTPS address. The [nginx example](deploy/nginx.conf) proxies requests to port 8000. Set `TRUSTED_PROXIES` to the proxy address seen by SpotEngine. Keep API keys and password reset links out of access logs.
- Choose a unique `POSTGRES_PASSWORD` before creating the database. Update `DATABASE_URL` for host commands. Compose connects to `db` internally. Set `COMPOSE_DATABASE_URL` explicitly if the password needs URL encoding or you use an external PostgreSQL 19 server.
- Email password resets are enabled by default. Set `MAILTRAP_API_KEY` and a verified `MAIL_FROM_ADDRESS`. Outside production, set `MAILTRAP_SANDBOX_ID` as well.
- The [private provisioning API](DOCUMENTATION.md#account-provisioning) is disabled by default. Enable it with `PROVISIONING_API_TOKEN` to manage accounts from another service. Email password resets and public registration have independent settings.
- If another service manages password resets, set `PASSWORD_RESETS_ENABLED=false`. This hides **Forgot password?**, blocks reset links and removes the need for Mailtrap credentials. Signed-in users can still change their password. Imported Spotweb users keep their API keys but need a password before they can sign in. Keep the `queue` worker running for admin cleanup jobs.
- Set `LOGIN_MESSAGE` to show a plain-text message below the sign-in button. Leave it blank to hide the message.
- To allow sign-ups, set `REGISTRATION_OPEN=true`. After changing application settings in `.env`, recreate the services with `docker compose up -d --no-build --wait http scheduler queue`.
- Back up PostgreSQL and keep the matching `APP_KEY` separately. The database contains user API keys. Protect it and its backups accordingly. Compose stores PostgreSQL files in `data/postgres`. Set `POSTGRES_DATA` to keep them on another disk.

### PostgreSQL memory and disk usage

Compose limits the `db` container to **4 GiB of RAM** and disables swap by setting [`memswap_limit`](https://docs.docker.com/reference/compose-file/container-spec/#memswap_limit) equal to `mem_limit`. These settings apply only to the bundled PostgreSQL server. Override them in `.env`.

| Variable | Default | Purpose |
|---|---|---|
| `POSTGRES_MEMORY_LIMIT` | `4g` | Hard limit for the database container |
| `POSTGRES_SHARED_BUFFERS` | `1GB` | PostgreSQL cache for table and index pages |
| `POSTGRES_EFFECTIVE_CACHE_SIZE` | `3GB` | Planner estimate of available cache, including shared buffers. Reserves no RAM |
| `POSTGRES_WORK_MEM` | `4MB` | Base budget per sort or hash operation. A query may run several at once |
| `POSTGRES_MAINTENANCE_WORK_MEM` | `128MB` | Budget for maintenance operations such as vacuuming and building indexes |
| `POSTGRES_MAX_WAL_SIZE` | `2GB` | Soft disk threshold for checkpoints. The write-ahead log can grow larger during backfills |

If you lower the limit, adjust the buffers and cache estimate too. Leave room for concurrent searches, enrichment and vacuum workers. The kernel can kill PostgreSQL if the container runs out of memory. Check usage during a backfill with `docker stats "$(docker compose ps -q db)"`.

After changing these settings, run `docker compose up -d --wait db` during a maintenance window. Recreating the database container briefly interrupts connections.

### Optional ZFS setup

The default `data/postgres` directory works on ZFS. For a new installation, you can give PostgreSQL its own dataset. Replace `rpool` with your pool name and choose an unused mount point.

```sh
sudo zfs create -o mountpoint=/var/lib/spotengine/postgres -o recordsize=32K \
    -o compression=lz4 -o atime=off -o sync=standard rpool/spotengine
zfs list -o name,mounted,mountpoint rpool/spotengine
```

Once mounted, set `POSTGRES_DATA=/var/lib/spotengine/postgres` in `.env` before the first database start. **Changing this path does not migrate an existing database.**

### Updating

If you pinned a version, update `RELEASE` in `.env` first. Pull the image and update the database before replacing the running services.

```sh
docker compose pull http
docker compose run --rm http migrate --force
docker compose exec queue ./app queue:restart
docker compose up -d --no-build --wait http scheduler queue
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

Skip key generation and administrator creation on an existing installation. Run `./app schedule:work` and `./app queue:work` in separate terminals for background retrieval, email and admin cleanup.

For development, `npm run dev` starts the web server, queue worker and Vite with live reload. Run the scheduler separately. Use `scripts/build.sh` to rebuild only the stripped Go executable.

## Testing

Run `scripts/ci.sh` with `DATABASE_URL` set to an isolated PostgreSQL 19 database. The test role needs permission to create temporary databases. The script runs Go tests with the race detector, checks the frontend and builds the application.

## License

SpotEngine uses the [PolyForm Noncommercial license](LICENSE.md). The [Laravel Go starter license](LICENSE.laravel.md) is included separately.
