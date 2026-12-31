# SpotEngine administration

For installation and the first scan, see the [README](README.md#install-with-docker-compose).

- [Spot retrieval](#spot-retrieval)
  - [Spam reports](#spam-reports)
- [Admin settings](#admin-settings)
- [Account provisioning](#account-provisioning)
- [Legacy signatures and moderation](#legacy-signatures-and-moderation)
  - [Moderation decisions](#moderation-decisions)
  - [Five-day limit](#five-day-limit)
  - [Recheck late global commands](#recheck-late-global-commands)
  - [Replay moderation](#replay-moderation)

## Spot retrieval

To index older posts, run a backfill. Each run resumes where the last one stopped.

```sh
docker compose exec http ./app spot:retrieve --backfill --initial-scan --limit=100000
```

Keep `--initial-scan` for a fast overview scan. Omit it to fetch full headers during retrieval. If you want to fill in missing details immediately, run `docker compose exec http ./app spot:enrich`.

### Spam reports

The scheduler runs `spot:retrieve-reports --limit=100000` every 15 minutes. It checks for new reports first, then works backward through the history available from your provider. To finish the backfill immediately, run the command without a limit.

```sh
docker compose exec http ./app spot:retrieve-reports
```

The spot group (`NNTP_GROUP=free.pt`) and report group (`NNTP_REPORT_GROUP=free.willey`) must be different. Each has its own checkpoints. Use `--backfill` to scan only older reports. In **Admin**, the **Added** column shows the number of reports applied to existing spots.

SpotEngine reads `REPORT <message-id> title` subjects from NNTP overviews and stores only `spots.report_count`. A flag beside a catalog title shows a positive count. Spot details always show the count. Reports alone never remove a spot.

Each batch counts duplicate message IDs once and commits the increments together with its checkpoint. SpotEngine skips reports for spots it has not indexed yet. Backfill spots first when importing history. Report scans do not support `--reset-backfill`. Replaying an article in a later batch or switching to a provider with overlapping history can count it again.

### Enrichment

Manual `spot:enrich` runs continue until there are no eligible spots left. Use `--limit=5000` to stop after 5,000 attempts, or `--batch-size=500` to control how many spots commit at a time. The scheduler uses `spot:enrich --scheduled` to apply the configured enrichment limit. Both modes respect the due retry quota and skip exhausted retries unless you pass `--retry-failed`.

### Progress and logs

In a terminal, cyan highlights progress and the slowest batch stage, green shows throughput and healthy connections, and amber flags pending connections and warnings. Blue marks the ETA and pipeline depth. Set `NO_COLOR=1` for plain text. Redirected status logs such as `./app spot:enrich -v 2>enrich.log` automatically omit color codes.

In a terminal, `spot:retrieve` shows the current article range and `spot:enrich` shows the batch's position in the run. Both advance the processed count after each batch commits. The average speed and ETA appear after the first commit. The ETA covers the current run, including any `--limit`. Enrichment estimates the remaining queue from pending spots and due retries at startup, plus failed spots if you pass `--retry-failed`.

Add `-v` for progress and timing details per committed batch. Retrieval reports GROUP checks, setup time, XOVER, processing and database writes. Enrichment reports candidate selection, primary HEAD requests (including connection setup), processing (including fallback requests) and database writes. These timings overlap. Both commands calculate speed from elapsed time and committed work.

Forward lag counts new articles. Even with zero lag, the provider may have older history. The backfill count includes all remaining article numbers down to the provider's oldest available number, including gaps.

While waiting for the first batch of headers or for new connections, enrichment shows the number of open and opening connections and the HEAD requests completed in full chunks. With `-v` these updates appear in logs every two seconds. Use `-vv` for updates during later HEAD batches too. Only committed spots count toward the overall speed and ETA.

### Connections and batch sizes

Both commands show the current NNTP connection limit and report changes as other commands start or stop. With 20 connections and four reserved for web requests, one background command can use up to 16. Two active background commands get eight each. Retrieval checks the group across the pool, splits each batch into non-overlapping XOVER ranges and fetches them in parallel. The checkpoint advances only after the whole batch commits. Enrichment distributes HEAD requests across the pool.

Set `NNTP_PIPELINE=true` to send multiple HEAD requests per connection before waiting for replies. `NNTP_PIPELINE_DEPTH=auto` is the default when pipelining is enabled. To try it for one run, use `NNTP_PIPELINE=true NNTP_PIPELINE_DEPTH=auto ./app spot:enrich --batch-size=2000 -v`.

Automatic tuning applies to the primary provider during enrichment. The command starts with a depth of up to 10 and compares effective window sizes based on 10, 5, 16, 25, 50 and 100 requests. It balances the last round across the pool and skips duplicate sizes. Each trial measures the median HEAD rate across three full batches using an established pool. The command skips batches that open or replace sockets and restarts the comparison when the batch size or active connection count changes. Failed attempts to add more connections do not reset tuning while the same sockets keep working. A new depth must improve the median by more than 3%. After 30 stable batches at the selected depth, testing resumes. Each run starts fresh. With `-v`, the timing line shows the HEAD rate, open connections and trial depth. Overall spots per second includes processing and writes.

In automatic mode, retrieval and fallback HEAD requests use a maximum of 10. Set `NNTP_PIPELINE_DEPTH` to a number from 1 through 100 to pin the maximum for both commands and both providers. Small batches, balanced rounds and long message IDs can reduce the actual window. The queued command byte limit is the larger of 2 KiB or 128 bytes times the configured ceiling. Neither setting affects XOVER.

Retrieval reuses each connection's group selection for up to a minute. New and replacement connections select the group before fetching articles. Once the current batch finishes using the connections, retrieval can fetch one batch ahead while PostgreSQL writes the current batch. Writes stay in order. If you interrupt the scan, it resumes at the first uncommitted range.

Enrichment selects the next spots while the current HEAD requests are in flight. It then fetches one batch ahead while it checks the fallback provider, parses headers and writes the current batch. This works with either setting of `NNTP_PIPELINE`. Interrupted batches stay eligible under the same retry rules. Prefetching alone never consumes a retry attempt.

Workers claim spots after they connect. If some logins time out or the provider reports a connection limit, healthy workers keep fetching. After a five-second cooldown, enrichment probes up to four additional slots, even during a long batch. If attempts keep failing without gaining connections, it switches to one probe at a time and doubles the cooldown up to a minute. The batch summary counts provider quota refusals separately from timeouts. The pool stays within its current share of the provider limit. If all logins time out, the batch stays uncommitted and no spot consumes a retry. The command cancels outstanding logins once all work is assigned.

If the provider fails partway through a batch, enrichment commits the spots it could settle and stops with an error. The other spots stay eligible and keep their retries. When a provider reports missing articles, enrichment also asks it for the 10 newest spots it has already enriched. Unless more than half of those are still there, SpotEngine treats the reply as an outage and keeps the affected spots. A new installation has nothing to compare with, so it treats 10 or more missing articles in one batch as an outage.

An `AUTHINFO USER` or `AUTHINFO PASS` timeout means a connection stalled during provider login. Check other clients using the account and the provider’s connection limit. If this happens after a restart, try fewer connections with `NNTP_CONNECTIONS=20 ./app spot:enrich -v`. `NNTP_TIMEOUT` sets the timeout in seconds and defaults to 15.

Press Ctrl+C once to stop `spot:enrich` or send `SIGTERM`. The command stops issuing HEAD requests, cancels pending logins and reads the replies already in flight, including prefetched headers. A database write already underway can finish. Uncommitted spots stay eligible. The command sends `QUIT` in parallel on each healthy connection and waits up to two seconds per provider for replies before releasing its lock. Wait for the shell prompt before restarting. The provider controls when slots become available.

A second Ctrl+C or a 15-second drain timeout forces cancellation. Broken or stalled connections may close without `QUIT`, and the provider may keep those slots occupied temporarily.

Use `--batch-size` on either command to override the configured batch size for one run. This sets the total across all workers. For example, `--batch-size=4500` with 18 available connections requests 250 article numbers per worker. The separate `--limit` option caps the whole run, including any prefetched articles.

If a compressed XOVER reply has invalid framing, retrieval discards that connection and retries the affected range on a fresh connection without compression. When some logins time out or hit the provider quota, retrieval continues with the healthy connections and backs off before trying to expand the pool again.

## Admin settings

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

Spot images fit within 800 × 800 pixels and keep their aspect ratio and file format. Smaller images keep their original pixel dimensions. Oversized animations use the first frame as a still cover. SpotEngine resizes existing files on access, during precaching or during daily cleanup, keeping the original expiration date.

SpotEngine uses [Spatie’s image optimizer](https://github.com/spatie/image-optimizer-go) for new and cached covers of any size. Docker includes the tools. For standalone installations, add `jpegoptim` for JPEG, `optipng` for PNG, `cwebp` for WebP and both `avifdec` and `avifenc` for AVIF to `PATH`. Resizing works without them.

SpotEngine keeps an optimized file only if it is valid, smaller and has the same dimensions and format. The lossless WebP and AVIF pass also checks the decoded pixels and skips animations.

The scheduler prunes expired files and history daily. A cleanup started from **Admin → Cleanup** runs on the queue worker, so `./app queue:work` or the Compose `queue` service must be running. Cached files can be fetched again while the provider still has the articles.

## Account provisioning

The provisioning API lets a trusted service manage member accounts. It is **disabled by default**. When `PROVISIONING_API_TOKEN` is missing or empty, SpotEngine registers no provisioning routes. Email password resets stay enabled unless you explicitly set `PASSWORD_RESETS_ENABLED=false`.

### Setup

1. Run the migrations and create your first administrator before provisioning members. The first-admin command requires an empty users table.
2. Keep `/internal/` off the public listener, as in the [nginx example](deploy/nginx.conf). Use loopback or a private network with TLS. SpotEngine checks the client IP after applying `TRUSTED_PROXIES`. Configure proxies to overwrite forwarded headers and preserve the host from `APP_URL`. An unlisted proxy can make public clients appear to come from its private IP.
3. Generate a dedicated token with `openssl rand -hex 32`. Set `PROVISIONING_API_TOKEN` in the server environment and store the same secret in the calling service. A configured token must be at least 32 characters without whitespace. Recreate the HTTP service after changing it. Keep tokens, request headers and credential responses out of logs.

Send `Authorization: Bearer <token>` on every request. Use a permanent, case-sensitive ID from the calling system. IDs accept 1 to 255 ASCII letters, digits, underscores, dots and hyphens, starting with a letter, digit or underscore. Never reuse an ID for another person.

For example, with the private base URL and token in your environment, sync an account with this request.

```sh
curl --fail-with-body --request PUT "$SPOTENGINE_URL/internal/users/member-42" \
  --header "Authorization: Bearer $PROVISIONING_API_TOKEN" \
  --json '{"username":"reader","display_name":"Reader","email":"reader@example.org","active":true}'
```

### Endpoints

| Method and path | Behavior |
| --- | --- |
| `PUT /internal/users/{id}` | Create (`201`) or sync (`200`) the account. Returns `external_id`, `username`, `display_name`, `email` and `active`. |
| `PATCH /internal/users/{id}` | Send `{"active":false}` to suspend access or `{"active":true}` to restore it. Returns `204`. |
| `GET /internal/users/{id}/api-key` | Read the current Newznab key as `{"api_key":"…"}`. |
| `POST /internal/users/{id}/api-key` | Replace the key immediately and return `{"api_key":"…"}`. |
| `POST /internal/users/{id}/password` | Generate a password, store its hash and return `{"password":"…"}` once. Existing two-factor settings remain in place. |
| `DELETE /internal/users/{id}` | Permanently delete the account and return `204`. Use suspension for temporary loss of access. |

PUT requires `username` and `email`. The display name defaults to the supplied username. New accounts start active unless you specify otherwise. Omitting `active` on an existing account preserves its status. Repeating PUT preserves credentials. New members get an API key and no initial password or email. They can set a password by email if resets are enabled, or the calling service can generate one. Both POST endpoints take no body and issue a new credential on every call.

Suspension blocks browser and Newznab access, preserving the key for reactivation. Suspension and password generation invalidate sessions and outstanding reset links. SpotEngine records account changes and key reads in `account_security_events`.

### Errors

PATCH, DELETE, both API key operations and password generation require an existing account. If the client IP is allowed and the bearer token is valid, a lookup that finds no account for the external ID returns `404` with this JSON body.

```json
{
    "code": "provisioning_user_not_found",
    "message": "Provisioning user not found."
}
```

Treat an account as missing only when both the `404` status and the `provisioning_user_not_found` code are present. This includes a repeated DELETE. PUT still creates the account if it is missing.

Blocked IPs receive a generic `404`. Disabled routes and reverse proxies can also produce a `404` without this code. In those cases, check the route, network and proxy configuration before retrying.

Missing or invalid bearer tokens return `401` from an allowed IP. Administrator operations return `403` except for the optional credential access described below. Identity conflicts and unavailable credentials return `409`. Invalid fields return `422`.

### Link an existing account

Matching names and email addresses never grant control of an existing account. To preserve an imported member's key and history, verify their identity and confirm the link on the server. The first argument is their SpotEngine username and the second is the external ID.

```sh
docker compose exec http ./app spot:user:link reader member-42
```

The command refuses previously linked accounts and IDs already in use. By default it also refuses administrators.

### Optional administrator credential access

`PROVISIONING_ALLOW_ADMIN_CREDENTIALS` defaults to `false`. To let administrators manage their own credentials through the calling service, set it to `true` in the server environment and recreate the HTTP service. Review existing links first. The setting applies to **all linked administrators**, including members promoted after linking.

For an unlinked administrator, verify the external ID and run `spot:user:link` as shown above. The operator must explicitly confirm access to the administrator's API key and password. Linking preserves the account, credentials, two-factor settings and history. Only the exact external ID identifies the account on subsequent requests.

The service can read or rotate the Newznab key with `GET` or `POST /internal/users/{id}/api-key` and generate a replacement password with `POST /internal/users/{id}/password`. Inactive accounts cannot use these operations. Required two-factor re-enrollment blocks key access. Password generation revokes sessions and reset links and preserves two-factor requirements. Provisioning can only create ordinary members. Administrator `PUT`, `PATCH` and `DELETE` requests always return `403`.

**Trust boundary.** SpotEngine authenticates the calling service with the bearer token. The service must authenticate the signed-in member, verify ownership of the linked account and derive the external ID from that member before each request. Anyone with the token and private network access could read or replace a linked administrator's API key or reset their password, potentially taking over the account. Keep tokens and credential responses out of logs, traces and security events.

## Legacy signatures and moderation

SpotEngine uses [Spotweb's public keys](https://github.com/spotweb/spotweb/blob/a0613bc7562fa9154d3993f3edbeea838b2bfb69/lib/services/Upgrade/Services_Upgrade_Settings.php#L189-L201) in their original roles. Keys 3 and 4 check legacy spot headers. Only key 2 (Team ONG) has global removal authority by default. A personal `DISPOSE` must pass signature and proof-of-work checks and match the verified owner of the target. SpotEngine gives these targets priority within each enrichment queue and still respects retry deadlines and limits.

Self-signed posts (key 7) require proof of work. The SHA-1 digest of the case-sensitive Message-ID including angle brackets must start with two zero bytes. A valid header signature can establish ownership for personal removals even when the XML signature fails. SpotEngine compares full public key fingerprints. A verified XML owner takes precedence, and only verified XML can grant an allowlist exception.

**Authorized removals are permanent.** Legacy signatures carry a risk of forgery. Verification uses OpenSSL 3 or 4 on Linux or Homebrew OpenSSL on macOS. The Docker image includes OpenSSL. Unsupported signatures remain untrusted. If SpotEngine cannot load OpenSSL, it refuses to start. To run without it, set `SPOTNET_MODERATOR_KEYS=none` and `SPOTNET_VERIFY_LEGACY_POSTER_SIGNATURES=false`.

| Setting | Default | Effect |
| --- | --- | --- |
| `SPOTNET_VERIFY_LEGACY_POSTER_SIGNATURES` | `true` | Verify 384-bit and 512-bit poster signatures for ownership, personal removals and allowlists. The old `SPOTNET_VERIFY_LEGACY_USERS` setting applies only when the new one is unset. |
| `SPOTNET_MODERATOR_KEYS` | `team-ong` | Use `none` to disable global moderation or a JSON array of trusted public keys to replace the default. An empty environment value takes the default. |

### Moderation decisions

Open **Admin → Moderation** to see verified removal commands. **Target** identifies the spot, **Command** identifies the removal request and **Signer** identifies the key that signed it. A **Global moderator** badge means SpotEngine trusts that key to remove other people's spots.

| Outcome | What happened |
| --- | --- |
| Applied | SpotEngine removed the spot from the local catalog or blocked its insertion. Future scans cannot restore it. |
| Late | A personal removal arrived through normal retrieval and its signed timestamp was more than 120 hours after the spot. Older installations may also have [global commands to recheck](#recheck-late-global-commands). |
| Unauthorized | The signature verified, but the signer lacked global authority and SpotEngine could not verify a matching owner key. The command did not remove the spot. |
| Pending | SpotEngine is waiting for the target spot or the details needed to check ownership. |
| Already removed | Another command already removed the same target. |

**Posted** is the signed time of the removal command. **Recorded** is when SpotEngine stored it. **Decided** is when SpotEngine assigned the outcome and stays blank while the command is pending.

### Five-day limit

| Signer | Normal forward retrieval | Backfill |
| --- | --- | --- |
| Trusted global moderator | No time limit | No time limit |
| Verified original poster | Up to and including 120 hours | No time limit |

SpotEngine compares **Posted** with the target spot's original posting time, which the log does not show. Import delays never count. The [Spotweb discussion of Spotnet 1.8.5.8](https://github.com/spotweb/spotweb/issues/133) describes the personal limit. [Spotweb also checks the age only for personal removals](https://github.com/spotweb/spotweb/blob/a0613bc7562fa9154d3993f3edbeea838b2bfb69/lib/services/Retriever/Services_Retriever_Spots.php#L739-L763).

SpotEngine waives the personal time limit when importing historical commands during the initial backward scan or a backfill. Signature, proof-of-work and owner checks still apply. SpotEngine remembers how it received the command, even if the target or ownership details arrive later. A backfill can reconsider a previously late personal command when it encounters the same signed command again. A moderation replay alone does not grant this exemption.

### Recheck late global commands

After upgrading and running migrations, run this once on installations that used the old global time limit.

```sh
./app spot:recheck-global-moderation
```

The command uses the global trust recorded when each command was verified. It processes only **Late** global commands in batches of up to 500 targets, without contacting Usenet or moving either checkpoint. It permanently removes matching spots and their download history. Duplicate removals count once. Missing targets stay pending unless a retained decision already blocks them. You can safely rerun the command after an interruption.

Older records lack a backfill flag. The upgrade keeps the five-day limit on those personal commands until a backfill encounters them again.

### Replay moderation

After changing trust settings, replay previously scanned articles and enrich outstanding targets.

```sh
./app spot:retrieve --replay-moderation
./app spot:enrich --moderation-only
```

Replay reads previously scanned overview ranges from newest to oldest on the configured provider and group. It preserves both checkpoints and never imports new spots. It removes matching historical key 7 posts that fail proof of work and rechecks pending or previously unauthorized personal removals against signed original headers. Applied decisions remain permanent. Rerun after interruption. Use `--limit` to restrict the replay to the newest article numbers. Targeted enrichment processes all eligible moderation targets unless you pass `--limit`. The usual retry policy applies.
