# SpotEngine on Laravel Go

**Start with an empty PostgreSQL 19 database. Carry over only existing user accounts and their API keys.** SpotEngine assigns fresh user IDs and retrieves its own catalog from Usenet.

[Decisions](#decisions) · [Architecture](#runtime-and-package-boundaries) · [Commands](#command-mapping) · [Accounts and 2FA](#accounts-and-access) · [Existing users](#existing-users) · [Public IDs](#public-spot-ids) · [Search](#postgresql-and-search) · [UI and API](#browsing-and-newznab) · [Retrieval](#nntp-retrieval-and-files) · [NZB cache](#compressed-nzb-cache) · [nginx](#nginx-configuration) · [Binary updates](#graceful-binary-updates) · [Risks](#risks) · [Implementation phases](#phased-implementation)

## Scope

Build a Laravel Go application with Inertia, React and TypeScript. Preserve SpotEngine's browsing, retrieval, downloads, search, administration and Newznab capabilities. Add Laravel Go's built-in two-factor authentication (2FA).

Develop on a separate `laravel-go` branch in this repository. Keep `master` available in a second worktree as the PHP reference, starting at [`044109b`](https://github.com/CicerBro/SpotEngine/tree/044109b995d54f3a1972cf8e29be304a7e222175). Use the PHP tests as a behavior checklist and consult Spotweb for protocol details.

SpotEngine PHP has no production data. Replace its schema, routes, commands, configuration, caches and deployment layout freely. Leave all historical data behind, including read markers, downloads, preferences, sessions, old URLs and retrieval progress. Watchlists, saved filters, comments, reports and live TV or movie metadata lookups remain outside the first release.

## Decisions

| Area | Choice | Why |
| --- | --- | --- |
| [Development](#scope) | Build on `laravel-go` and keep PHP on `master` in a second worktree. | Both applications can use the repository root while PHP remains available for comparison. |
| [Framework](#runtime-and-package-boundaries) | Pin a tested Laravel Go revision with Argon2id, including a development commit if needed. Keep protocol packages independent of Laravel. | Framework upgrades can be tested separately from Spotnet parsing and NNTP behavior. |
| [Web UI](#inertia-and-react) | Use Inertia, React and TypeScript with server-side authorization. | The browser can share application operations with Newznab without a separate frontend API. |
| [Data and search](#postgresql-and-search) | Start with empty PostgreSQL 19 tables. Use PostgreSQL for search, sessions, cache, locks and the job queue. Compile categories into Go. | Listings and counts see committed changes immediately. Deployment needs one data service. |
| [Existing users](#existing-users) | Copy active human accounts and exact API keys once. Assign new IDs, promote the operator explicitly and rebuild the catalog from Usenet. | Existing clients keep their credentials. SpotEngine owns its schema and administrator roles. |
| [Accounts](#accounts-and-access) | Use framework sessions, policies, Argon2id, optional 2FA and queued Mailtrap reset links. | Imported users can choose their first password without bringing over old hashes. |
| [Newznab](#newznab-client-contract) | Support seven canonical actions. Every active user has all categories. Issue 40-character keys for new accounts and rotations. | Clients follow fresh links and authenticate independently of browser sessions. |
| [Spot identity](#public-spot-ids) | Use UUIDv7 publicly, `bigint` for joins and NNTP message IDs for deduplication. | Replaying an article preserves its links. Backfill keeps the original posting order. |
| [Retrieval](#nntp-retrieval-and-files) | Reserve HTTP capacity and divide the remaining connections dynamically among active commands. Retrieve every 15 minutes and enrich every 5 minutes. | A backfill leaves room for interactive requests. Brief overlap during rebalancing lets jobs finish work already in progress. |
| [Spot removal](#permanent-moderation) | Permanently delete [invalid spots](#invalid-spots) and targets of authorized moderation commands. Retry temporary failures. | A retained moderation decision prevents a later scan from recreating the deleted spot. |
| [NZB storage](#compressed-nzb-cache) | Store one gzip copy. Pass it through when accepted and stream plain XML otherwise. | Cache hits avoid recompression while clients can still request an ordinary NZB. |
| [Deployment](#graceful-binary-updates) | Run one HTTP instance behind nginx and restart it on the same port. Use the same binary for cron and queue workers. | Brief HTTP interruptions are acceptable. Retrieval and queued jobs must survive updates. |

## Runtime and package boundaries

Start from the [Laravel Go application skeleton](https://laravel.com/go/docs/installation) in the root of the Go branch. Pin the framework and frontend dependencies. Review framework upgrades separately while the Go APIs evolve.

Build one application binary with prebuilt frontend assets. Use the same image for three roles. PostgreSQL 19 handles persistence, search, sessions, shared cache, locks and the job queue. The production stack needs no PHP, Node.js, Valkey or Manticore service.

| Role | Invocation | Responsibility |
| --- | --- | --- |
| HTTP | `./app` | Serve Inertia pages, Newznab and media from the Go HTTP server. |
| Scheduler | `./app schedule:run` every minute | Use [Laravel scheduling](https://laravel.com/go/docs/scheduling) for the jobs below. Manual and scheduled invocations share locks and NNTP connection limits. |
| Queue | Supervised `./app queue:work --concurrency=2` | Deliver password reset mail to Mailtrap and run cleanups started by an administrator via the [database queue](https://laravel.com/go/docs/queues), independently of retrieval. The second slot keeps a long cleanup from delaying mail. |

| Scheduled work | Frequency | Scope |
| --- | --- | --- |
| `spot:retrieve` | Every 15 minutes | Retrieve new articles and advance committed checkpoints. |
| `spot:enrich` | Every 5 minutes | Process recent pending spots and a bounded share of [due retries](#enrichment-order-and-concurrency), oldest due first. Leave exhausted retries for manual or on-demand recovery. |
| `spot:prune-cache` | Daily | Remove expired, damaged and orphaned cache files. |
| Download history cleanup | Daily | Apply the independent history retention period. |
| [Run history cleanup](#retrieval-and-enrichment-history) | Daily | Prune retrieval and enrichment runs that ended more than 90 days ago. |

Run one HTTP process behind the existing [nginx reverse proxy](#nginx-configuration) in production. The Go server can run directly in development.

```mermaid
flowchart TD
    Browser[Inertia + React] --> Proxy[Production proxy, e.g. nginx]
    Clients[Newznab clients] --> Proxy
    Proxy --> Web[Web handlers and session guard]
    Proxy --> API[API handler and key guard]
    Operator[Operator or scheduler] --> CLI[Commands]
    Web --> App[SpotEngine packages]
    API --> App
    CLI --> App
    App --> DB[(PostgreSQL 19)]
    DB --> Worker[Queue worker]
    Worker --> Mail[Mailtrap Email API]
    App --> Files[Image and NZB cache]
    App --> Protocol[Spotnet and NNTP]
    Protocol --> Usenet[Usenet providers]
```

Follow the [framework directory structure](https://laravel.com/go/docs/structure). Add packages when a feature needs them. Keep dependencies explicit and interfaces small.

| Package or directory | Responsibility |
| --- | --- |
| `bootstrap/`, `routes/`, `middleware/` | Wire services, session and API guards, rate limits, Inertia and error responses. |
| `handlers/`, `policies/` | Validate input, authorize actions and return pages, XML or files. Keep permission checks on the server. |
| `models/`, `database/` | Laravel models, migrations, factories and seeds. Use parameterized SQL for bulk writes and PostgreSQL-specific queries. |
| `services/`, `commands/`, `listeners/` | Wire dependencies, register CLI operations and schedules, and record successful logins. Reuse application operations across CLI and HTTP. |
| `mails/` | Deliver Laravel's rendered account emails through Mailtrap. |
| `spotweb/` | Read existing accounts for one-time setup. Keep the running app independent of the old database. |
| `spots/` | Spot writes, read state, enrichment decisions, moderation, allowlists and blocklists. |
| `categories/`, `newznab/` | Compile category definitions into the binary. Translate Newznab parameters and render capabilities, RSS and XML errors. |
| `search/` | One concrete PostgreSQL query implementation for browsing and Newznab. |
| `bbcode/` | Parse descriptions into typed nodes for React. |
| `nntp/`, `spotnet/` | Transport and framing in `nntp`. Parsing, decoding and signature verification in `spotnet`. Both work without HTTP or a database. |
| `retrieval/`, `downloads/` | Coordinate scans, enrichment and checkpoints. Assemble NZBs and images, manage file caches and record downloads. |
| `resources/js/` | Typed Inertia pages, shared layouts, components and hooks. |

Keep `nntp`, `spotnet`, `bbcode`, `categories` and `newznab` independent of Laravel and application models. In CI, inspect the transitive `Deps` from [`go list -json ./...`](https://pkg.go.dev/cmd/go#hdr-List_packages_or_modules) for these packages and their subpackages. Fail on any dependency on `go.laravel.com`, its subpackages or this application's `models` tree, including indirect imports through a helper.

Pass Go contexts through network and database calls. Use [Laravel database transactions](https://laravel.com/go/docs/database) for related writes. Keep network I/O outside transactions. Share pools across requests and keep user data, mutable buffers and cancellation state local to each operation.

## Command mapping

Run the PHP commands with `php artisan` in the reference worktree. The Go column shows the planned `./app` subcommands. The [runtime schedule](#runtime-and-package-boundaries) covers automatic runs.

| PHP command | Go replacement | Operator notes |
| --- | --- | --- |
| `spot:retrieve` | `spot:retrieve` | Keep initial scans, incremental retrieval and resumable backfill. The shared client and advisory lock replace `--driver` and `--clear-lock`. |
| `spot:enrich` | `spot:enrich` | Process pending spots and due retries. Use `--retry-failed` to revisit exhausted retries. |
| `spot:import-lists` | `spot:import-lists` | Load external poster allowlists and blocklists independently of account setup. |
| `spot:precache` | `spot:precache` | Warm the shared image and compressed NZB cache. A dedicated advisory lock prevents duplicate runs while retrieval and enrichment continue. |
| `spot:prune-cache` | `spot:prune-cache` | Remove expired, damaged and orphaned files. Download and run history have separate retention schedules. |
| `spot:admin:create` | `spot:admin:create` | Create the first administrator on an installation without imported users. |
| `spot:categories:update` | `go generate` during development | Regenerate and commit the [compiled category definitions](#compiled-categories) before building the binary. |
| `spot:identifiers-backfill` | Retired | The fresh scan normalizes external identifiers on every write. |
| `spot:search-sync`, `spot:search-rebuild` | Retired | PostgreSQL queries the catalog directly. There is no separate index service to synchronize. |
| New | `spotweb:import-users` | Run `--dry-run` first, resolve conflicts and then [copy accounts and keys once](#existing-users). |
| New | `spot:admin:promote <username>` | After first password setup, confirm and promote the operator's imported account without changing its key. |
| New | `spot:user:reset-2fa` | Use the [audited recovery procedure](#lost-authenticators-and-recovery-codes) for a locked-out administrator. |

## Accounts and access

### Browser sessions

Use [Laravel Go authentication](https://laravel.com/go/docs/authentication) with the session guard, CSRF protection, password hashing, remember-me cookies and logout. Customize the user provider for case-insensitive username or email login. Normalize both fields before uniqueness checks. Limit login attempts by normalized identity and IP.

Keep registration closed by default on both GET and POST. On a fresh installation without Spotweb users, create the first administrator with `spot:admin:create`. For an existing installation, [import first and promote the operator's account](#existing-users). Use [policies](https://laravel.com/go/docs/authorization) for the dashboard, user search, user creation and deletion, spot cleanup and account changes. Search accounts by username or email only. Administrators cannot delete themselves. Deleting another administrator requires a password confirmed within the last 15 minutes and leaves an audit record. React receives only the abilities it needs to render controls.

Require [recent password confirmation](https://laravel.com/go/docs/authentication) through `auth.RequirePassword` before changing an email address or password, revealing or rotating an API key, or managing 2FA. Enforce it on the server for the action itself. First password setup and forgotten-password resets use the separate email flow.

### Passwords and email resets

**Use Laravel Go's Argon2id driver from the first build.** If the latest tag lacks [Argon2id support](https://github.com/laravel/go-framework/commit/24306ce4286d544ad03540b105e996b7ca97bb7d), pin a tested development commit containing it. For example, `go get go.laravel.com@24306ce4286d544ad03540b105e996b7ca97bb7d` resolves to a [Go module version](https://go.dev/doc/modules/managing-dependencies). Commit `go.mod` and `go.sum`. Move to a tagged release after the same checks pass.

Set `HASH_DRIVER=argon2id` in every environment. Fail startup if the effective driver differs. Verify administrator creation, registration, first password setup, changes and resets all produce `$argon2id$` hashes that Laravel can verify. Start with the framework cost defaults and measure memory and latency under concurrent logins before tuning.

Use the [Laravel Go password reset flow](https://laravel.com/go/docs/passwords) both for forgotten passwords and for setting an imported account's first password.

1. Provide guest GET and POST routes for requesting a link and choosing a new password. The Inertia forgot-password form accepts an email address. Call `auth.SendResetLink` and return the same message for known and unknown addresses. Retain the framework's resend throttle.
2. Configure the user's mail address, sender, mail transport and trusted public HTTPS host. The worker sends a link to the named `password.reset` route with a `{token}` parameter. Use the shared database cache for reset tokens. Redact reset URLs from logs.
3. Collect the new password and confirmation on the reset page. Call `auth.ResetPassword` to validate the single-use token, store the new hash and end existing browser sessions. Retain the framework's expiry. Return to login so enrolled users still complete 2FA. Never rotate the Newznab key during a reset.

### Mailtrap delivery

Use the [Mailtrap Email API](https://docs.mailtrap.io/getting-started) for transactional mail. Register `mails/mailtrap.go` as a [Laravel Go mail transport](https://laravel.com/go/docs/mail#writing-a-transport) in `bootstrap/app.go`. Laravel generates the reset link, renders the message and queues delivery. The transport sends the finished email and returns delivery errors to the worker.

- **Production.** Set `MAIL_MAILER=mailtrap`, supply `MAILTRAP_API_KEY` through deployment secrets and use a verified sending domain for `MAIL_FROM_ADDRESS`. Keep credentials and message bodies out of logs.
- **Development and staging.** Use separate credentials and require `MAILTRAP_SANDBOX_ID` for the [Mailtrap Sandbox API](https://docs.mailtrap.io/email-sandbox/setup/sandbox-api-integration). Reject incomplete sandbox configuration before sending. Never fall back to live delivery.
- **Automated tests.** Use Laravel's mail and HTTP fakes to check recipients, link generation, transport selection and error handling without contacting Mailtrap.

### Framework two-factor authentication

Offer optional authenticator-app 2FA to every account, including imported users. Use [Laravel Go's two-factor authentication](https://laravel.com/go/docs/two-factor-authentication) and the encrypted `two_factor` field on the user model. Back up the application encryption key separately from the database.

1. Require recent password confirmation to manage security settings. Show the framework QR code and manual setup key. Enable 2FA only after the user confirms a valid code.
2. Display recovery codes after confirmation. Allow explicit viewing, regeneration and disabling through the framework. Regeneration invalidates the previous codes.
3. Use `auth.Attempt` and handle `auth.ErrTwoFactorRequired` as a pending login. Render the `two-factor.challenge` page and complete it with `auth.CompleteTwoFactorChallenge`. Keep the user a guest until a valid authenticator or single-use recovery code succeeds.
4. Preserve challenge expiry, throttling and remember-me behavior. Return users to normal login after password setup or reset. Record the last login only after authentication completes.
5. Encrypt Inertia history and clear it on logout. Keep setup secrets, recovery codes and API keys out of shared props, logs and caches.

### Application key rotation

Use [Laravel Go's key rotation procedure](https://laravel.com/go/docs/encryption#rotating-your-encryption-key) for planned changes to `APP_KEY`. The Newznab API keys stay unchanged.

1. Back up the database and keep the matching keys separately in protected storage. Add the outgoing key to `APP_PREVIOUS_KEYS`, retaining any older keys still in use. Generate a new `APP_KEY` with the same cipher, deploy the same settings to HTTP, scheduler and mail processes, and restart them.
2. Verify that existing authenticators and recovery codes work. Keep each previous key configured while any stored value, outstanding cookie or issued link still needs it. Keep a protected copy for as long as any retained backup needs it.

### Lost authenticators and recovery codes

When both are lost, require an administrator to [verify the owner's identity](https://cheatsheetseries.owasp.org/cheatsheets/Multifactor_Authentication_Cheat_Sheet.html) independently. A password reset link or API key alone is insufficient. Protect the admin action with a policy and recent confirmation of the administrator's own password. Provide `spot:user:reset-2fa` to a trusted server operator for a locked-out administrator. Require an explicit target and confirmation.

Both paths use the same operation. Disable the old factor through the framework and invalidate recovery codes, browser sessions and remembered logins. Flag the account for re-enrollment. After password verification, allow only enrollment and logout until the owner confirms the new authenticator. Keep the Newznab key intact. Audit the actor or operator, target, time, reason and outcome without storing credentials or identity documents.

### Newznab keys

**Every active user can use the API and browse all categories.** A valid key grants the same Newznab access to ordinary users and administrators. Category choices are search filters. There are no per-user API flags or category permissions. Spot visibility and moderation rules still apply to everyone.

Newznab clients authenticate independently of browser sessions. Enabling 2FA, setting a password or signing out must leave existing automation working.

| Operation | Contract |
| --- | --- |
| Import | Copy Spotweb's `apikey` exactly. Treat it as opaque, case-sensitive text. Preserve 32-character keys such as those produced by PHP's `bin2hex(random_bytes(16))`. Never regenerate or transform an existing key during import. |
| Issue | Use Laravel Go's [`str.Random(40)`](https://github.com/laravel/go-framework/blob/321e1f7cf8a5d1b9132b6e14868f7bc99db1fb71/str/random.go#L16-L31) for a new account or explicit rotation. Store the 40 alphanumeric characters directly. Retry a uniqueness collision. |
| Store | Keep one plaintext key per account in a uniquely indexed text column. Exclude it from default serialization. A database export therefore contains usable credentials. Restrict access to exports and backups. |
| Authenticate | Use a [Laravel request guard](https://laravel.com/go/docs/authentication) via `auth.Via` for `?apikey=`. Reject empty or ambiguous keys. Accept both imported and new keys without a fixed-length check. Require an active account. Never fall back to a browser cookie or create a session. |
| Manage | Let the owner reveal or regenerate the key after password confirmation. Replace it atomically. The old key stops working immediately. |

Use HTTPS. Redact query strings containing credentials at the reverse proxy and in application logs, traces and error reports. Generate credential-bearing RSS links per request using the configured public URL. Set private responses to `no-store`. Keep shared search results free of user credentials. See [OWASP logging guidance](https://cheatsheetseries.owasp.org/cheatsheets/Logging_Cheat_Sheet.html).

### Existing users

Run `spotweb:import-users` before creating any local account that would share an imported username or email. Fresh installations without existing users skip it. Connect to the deployed Spotweb database read-only for the duration of the command. Confirm its [account fields](https://github.com/spotweb/spotweb/blob/5ce065005e9e46b7bd87a5226eb240be8679a02c/lib/dao/Base/Dao_Base_User.php#L331) and [reserved accounts](https://github.com/spotweb/spotweb/blob/5ce065005e9e46b7bd87a5226eb240be8679a02c/lib/services/User/Services_User_Authentication.php#L233) against the installed version.

1. Copy the username, display name, email and exact API key of every active human account, including human administrators. Skip deleted and built-in accounts. Ignore Spotweb groups and permissions. Grant administrator rights separately in SpotEngine.
2. Let PostgreSQL assign new IDs. Keep no legacy IDs, mapping tables or synchronization process. Start everyone with empty history and an unset read watermark.
3. Use `--dry-run` to check normalized names, email addresses and duplicate or missing keys. Report counts and conflicts without printing secrets. Apply once in a transaction to the fresh installation. Abort on unresolved conflicts or existing user collisions. Never overwrite local accounts or rotated keys.
4. Every imported user can use their key immediately. Leave passwords, hashes and salts behind. Keep browser login unavailable until the owner completes [email password setup](#passwords-and-email-resets), even with registration closed. Require administrator-assisted ownership verification for unusable addresses. An API key alone cannot claim a browser account.

After import, the operator completes email password setup and verifies the intended account. From a trusted server shell, run `spot:admin:promote <username>`. Resolve exactly one active local account with a password, display its username and email for confirmation and audit the promotion. Change only the admin flag. Preserve the account, its API key and its 2FA settings. Repeating the command for an administrator is a no-op. Never merge accounts or infer privileges from an ID or a Spotweb group.

## PostgreSQL and search

Use [PostgreSQL 19](https://www.postgresql.org/support/versioning/) in development, CI and production. Start with a clean migration set. Use framework tables for sessions, shared cache (including reset tokens), ordinary application locks and queued jobs. [Retrieval uses a session-level advisory lock](#retrieval-lock-and-retries). Store timestamps as `timestamptz`.

| Data | Main constraints and indexes |
| --- | --- |
| `users` | Fresh primary key, unique normalized username and email, unique plaintext API key, nullable password until first setup, admin flag, encrypted 2FA data, 2FA re-enrollment flag and nullable read watermark. |
| `account_security_events` | Record assisted 2FA resets, including operator actions from the CLI. Keep audit history independent of active sessions. |
| `retrieval_runs` | Record command, provider, newsgroup, start and finish times, outcome, lag and committed counts of added, enriched, rejected and deleted spots. Break down rejections and deletions by reason. |
| `spot_bans` | Distinguish list kind and match type. Preserve the poster-key allowlist override. |
| `spots` | Internal `bigint` primary key, unique `public_id` and unique NNTP `message_id`, posting time, metadata, subcategories, external identifiers, segment references and verification result. Index `(spot_posted_at, id)`, JSONB facets and identifiers, plus a full-text expression for titles. |
| Enrichment state on `spots` | Track `pending`, `enriched`, `retryable` and `failed` separately from signature verification. Store `enrichment_version`, attempt count, `enrich_after` and completion time. Index pending rows by `(spot_posted_at, id)` and retryable rows by `(enrich_after, id)` using partial indexes. |
| `spot_moderations` | Deduplicate verified commands by command message ID. Index the target NNTP message ID independently of the spot row. Retain signer identity, command time, backfill status and disposition for authorization, audit and replay protection. |
| `usenet_states` | Independent forward and backfill progress per source and newsgroup. Advance only through contiguous committed work. |
| `user_downloads` | User, spot and download time. Deleting a spot removes its download rows via `ON DELETE CASCADE`. Index for history and retention cleanup. |

### Public spot IDs

Use **UUIDv7** for `spots.public_id`. Define it as `uuid NOT NULL UNIQUE DEFAULT uuidv7()`. PostgreSQL 19 [generates UUIDv7](https://www.postgresql.org/docs/19/functions-uuid.html) and stores it in the native [16-byte `uuid` type](https://www.postgresql.org/docs/19/datatype-uuid.html). A [ULID](https://github.com/ulid/spec) shortens the URL representation from 36 to 26 characters, but offers no binary size advantage. UUIDv7 needs no custom encoding or database extension.

- Let PostgreSQL assign the UUID on insert. Check for [applied moderation commands](#permanent-moderation) before inserting. Upsert by `message_id` and preserve `public_id` through replay, enrichment and provider changes. Use `id` for foreign keys and joins.
- Use the lowercase, hyphenated UUID in Inertia props, spot detail, image and download URLs, Newznab `id` and RSS `guid`. Mark a bare UUID with `isPermaLink="false"`. Apply authorization and visibility checks on every lookup.
- UUIDv7 embeds the insertion time. Backfill can insert old posts today, so always order the catalog by `(spot_posted_at, id)`.

### Compiled categories

Generate versioned Go data from reviewed category definitions with `go generate`. Commit the output. Compile the hierarchy, stable codes, facets, labels and Newznab mappings into the binary. Test the generator against known inputs. Startup and ordinary builds require neither a category table nor an upstream fetch.

### Query and consistency rules

- Use one `search.Criteria` type and PostgreSQL queries for cursor listings, offset searches and counts. Keep reads consistent through a shared visibility predicate. There is no external index, sync table or reconciliation command.
- Search titles only, as Spotweb does, using the `simple` full-text configuration. Trailing `*` and `%` both request a prefix match. Quotes request a phrase, a leading minus excludes a word and `or` separates alternatives.
- Treat `.`, `-`, `+`, `/`, `~` and `<` as spaces in both the index and the query. PostgreSQL otherwise reads `The.Daily.Show.2026.12.27` as one host name. Words joined this way in a query match in any order, because checking the order of a common phrase reads every matching title.
- Normalize exact `provider:value` identifiers from indexed metadata on every write. Retain localized season and episode matching.
- Group subcategories by root and letter. Match any selection within a group and every selected group. For flat arrays of subcategory codes, combine singleton groups in a single JSONB containment test and use the any-key operator for each multi-choice group. Verify [GIN index usage](https://www.postgresql.org/docs/19/datatype-json.html#JSON-INDEXING) on a full catalog.
- Read listings and unread counts directly from PostgreSQL. Introduce caching only if measurements justify it. Any future unread cache must isolate users and watermarks and invalidate after committed ingestion, moderation and cleanup.

## Browsing and Newznab

### Inertia and React

Use the [Laravel Go Inertia adapter](https://laravel.com/go/docs/inertia), TypeScript and Tailwind. Render typed page props directly from handlers. Keep the URL authoritative for applied filters. React owns temporary selections, menus, theme and preview state.

| Pages | Responsibilities |
| --- | --- |
| Auth and security | Login, registration, forgot-password and reset forms, password confirmation, 2FA enrollment, challenge and recovery codes. |
| Spot browser | Responsive table, category sidebar, grouped checkboxes, removable filter chips, title search, unread toggle, mark-all-read action, lazy image previews and light, dark or system theme. |
| Spot detail | On-demand enrichment, category and genre labels, typed BBCode rendering, image fallback, website and NZB download. |
| Profile | Edit display name, email and password. Manage 2FA and Newznab credentials. |
| Administration | Operations dashboard, user search and management, verified 2FA recovery, read-only moderation log and retention cleanup. |

The admin dashboard shows retrieval lag and last successful run per provider and group, the number of spots in each enrichment state, rejections and deletions by reason, failed mail jobs and download errors. Keep per-run summaries so operators can compare a spike in XML rejections with the previous run. Omit mail bodies, reset links and keys.

Parse BBCode into a typed tree on the server. Render known nodes as React components and unknown content as text. Allow only HTTP and HTTPS links, represent external images as links and keep untrusted HTML out of the page.

Use [cursor pagination](https://laravel.com/go/docs/pagination) ordered by posting time and ID descending. Load only listing fields, including whether an NZB is available. Use Inertia infinite scroll with a manual fallback. Reset the cursor and accumulated rows on filter changes. Restore scroll and filters when returning from a detail page.

Opening a spot marks it read for that user. Spots aged 30 days or more are always read. Prune individual read records daily by posting time. Marking all read advances it to the latest posting time that has passed. Spots dated in the future become unread once their time arrives. Stop counting unread spots at 10,000. Keep unread counts and styling consistent when spots arrive or are removed.

### Newznab client contract

Keep the conventional `GET /api` entry point and `apikey` query parameter. Accept only the seven `t` values below. Use `auth.Via(...).Optional()` on this shared endpoint so `caps` can be public. Reject unauthenticated requests before dispatching any protected operation. Return a Newznab XML error for unsupported actions.

| Action | Behavior |
| --- | --- |
| `caps` | Public XML capabilities and supported category mappings. |
| `search` | Title and category search. |
| `tvsearch` | Season and episode variants plus TVDB, TVmaze and TMDB IDs. Sonarr requests daily shows as `season=2026&ep=12/27`, which matches the air date in titles. |
| `movie` | Movie search with IMDb and TMDB IDs. |
| `music` | Search audio titles by artist, album and text. Advertise only supported parameters. |
| `details` | Single-item RSS response. |
| `get` | Download the NZB and record it against the authenticated user. |

Preserve XML error codes, RSS enclosures, arbitrary offsets and limits up to 100. Rate-limit by authenticated user or guest IP, initially 60 requests per minute. Test missing and invalid credentials, unknown actions, unsupported API registration and throttling separately.

Use the same mapping for capabilities, filters and results. Match any requested Newznab category in a comma-separated list such as `cat=5030,5040`. Honor subcategories such as Movies/HD (`2040`). Classify TV in the 5000 range and movies in the 2000 range using the spot's subtype. Test both against the same top-level Spotnet category.

**Keep the keys and generate fresh links.** Use the same [public UUIDv7](#public-spot-ids) for `details`, `get` and the enclosure URL in each result. The client follows that URL. No legacy routes, saved URL redirects or dual ID lookup are required.

Newznab search results still use RSS/XML. Standalone Spotweb feeds (`/rss`, `?page=rss`) and PHP entry points such as `?page=getnzb` and `index.php?page=newznabapi` are out of scope. The observed Radarr download followed a generated link. The Mylar request for `/rss` already returned 404.

Use the same search and download operations as the browser. Serve XML, images and NZB bytes directly, outside Inertia. Check the complete search-to-download flow with Sonarr and Radarr using both imported and newly generated keys.

## NNTP, retrieval and files

Use one NNTP client and a bounded pool. Each worker owns a connection, its buffers and deadlines. Support a pool of one, parallel fetches and opt-in pipelining. Keep a single ordered writer. Use Go cancellation and bounded channels so slow database writes limit fetching and memory. Avoid one queued job or goroutine per article.

```text
XOVER ranges → overview parsing → optional HEAD workers → parse and verify → batch writer
```

| Operation | Behavior |
| --- | --- |
| Initial scan | Fetch XOVER batches and insert overview data without overwriting enriched rows. Make recent results browsable early by starting with a bounded recent range, then backfill older articles. |
| Incremental retrieval | Discover new articles, fetch matching HEAD data, parse and verify, then commit batches in forward order. |
| Backfill | Walk older ranges toward the provider's low-water mark with a separate checkpoint. Support limits, resume and explicit progress reset. |
| Enrichment | Process pending spots and due retries in bounded batches. Prioritize recent posts while reserving capacity for retries. Share the operation with detail and download requests and coalesce concurrent requests for the same spot. |
| Media | Fetch ordered segments, retry the alternate provider where applicable, decode and validate content, then publish cache entries atomically. Record successful NZB downloads for both interfaces. |

### Provider connections and scan boundaries

Use `NNTP_CONNECTIONS` as the steady-state target per provider across all processes. Count idle pooled sockets too. Reserve `NNTP_WEB_CONNECTIONS` for HTTP detail, image and download requests, including Newznab. Default to four reserved slots, capped at half the target rounded down.

Divide the remainder as evenly as possible among active `spot:retrieve`, `spot:enrich` and `spot:precache` commands using that provider. Recalculate on startup and between batches. Rotate spare slots among waiting commands. With 20 total connections and four reserved for HTTP, one command gets 16, two get eight each, and three split 16 into six, five and five.

**Allow temporary oversubscription during handoff.** A joining command can start opening its share while existing workers finish their current batches. Close surplus idle sockets immediately and retire surplus busy sockets as their replies complete. Stop assigning new work to those sockets. Once all commands have rebalanced, their combined pools must fit the target again.

If a provider refuses a connection because its quota is full, wait with bounded backoff and recalculate before retrying. Defer work if capacity stays unavailable. Capacity waits and refusals never count as spot failures or advance a checkpoint past unfinished work. With a single connection, serialize all requests without overlap and prioritize waiting HTTP requests at the next handoff.

For each provider and newsgroup, compare the last article numbers returned by `GROUP` across connections. Drop any connection more than 100 articles behind the freshest one. Use the lowest last article number among the remaining connections as the safe upper bound for that pass. Recheck replacements before assigning work. Never advance past a range a worker could not cover.

Capture the initial safe upper bound once as the boundary between forward retrieval and backfill. Scan recent articles first, then move backward through older ranges. Forward retrieval handles articles above the initial boundary in ascending order as the provider advances. Backfill handles the boundary itself and older articles in descending batches. Store both cursors separately. A restart must resume both directions without leaving a gap.

### Retrieval lock and retries

Give `spot:retrieve`, `spot:enrich` and `spot:precache` distinct [PostgreSQL session advisory locks](https://www.postgresql.org/docs/19/explicit-locking.html#ADVISORY-LOCKS). Manual and scheduled invocations of each command use the same lock key. Acquire it with [`pg_try_advisory_lock`](https://www.postgresql.org/docs/19/functions-admin.html#FUNCTIONS-ADVISORY-LOCKS) before opening NNTP connections. If busy, report the skipped run and exit. Different commands can run concurrently.

Reserve a dedicated database session for each command's lock. Use that session for the writer's batch transactions so losing it stops checkpoint writes. Cancel the run and close its NNTP sockets on session loss. Explicitly unlock before returning a connection to the pool. Discard the connection if unlock fails. PostgreSQL releases the lock when the session ends, even after a crash.

Abandon failed NNTP streams and propagate the failure to the coordinator. Replay unresolved pipelined requests on fresh connections before advancing the checkpoint. Only classify a timeout as isolated when the article is identifiable and the provider is otherwise responding.

- **Interrupted XOVER.** Discard the partial response and retry the same range up to twice on fresh connections. If all three requests fail, stop the batch and leave its checkpoint unchanged.
- **Isolated HEAD timeout.** Retry once immediately on a fresh connection. If both requests time out, count the pair as one failed enrichment attempt. A successful immediate retry needs no delayed work.
- **Delayed enrichment.** Persist the overview, `retryable` state, attempt count and next retry time with the batch checkpoint. Apply capped exponential backoff. After five failed enrichment attempts set `failed` and stop automatic retries. Keep the spot visible. Allow a new attempt on demand or through `spot:enrich --retry-failed`. Successful enrichment clears retry metadata.
- **Provider outage or uncertain response.** Abort the affected batch, leave its checkpoint unchanged and resume from committed progress once the provider recovers. Outages and shutdown cancellations consume no per-spot attempts.

### Enrichment order and concurrency

`spot:enrich` owns scheduled retries. `spot:retrieve` handles new articles and records any work that needs a later attempt. Every five minutes, select recent pending posts newest first and reserve part of the batch for `retryable` rows where `enrich_after` is due. Order retries by `enrich_after ASC, id ASC`. Set `ENRICH_RETRY_LIMIT` to 1,000 by default as a configurable maximum per run. Keep both queues making progress under sustained load.

Use optimistic concurrency for every enrichment transition across retrieval, manual and scheduled enrichment, and HTTP. For an existing spot, read its ID and `enrichment_version` before NNTP work. Apply the result only if both still match, then increment the version in the same write. Also advance it when an update changes the source metadata used for enrichment. For a new article, check moderation under the message ID lock and insert only if absent. On a conflict, reload the existing row before applying any result.

If the write affects no rows, reload the current state. Discard stale failures without changing retry counts, deadlines or run statistics. Keep a completed result and never recreate a deleted spot. If a timeout won the race, revalidate a successful response against the current source metadata before attempting a new conditional write. Apply the same version check to any deletion triggered by enrichment.

### Retrieval and enrichment history

Record each manual or scheduled `spot:retrieve` and `spot:enrich` run in `retrieval_runs`. After acquiring the command's advisory lock, mark any unfinished predecessor for that command alone as `interrupted` and record when the interruption was detected. Then start the new record. Restarting retrieval leaves an active enrichment row untouched and vice versa. A skipped invocation changes no run history.

Update counters in the transaction that writes each batch and its checkpoint, where applicable. Count only actual changes and committed rejections. A rollback leaves the totals unchanged. On normal exit, record the finish time, final lag and outcome. Keep interrupted runs distinct from successful runs when reporting the last success.

Prune finished records daily using a 90-day cutoff on the finish time. Leave active records, retrieval checkpoints and per-spot retry state intact.

### Invalid spots

**Discard invalid spots before insertion and permanently delete any invalid spot already in the catalog.** Apply one rule in scans, batch enrichment and on-demand requests. Never keep a placeholder for an invalid spot.

| Result | Action |
| --- | --- |
| Overview only | Keep the spot pending until HEAD supplies the full metadata. |
| Complete HEAD with missing or malformed required XML, or no usable NZB segment references | Reject the spot. A missing optional image alone is harmless. |
| Missing HEAD | Only NNTP 430 for a message ID or 423 for an article number establishes absence on that provider. Check the message ID on any configured fallback before rejecting a pending spot. When articles are missing, also request the 10 newest enriched spots. Unless more than half of them are present, treat the replies as an outage and keep the pending spots. |
| Timeout, disconnect, truncated reply or provider error | Follow the [retry rules](#retrieval-lock-and-retries). Exhausted retries never establish invalidity. |

Coordinate writes by message ID. Before deleting, lock and recheck the row so a stale failure cannot erase a newer successful enrichment. Commit the deletion with any batch checkpoint, then evict the spot's cached files by public ID. Recheck visibility before serving files and sweep orphaned files during pruning. Deleted spots disappear from listings and counts, and old links return the appropriate web or Newznab missing-item response.

Report rejected inserts and committed deletions separately for every run. Group counts by confirmed missing article, missing or malformed XML, unusable NZB references, banned poster and authorized moderation. Include on-demand deletions in the dashboard totals. Count only committed outcomes, so a replay or rollback cannot inflate deletion counts. Investigate sudden increases against the parser fixtures.

### Permanent moderation

**Permanently delete a spot once a verified moderation command is authorized.** Require a trusted global moderator or a verified matching owner. Global commands have no time limit. For personal removals, compare the signed command time with the original posting time and allow up to 120 hours. Waive that limit for commands received during backfill, including the initial backward scan. Preserve the exemption through enrichment and replay. Use [the offline recheck](DOCUMENTATION.md#recheck-late-global-commands) for global commands previously marked late.

1. If a verified command arrives before its target, save it in `spot_moderations`. Evaluate it when the target arrives or enrichment establishes ownership. A pending command alone cannot trigger deletion.
2. Serialize moderation and catalog writes by target message ID, including when the row is absent. In one transaction mark the decision applied, delete the spot and its dependent download rows or reject the incoming insert, update counters and advance any batch checkpoint.
3. After commit, evict the image and NZB files by public UUID. Check that the spot still exists before publishing or serving cached media. Old links must return the appropriate missing-item response even if cleanup failed.
4. Retain the applied command independently of the deleted spot and run history. Check it on every scan, backfill, provider change and replay. Skip the message ID permanently. Duplicate commands cannot count a second deletion. The admin log retains only command metadata and the outcome. There is no restore action.

### Failure handling

- Verify TLS by default. Enforce maximum line length, line count and cumulative byte limits **before buffering** each chunk, including parallel and compressed responses. Bound outstanding HEAD requests by both count and queued bytes. Limit segment counts and decoded image dimensions.
- Bound compressed input and expanded output separately. Decode one frame at a time and preserve bytes belonging to later replies. Enforce the output limit during streaming for every codec, including bzip2. Never fall back to unbounded decompression. Discard the affected connection on a limit violation and leave unfinished work uncommitted.
- Match out-of-order replies to the correct article. Discard connections with uncertain reply alignment. Keep callback processing time separate from network deadlines.
- Apply allowlists and bans during retrieval and enrichment. Skip banned spots and remove existing matches after checking the poster-key allowlist override.
- Commit batch writes, moderation and the corresponding checkpoint together. On cancellation stop scheduling work, wait for in-flight writes and propagate failures. Test restart at each boundary.
- Cache validated NZBs and images on persistent storage. Support precaching, invalid-cache recovery, placeholders and independent retention settings for files and download history.

**Legacy signatures.** Use Go's standard RSA verifier for keys of at least 1,024 bits. Use OpenSSL for Spotweb's legacy header keys 3 and 4, Team ONG moderation (key 2, `SPOTNET_MODERATOR_KEYS=team-ong`) and 384-bit or 512-bit poster signatures (`SPOTNET_VERIFY_LEGACY_POSTER_SIGNATURES=true`). These defaults carry a risk of forgery. Use `none` for moderator keys or `false` for legacy poster signatures to opt out independently. Refuse to start when OpenSSL is unavailable and either setting still needs it. Keep unsupported and failed signatures untrusted. Prioritize eligible pending moderation targets within each enrichment queue. Replay historical commands with `spot:retrieve --replay-moderation` without moving either checkpoint and resolve outstanding targets with `spot:enrich --moderation-only`.

### File cache layout

Store one file per spot and media type under `storage/app/cache` on a persistent volume shared by HTTP, precaching and pruning. Use the lowercase public UUID as the filename. Split its last two characters into directories because UUIDv7 begins with a timestamp. A UUID ending in `ab` uses `nzb/a/b/<uuid>.nzb.gz` and `images/a/b/<uuid>.jpg` for a JPEG. Preserve the native image format and use `.jpg`, `.png`, `.gif`, `.webp` or `.avif`. Use the same path builder for reads, writes, eviction and pruning. Coordinate cache writes and removal with a temporary `.locks/<uuid>.lock` shared by both media types. Remove the file while holding the lock. Pruning clears abandoned UUID locks.

### Compressed NZB cache

Store one **gzip-compressed** copy of each NZB as `.nzb.gz` on the persistent volume shared by the web and precache processes. Start with Go's [`gzip.DefaultCompression`](https://pkg.go.dev/compress/gzip). Compress once on a cache miss. The common download path can send those exact bytes without running a codec.

[Sonarr fetches and validates the NZB](https://github.com/Sonarr/Sonarr/blob/f8e9c8e6c363f4d8a225332f772afcff858f1109/src/NzbDrone.Core/Download/UsenetClientBase.cs#L40-L90) before handing the file to the downloader. Its [HTTP client supports gzip and Brotli](https://github.com/Sonarr/Sonarr/blob/f8e9c8e6c363f4d8a225332f772afcff858f1109/src/NzbDrone.Common/Http/Dispatchers/ManagedHttpDispatcher.cs#L152). When fetching a URL directly, [NZBGet with gzip enabled](https://github.com/nzbgetcom/nzbget/blob/742fa25f479dfc1f22e5c130194415a77670b756/daemon/connect/WebDownloader.cpp#L259-L262) and [SABnzbd](https://github.com/sabnzbd/sabnzbd/blob/0f2600faca8afa9db59a6f4ed5960d90580fcb74/sabnzbd/urlgrabber.py#L369) both advertise gzip. Negotiate with the client making the HTTP request.

- **Write once.** Use the same writer for precaching and downloads. Validate the assembled XML, enforce compressed and expanded byte limits, finish the gzip writer and close the temporary file before atomically renaming it. Coalesce concurrent misses. Never persist an uncompressed NZB. Keep images in their native format.
- **Serve a normal NZB.** Keep the attachment name ending in `.nzb` and the media type `application/x-nzb`. Set `Vary: Accept-Encoding` and honor [encoding preferences](https://www.rfc-editor.org/rfc/rfc9110.html#section-12.5.3). When gzip is selected, stream the file with `Content-Encoding: gzip` and the compressed length. Prevent proxy recompression.
- **Support plain XML.** For absent or empty encoding headers, or `gzip;q=0`, stream bounded decompression if identity is allowed. Omit the encoding and compressed length. Return 406 if neither representation is acceptable.
- **Handle damage.** Validate writes and check stored length on access. Check gzip integrity during maintenance and when decoding to EOF. Evict bad entries. Retry retrieval once if no response bytes have been sent. Abort an already-started response on decoding failure. Never inflate every gzip hit solely to validate it.

#### Local compression comparison

| Codec | Disk size for seven NZBs | Median time to decode all seven |
| --- | ---: | ---: |
| Existing gzip files | 3.88 MiB | 33.6 ms |
| Go gzip, default level | 3.99 MiB | 34.6 ms |
| Zstandard level 3 | 3.42 MiB | 6.7 ms |
| Zstandard level 6 | 3.30 MiB | 6.4 ms |
| LZ4 default, raw blocks | 5.89 MiB | 1.5 ms |

This sample contained 30.69 MiB of XML. Decode timings are medians of 11 in-memory passes on an Apple M5 Max, using Go 1.27.5 gzip, native libzstd 1.6.0 and liblz4 1.11.1. All decoded bytes matched.

Zstandard level 3 saved 0.57 MiB versus Go's default gzip. Converting all seven files from Zstandard to gzip took 42.8 ms (median of five runs, including decoding and fast gzip encoding). A direct gzip hit skips both steps. Measure hit rates and CPU under real requests before revisiting the format.

## nginx configuration

Use one private upstream at `127.0.0.1:8000`. For a container, publish the port on host loopback only. Terminate TLS in the existing nginx site, reject unknown hosts and generate absolute links using the configured public HTTPS URL. In Laravel, [trust only the proxy](https://laravel.com/go/docs/middleware#trusting-proxies) for client IP and scheme.

Define the [access log format](https://nginx.org/en/docs/http/ngx_http_log_module.html#log_format) in the nginx `http` block. Omitting the entire URL and referrer protects both `?apikey=` and reset tokens embedded in paths.

```nginx
log_format spotengine '$remote_addr [$time_local] $request_method $status $body_bytes_sent $request_time';
```

Inside the site's HTTPS `server` block, use these [proxy settings](https://nginx.org/en/docs/http/ngx_http_proxy_module.html) when nginx is the public entry point.

```nginx
access_log /var/log/nginx/spotengine.access.log spotengine;

gzip on;
gzip_vary on;
gzip_types text/css application/javascript application/json
           application/xml application/rss+xml image/svg+xml;

location / {
    proxy_pass http://127.0.0.1:8000;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $remote_addr;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Forwarded-Host "";
    proxy_set_header Forwarded "";
    proxy_set_header Accept-Encoding $http_accept_encoding;
    proxy_cache off;
    proxy_read_timeout 60s;
}
```

Use [nginx gzip](https://nginx.org/en/docs/http/ngx_http_gzip_module.html#gzip_types) for HTML and the listed web response types. Keep `application/x-nzb` out of `gzip_types` so the application controls [NZB encoding](#compressed-nzb-cache) and cached gzip bytes pass through unchanged.

Keep the [read timeout](https://nginx.org/en/docs/http/ngx_http_proxy_module.html#proxy_read_timeout) longer than the longest expected pause between upstream reads, including assembly of an uncached NZB. nginx error logs can include full request lines even with a custom access log. Restrict access and redact request URLs before storing or forwarding errors. Test both log paths with synthetic credentials, including an upstream failure during restart.

## Graceful binary updates

Use one supervised HTTP process on the same port for every release. Brief connection failures and interrupted downloads are acceptable during a restart. nginx stays running with its existing configuration.

In [Docker Compose](https://docs.docker.com/reference/compose-file/container-spec/#stop_grace_period), set `stop_grace_period: 20s` for HTTP and start with `stop_grace_period: 30s` for scheduler and mail containers. Allow enough time for a batch to commit or roll back and for an active mail job to finish. Run the binary directly. When a scheduler container launches child commands, use `init: true` with [Tini process-group forwarding](https://github.com/krallin/tini#process-group-killing) via `TINI_KILL_PROCESS_GROUP=1`. Verify the deployed init actually forwards `SIGTERM` to both retrieval and enrichment.

1. **Prepare the release.** Stage the binary and matching frontend assets together. Run migrations compatible with both releases. Keep the previous release for rollback and preserve the application key, PostgreSQL state and media volume. If preparation fails, leave the current release running.
2. **Restart HTTP.** Atomically switch the current release pointer or select the new container image. Have the supervisor send `SIGTERM`, wait for exit and start the replacement on the same port. Use [Laravel Go's graceful shutdown](https://laravel.com/go/docs/deployment#stopping-gracefully) with `SERVER_SHUTDOWN_TIMEOUT=10` and a 20-second HTTP process stop deadline. As with [Go's `http.Server.Shutdown`](https://pkg.go.dev/net/http#Server.Shutdown), the listener closes first. Active requests get up to ten seconds to finish.
3. **Refresh background work.** Point the single cron entry at the current release. Run [`./app queue:restart`](https://laravel.com/go/docs/deployment) so queue workers finish their jobs and exit. Have the supervisor start the new binary even after a clean exit, or replace drained containers with the new image. Keep queued payloads compatible across versions.
4. **Protect retrieval progress.** Let retrieval, enrichment and precaching finish or signal them directly. On `SIGTERM` or `SIGINT` stop taking new batches, finish or roll back the current transaction, close NNTP connections and release the advisory locks. Resume from committed checkpoints and persisted enrichment state. Publish only complete cache files.
5. **Verify or roll back.** Check the release ID, database readiness, login page, assets, worker and next scheduled run. On failure, restore the previous release and repeat the restart for all affected roles. Preserve committed data and queued jobs.

## Risks

| What could go wrong | How to detect or limit the impact | When to verify |
| --- | --- | --- |
| A framework upgrade changes authentication, XML errors or query behavior. | Pin the revision and rerun the Argon2id, reset, Newznab, JSONB and Inertia checks before upgrading. | Phase 1 and every upgrade |
| A legacy signature cannot be verified. | Test representative signed articles early. Keep unsupported signatures unverified, block automatic moderation for them and document any remaining compatibility gap before release. | Phases 0 and 3 |
| A parser change deletes valid spots. | Compare the same articles with PHP before enabling deletion. Track rejections by reason and investigate spikes against saved fixtures. | Phases 3, 4 and 7 |
| A slow backend or interrupted batch leaves gaps in the catalog. | Check the common article range across connections. Interrupt forward and backfill writes, then confirm each resumes at the committed checkpoint without gaps or duplicates. | Phase 4 |
| A provider refuses connections during [pool rebalancing](#provider-connections-and-scan-boundaries). | Measure peak overlap, time to return to the target and HTTP wait time. Back off on quota refusals and verify no spot consumes a retry. | Phase 4 |
| PostgreSQL search slows down during retrieval. | Measure searches and counts on a full catalog during ingestion. Compare timings with the phase 0 baseline and inspect query plans for slow filters. | Phases 0 and 5 |
| A moderated spot reappears during backfill or a stale write. | Check retained decisions by message ID inside the write transaction. Test command replay, provider changes and a concurrent enrichment completing after deletion. | Phase 4 |
| A download is damaged or served after a spot is deleted. | Publish validated files atomically and check that the spot exists on every request. Test corrupt files and interrupted writes. Verify both HTTP encodings through nginx. | Phases 5 to 7 |
| A plaintext API key or password reset link leaks. | Restrict exports and backups. Test application and proxy logs with synthetic secrets, including error paths. Verify that two users receive only their own download links. | Phases 2, 6 and 7 |
| A mail failure or lost encryption key blocks account access. | Monitor failed jobs, test delivery in Mailtrap Sandbox and rehearse [key rotation](#application-key-rotation), 2FA recovery and restoration from a matching backup. | Phases 2 and 7 |
| A binary update interrupts work or the replacement fails to start. | Rehearse a restart under load. Retry interrupted downloads, verify committed work and roll back to the previous compatible binary if readiness fails. | Phase 7 |
| The installed Spotweb schema, conflicting accounts or obsolete email addresses prevent the switch. | Check the deployed schema and resolve conflicts reported by `--dry-run`. Verify operator access and existing client keys before reopening account changes. Keep Spotweb intact for rollback. | Phases 0, 2 and 8 |

## Phased implementation

Each phase ends with a working demonstration and automated checks. Use synthetic account data in tests. No phase needs a copy of the old catalog.

### Phase 0. Establish a baseline

- [ ] Map the PHP feature tests to behaviors. Capture representative Spotnet payloads, expected parsing results and NNTP transcripts without credentials or personal data.
- [ ] Verify signature compatibility and interrupted retrieval. Record which legacy signatures can be verified safely.
- [ ] Confirm the running Spotweb version's account fields and reserved accounts. Prepare synthetic cases for ordinary users, human administrators, built-in accounts and deleted users.
- [ ] Measure the PHP reference against a fixed article range and query set. Record articles and writes per second, peak memory, search latency during ingestion and NZB cache-hit latency.

**Exit** The protocol cases and performance baseline are reproducible. Unsupported signatures remain untrusted. Document any lost functionality for resolution before release.

### Phase 1. Bootstrap Laravel Go

- [ ] Create a `laravel-go` worktree. Generate the Go skeleton at its root, pin dependencies and retain the license and this plan.
- [ ] On the Go branch only, update `AGENTS.md`, `CLAUDE.md` and `.ai/rules` for the Go toolchain and package paths. Replace PHP-specific instructions and preserve the NNTP safety, parsing, search, moderation and checkpoint rules. Keep the PHP worktree unchanged.
- [ ] Pin a framework revision with [Argon2id](#passwords-and-email-resets). Test a hash round trip and startup rejection of a misconfigured driver.
- [ ] Wire PostgreSQL 19, migrations, an Inertia React page, release-aware readiness checks and Docker Compose. Include the queue worker, shared cache and isolated test databases.
- [ ] Prove the PostgreSQL JSONB `?|` operator works with bound values through the query builder. Use seeded spots to exercise Inertia cursor pagination across equal timestamps, including a filter change.
- [ ] Exercise the pinned framework with a sessionless Newznab route. Check that invalid keys and throttling return XML. Follow a reset link for a synthetic user with a null password and verify their API key works before and after setup.
- [ ] Run `go vet ./...`, `go test -race ./...`, the [package dependency check](#runtime-and-package-boundaries), frontend checks and a production asset build in CI.

**Exit** A clean checkout builds, migrates and serves a page without PHP. PostgreSQL 19 is the only required data service. The query builder, pagination, XML errors and first password setup work on the pinned framework.

### Phase 2. Accounts, existing users and 2FA

- [ ] Implement first-admin creation, login, registration control, profile, account policies and the stateless Newznab key guard.
- [ ] Require recent password confirmation for email and password changes, key reveal and rotation, and 2FA management. Test expired confirmation and direct requests that bypass the UI.
- [ ] Test `spot:admin:promote` after import. Cover an unknown target, incomplete setup, cancellation and repeated promotion. Verify exactly one intended account gains admin rights, no duplicate is created and its key and 2FA stay intact.
- [ ] Implement Mailtrap delivery and verify Argon2id on every password write. Follow a queued reset link in Mailtrap Sandbox. Cover unknown addresses, resend throttling, expired and reused tokens, session invalidation and 2FA on the next login.
- [ ] Test framework 2FA setup, cancellation, pending login, throttling, expired challenges, recovery-code reuse, regeneration and disabling.
- [ ] Implement [assisted 2FA recovery](#lost-authenticators-and-recovery-codes) and `spot:user:reset-2fa`. Test admin authorization, password confirmation, operator targeting, audit events, session revocation, rejection of old codes, re-enrollment and unchanged API access.
- [ ] Test the one-time user copy against a fixture database without permission tables. Check fresh IDs, empty history, unchanged keys, dry runs and rollback on a collision. Verify human administrators retain their keys without inheriting admin rights. Exercise the guard over HTTP.

**Exit** An existing user can call the API before browser activation, set a password, enable 2FA and still use the original key. A browser cookie alone cannot access protected API actions. A new or rotated key is 40 alphanumeric characters. Rotation invalidates the old key immediately.

### Phase 3. Spotnet, categories and BBCode

- [ ] Implement overview, MIME header, XML, date, spotter ID, signature and moderation parsing. Compare results with the reference fixtures.
- [ ] Compare malformed XML, non-UTF-8 encodings, broken MIME encoded words and unusual dates with the PHP fixtures. Check which inputs must remain usable and which should be rejected before enabling permanent deletion.
- [ ] Cover yEnc, base64, UUencoding and Spotnet escaping with known input and output bytes. Test valid, truncated and oversized WebP and AVIF images, dimension limits and preview fallback.
- [ ] Implement segment decoding, decompression, metadata identifier extraction and typed BBCode nodes. Fuzz parsers and decoders with malformed and oversized inputs.
- [ ] Generate category data and test category codes, labels, facets and Newznab mappings. Verify a clean build offline using the committed definitions.

**Exit** The protocol packages pass fixture and fuzz checks without network access, Laravel or a database. Invalid inputs stay within configured limits.

### Phase 4. NNTP, retrieval and moderation

- [ ] Create the spot, moderation, ban, retrieval run and checkpoint schemas. Build a scripted NNTP test server that can stall, disconnect, truncate or send malformed and pipelined replies.
- [ ] Test oversized lines, cumulative byte and line limits across chunks, compressed frames followed by another reply and bzip2 output exceeding the limit. Verify bounded buffering, disposal of unsafe connections and no checkpoint advance on rejection.
- [ ] Implement the connection pool, initial scan, incremental retrieval, backfill, enrichment, bounded retries and ordered writes. Support `spot:retrieve`, `spot:enrich` and `spot:import-lists`.
- [ ] Prototype [dynamic connection sharing](#provider-connections-and-scan-boundaries) across HTTP and CLI processes. Test detecting active commands through their locks and rebalancing at batch boundaries. Compare with per-slot advisory locks as a baseline. Measure database usage, peak overlap, HTTP latency and throughput. Test process death and database disconnects. Evaluate borrowing idle HTTP slots only if they can be returned promptly.
- [ ] Test [run history](#retrieval-and-enrichment-history) with retrieval and enrichment running together. Kill retrieval mid-batch, restart it and verify only its predecessor is marked interrupted while enrichment continues unchanged. Repeat in reverse. Check committed counts after replay and daily pruning around the 90-day cutoff, including an active run.
- [ ] Race a scheduled run against a manual one. Test normal unlock, process death and loss of the dedicated database session. Verify the old writer cannot advance progress and the next run can acquire the lock.
- [ ] Test backend lag at 100 and 101 articles, the lowest safe upper bound and a lagging replacement connection. Interrupt XOVER, verify the two-retry limit and check that partial ranges never move the checkpoint.
- [ ] Test HEAD recovery on a fresh connection, then simulate five failed attempts with both requests timing out each time. Verify backoff, checkpoint continuity, manual and on-demand recovery, and unchanged attempt counts during outages and cancellation.
- [ ] Simulate retrieval, enrichment and precaching under HTTP load. With 20 connections verify four reserved for HTTP and background shares of 16, then 8/8, then 6/5/5. Simulate both accepted overlap and quota refusals. Verify pools converge after the handoff, blocked jobs back off without consuming retries, small pools respect the reserve cap and one-slot providers serialize all work.
- [ ] Advance a test clock through 15 minutes. Verify three bounded enrichment runs and one retrieval run when idle. Confirm only `spot:enrich` processes scheduled retries. Test the configurable cap, oldest-due ordering, tied deadlines, future deadlines and progress for both pending spots and retries.
- [ ] Race HTTP and scheduled enrichment in both completion orders. Verify success survives a stale timeout, two timeouts for the same version count once, and late results cannot recreate deleted rows.
- [ ] Verify PostgreSQL assigns a UUIDv7 once per spot. Replay the same message across providers and through enrichment without changing its public ID.
- [ ] Test [invalid spot deletion](#invalid-spots) during scans and enrichment. Cover definitive absence, fallback success and a stale failure racing successful enrichment. Verify per-reason counts after commit, rollback and replay.
- [ ] Interrupt work at batch boundaries in both directions. Test [permanent moderation](#permanent-moderation) before and after the target arrives. Verify mismatched owners, late personal commands during forward retrieval and untrusted signatures cannot delete. Confirm authorized deletion removes the row and survives replay, backfill, provider changes and run-history pruning.

**Exit** A fresh scan produces a usable catalog. Disconnects, write failures and restarts leave no gaps or duplicate spots. The race detector passes. Compare throughput and memory against phase 0 on the same workload.

### Phase 5. Search, browsing and downloads

- [ ] Implement PostgreSQL search, cursor ordering, grouped filters and read state. Inspect query plans on a fully scanned catalog. Test equal timestamps and two users with distinct read watermarks.
- [ ] Add PostgreSQL regression fixtures for literal titles, dotted and hyphenated titles, phrases, exclusions and equivalent `candy*` and `candy%` prefixes. Confirm that words found only in a description do not match. Check the same results through browsing and Newznab in phase 6.
- [ ] Build the browser, detail page and shared layouts. Test scroll restoration, theme switching, safe BBCode rendering, image previews, missing content and on-demand enrichment.
- [ ] Deliver image and NZB assembly, alternate provider support, download history, `spot:precache` and `spot:prune-cache`. Test compressed-only storage, byte-for-byte gzip passthrough, plain XML, `gzip;q=0`, corruption, size limits and concurrent misses.
- [ ] Start a second `spot:precache` during an active run. Verify it exits before opening a socket and leaves retrieval and enrichment running. Kill the first precache process and confirm the next invocation can acquire its lock.
- [ ] Verify both cache types use the same two-level directory convention across downloads, precaching and daily pruning. Trigger deletion through moderation and on-demand validation. Check counts, history cleanup, file eviction and denial of every old UUID link even if a cached file survives.

**Exit** Users can browse, filter and download from a fresh scan. Pagination has no gaps or duplicates. Moderated spots are gone from the database and their cached media is inaccessible. Measure search latency during retrieval and CPU, memory and latency per cache hit.

### Phase 6. Newznab and client integration

- [ ] Implement the seven [Newznab actions](#newznab-client-contract), identifier filters, localized TV queries, offsets, totals and throttling. Verify unsupported names and shorthand actions return XML errors and generated download links use `t=get`.
- [ ] Test multiple categories, movie and TV subtypes and consistency between capabilities, filters and returned categories. Verify imported and new users can search and download from every category regardless of admin status. Check the same catalog visibility in the browser.
- [ ] Follow the same UUIDv7 from RSS GUID to details and download for two users with distinct keys. Verify Sonarr and Radarr can deliver usable NZBs to SABnzbd and NZBGet with existing and newly issued keys.

**Exit** Clients can search and download using Go's URLs. Each user receives only their own credential-bearing links. Invalid credentials produce XML errors.

### Phase 7. Administration and production deployment

- [ ] Finish user management, assisted 2FA recovery controls, the read-only moderation log and retention cleanup. Test non-admin denials and self-deletion protection.
- [ ] Check the admin dashboard against known runs. Simulate a provider outage, a spike in XML rejections, a failed mail job and a download error. Verify lag, last success, enrichment backlog and deletion counts.
- [ ] Package the application and assets. Configure cron, worker supervision, persistent file storage, backups and health checks. Test the [nginx configuration](#nginx-configuration) with `nginx -t` and real requests. Verify HTTPS links, secure cookies, spoofed forwarding headers, client-IP rate limits, Inertia navigation and log redaction.
- [ ] Check gzip negotiation and `Vary: Accept-Encoding` on ordinary web responses through nginx. Compare compressed NZB downloads byte for byte with cached files and verify `gzip;q=0` still returns plain XML.
- [ ] Rehearse a [single-instance update](#graceful-binary-updates) during an uncached NZB download, a mail job and a retrieval batch. Allow brief HTTP failures. Verify a retried download succeeds, no partial cache file is served, the job finishes once and retrieval resumes without gaps or overlap. Check all three roles use the new release. Exercise a routine restart and roll back a failed startup.
- [ ] Validate Compose stop deadlines. Stop the scheduler container during retrieval and again during enrichment. Confirm each child receives `SIGTERM`, closes connections, releases its lock and exits before forced termination. Check the next run resumes committed work.
- [ ] Rehearse database and encryption-key restoration. Document installation, runtime configuration, commands and recovery.
- [ ] Rehearse [application key rotation](#application-key-rotation) with enrolled test accounts. With the previous key configured, verify authenticator login, an unused recovery code and the original Newznab key. Restore a pre-rotation backup with its matching key in isolation.

**Exit** A single HTTP instance restarts on the same port behind nginx. Updates and rollback preserve committed work and queued jobs. Restoration recovers accounts, API access and enrolled 2FA.

### Phase 8. Rehearse and switch

- [ ] On an isolated installation, rehearse the user-only copy and the smoke tests. Build the production catalog independently from NNTP.
- [ ] Warn users before switching that queued or delayed releases may still point to old Spotweb download URLs. If one fails, repeat the search against SpotEngine and request the release again using the fresh link. Keep the existing API key. Verify this recovery during rehearsal.
- [ ] Briefly pause account and key changes on Spotweb. Run the final dry run, copy users once and verify the active human account count and exact key matches without printing credentials. Remove access to the source database.
- [ ] Complete the operator's first password setup through Mailtrap, promote the imported account with `spot:admin:promote <username>` and verify dashboard access and the original API key before switching clients.
- [ ] Point representative clients at the new endpoint. Check capabilities, search, downloads, password setup through Mailtrap and 2FA. Monitor failed deliveries and invalid-key errors.
- [ ] Keep Spotweb intact for rollback. Hold account edits and key rotations until the checks pass. If they fail, route traffic back before reopening account changes.

**Exit** Existing users retain their keys. SpotEngine runs independently with a fresh catalog, new user IDs and no dependency on Spotweb.
