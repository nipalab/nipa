# Deploying the SaaS on a VPS (no Docker)

Runbook for a single-VPS production deployment of the enterprise server
(`nipad-ee`) with **zero-downtime restarts and upgrades**: two color instances
(blue/green) behind Caddy, which terminates TLS for the single h2c server port
and proxies to the active color. Postgres and the S3 chunk store are managed
services; the VPS only runs Caddy and `nipad-ee`.

```
clients ──TLS──▶ Caddy :80/:443 ──h2c──▶ nipad-ee@<active> 127.0.0.1:8001|8002
                    (Let's Encrypt)              │
                                                 ├──▶ managed postgres
                                                 └──▶ managed S3 bucket
```

An upgrade starts the idle color, waits for `/readyz`, flips the Caddy upstream
and drains the previous color. New connections never see a refused port, and
in-flight operations keep running until the server's drain window ends.

**TLS is required in front of every server, including the free `nipad`.**
Neither binary terminates TLS: the single port speaks cleartext HTTP/1.1 and
h2c, so without a TLS proxy (Caddy as below, nginx, a cloud load balancer)
passwords, SSH login exchanges, access/refresh tokens and repository content
cross the network readable and replayable. Bind the server to loopback (or a
private network) behind the proxy, and have clients use `https://` URLs;
`nipa login` warns when it sends credentials to a non-loopback host without
`https://`. Set `PUBLIC_BASE_URL` to that `https://` origin: SSH key login is
bound to it and it is the only origin the REST API grants CORS to (none when
unset; the SPA itself is same-origin and needs none).

## Host layout

| Path | Purpose |
|---|---|
| `/opt/nipa/blue/nipad-ee`, `/opt/nipa/green/nipad-ee` | per-color binaries (keep the previous one for rollback) |
| `/etc/nipa/config.yaml` | shared settings (database, S3, secrets, SaaS flags) |
| `/etc/nipa/.env` | optional shared env overrides (same keys as `config.yaml`) |
| `/etc/nipa/blue.env`, `/etc/nipa/green.env` | per-color `SERVER_ADDRESS`/`SERVER_PORT`/`SHUTDOWN_TIMEOUT_SECONDS` (templates in `deploy/nipad-ee.env.sample`) |
| `/etc/systemd/system/nipad-ee@.service` | template unit (`deploy/nipad-ee@.service`) |
| `/etc/caddy/Caddyfile` | TLS edge (`deploy/caddy/Caddyfile`) |
| `/etc/caddy/caddy.env` | Caddy env, `MARKETING_UPSTREAM` (`deploy/caddy/caddy.env.sample`) |
| `/etc/caddy/maintenance/index.html` | page Caddy serves while no color answers (`deploy/caddy/maintenance/index.html`) |
| `/etc/systemd/system/caddy.service.d/nipa.conf` | drop-in loading `caddy.env` (`deploy/caddy/caddy.service.d/nipa.conf`) |
| `/var/lib/nipa/active-color` | which color receives traffic (written by `deploy/upgrade.sh`) |
| `journalctl -u nipad-ee@blue` / `@green` | server logs |

Every key can live in `config.yaml`, `/etc/nipa/.env` or a systemd
`EnvironmentFile` (environment wins). Both colors share `config.yaml`, so `JWT_KEY`, `CHUNK_URL_SIGNING_KEY`,
`MFA_ENCRYPTION_KEY` and the database/S3 settings are identical across flips.
Sessions, presigned chunk URLs and enrolled second factors stay valid across
restarts; do not rotate those keys during an upgrade.

## Prerequisites

- A VPS with systemd (Debian/Ubuntu assumed below) and root/sudo.
- DNS: an `A`/`AAAA` record for the public host (e.g. `nipalab.com`) pointing
  at the VPS; the Netlify marketing site stays reachable at its own
  `*.netlify.app` hostname (see below).
- Firewall: allow `22`, `80`, `443` only. The color ports stay on loopback.
- Managed Postgres (15+), reachable with TLS, and a managed S3-compatible
  bucket. Enable bucket versioning and (recommended) object lock/retention for
  chunk data.
- Caddy installed from the official repo (provides the `caddy` binary and the
  `caddy.service` unit).

## First-time install

1. **Build the release.** From a checkout on the build machine:

   ```
   make web build-server-ee      # static (CGO_ENABLED=0) bin/nipad-ee with the embedded SPA
   sha256sum bin/nipad-ee        # ship this checksum with the binary
   ```

### Marketing site (Netlify)

The marketing site is a separate Astro deployment (the `nipa-web` repo on
Netlify). Caddy serves both the app and the marketing site on `nipalab.com`:
the `@marketing` matcher proxies the landing page, `/pricing`, `/download`,
`/support`, `/contact`, `/privacy`, `/terms`, the guides at `/guides`,
`/_astro/*`, `/screenshots/*` and the root assets (`favicon.svg`,
`apple-touch-icon.png`, `logo.svg`, `og.png`, `robots.txt`, `site.webmanifest`,
`sitemap-*.xml`); every other path goes to `nipad-ee`. The product's REST API
docs stay at `/docs`, which is why the marketing guides live at `/guides`.
Because Caddy owns the apex domain, the upstream must be the Netlify site's
own origin (its `*.netlify.app` hostname), never `https://nipalab.com` — that
would proxy Caddy back into itself. Caddy sends the upstream's own host
(`{upstream_hostport}`), so the Netlify site does not need `nipalab.com` as a
domain alias. Marketing links are root-relative, so navigation stays on the
domain; `Sign in` / `Open dashboard` / `/register` link to the app on the same
origin. A marketing change only needs a Netlify deploy — no `nipad-ee`
rebuild or blue/green flip:

- Keep the `@marketing` `handle` block in `deploy/caddy/Caddyfile` ahead of the
  app's `reverse_proxy`. `upgrade.sh` only rewrites the `reverse_proxy
  127.0.0.1:<port>` line, so the marketing upstream is untouched by flips.
- Add every new marketing page route or root asset to the `@marketing` matcher
  and to the reserved org slugs (`internal/usecase/reserved.go` and
  `web/src/slug.ts`), or the app's SPA routes will shadow it. Run
  `npm run build && npm run routes` in `nipa-web` to print the matcher for the
  current build and fail when the Caddyfile misses a route;
  `TestMarketingRoutesAreReservedOrgSlugs` fails when a matcher path is not a
  reserved org slug.
- Before deploying a Caddyfile that adds a path, make sure no organization
  already uses that slug (it would become unreachable), for example
  `SELECT slug FROM organizations WHERE slug IN ('contact','download','guides','privacy','support','terms');`
  and rename any hit.
- `nipa-web` builds flat files (`pricing.html`) with `trailingSlash: 'never'`,
  so Netlify serves pages without redirects. After the first deploy check
  `curl -sI https://nipalab.com/pricing` (200, no `netlify.app` in `Location`),
  `/guides/cli` (marketing) and `/docs` (REST API docs).
- Point it at the Netlify site with `MARKETING_UPSTREAM` (required: the
  Netlify-generated origin, never `https://nipalab.com`) in
  `/etc/caddy/caddy.env` (step 6).
- Build `nipa-web` with the default base `/` (`netlify.toml` carries the build
  command and cache headers); `site` in `astro.config.mjs` sets the canonical
  origin. The `*.netlify.app` hostname stays reachable, but canonical tags point
  to `nipalab.com`.

`make marketing-dist` remains an optional fallback that builds the site with
base `/web/` and embeds a copy into `nipad-ee` (for a SaaS host without the
Caddy proxy); it is not part of the Netlify deployment.

2. **Create the service user and directories.**

   ```
   sudo useradd --system --home /nonexistent --shell /usr/sbin/nologin nipa
   sudo install -d -o root -g root -m 0755 /opt/nipa/blue /opt/nipa/green
   sudo install -d -o root -g nipa -m 0750 /etc/nipa
   sudo install -d -o root -g root -m 0755 /var/lib/nipa
   sudo install -m 0755 bin/nipad-ee /opt/nipa/blue/nipad-ee
   ```

3. **Write `/etc/nipa/config.yaml`** (start from `config.yaml.sample`). The
   must-change list for a public SaaS:

   | Key | Value |
   |---|---|
   | `DATABASE_DSN` | `postgres://user:pass@host:5432/nipa?sslmode=require` |
   | `JWT_KEY` | long random secret (`openssl rand -base64 48`) |
   | `MFA_ENCRYPTION_KEY` | `openssl rand -base64 32`; encrypts TOTP secrets (MFA is on by default here, `MFA_ENABLED`). Losing or changing it disables every enrolled user's second factor |
   | `CHUNK_URL_SIGNING_KEY` | different long random secret |
   | `CHUNK_STORAGE` | `s3` (or omit; enterprise defaults to S3) |
   | `CHUNK_S3_ENDPOINT`, `CHUNK_S3_REGION`, `CHUNK_S3_BUCKET`, `CHUNK_S3_PREFIX` | managed bucket |
   | `CHUNK_S3_ACCESS_KEY_ID` / `CHUNK_S3_SECRET_ACCESS_KEY` | leave empty to use the AWS env/instance providers |
   | `SAAS_MODE` | `1` (enables registration, social login and the storage ledger; the marketing site is served by Caddy from Netlify) |
   | `SAAS_FREE_QUOTA_BYTES` | free-tier quota per new account |
   | `EMAIL_BASE_URL` | `https://nipalab.com` (required in SaaS mode) |
   | `PUBLIC_BASE_URL` | `https://nipalab.com`, the host clients dial (SSH key login is bound to it, falling back to `EMAIL_BASE_URL`; the only CORS origin) |
   | `EMAIL_SENDER` + provider keys | e.g. `sendgrid`/`scaleway`/`smtp`; `off` logs a warning and registration emails are not delivered |
   | `OAUTH_BASE_URL`, `OAUTH_*` | optional, enable Google/GitHub sign-in |
   | `LOG_FORMAT` | `json` |

   `nipad-ee` refuses to start when `JWT_KEY` or `CHUNK_URL_SIGNING_KEY` is
   empty, still the sample value, shorter than 32 characters, or when both
   are the same. While MFA is on, an `MFA_ENCRYPTION_KEY` that does not
   decode to at least 32 bytes is a startup error; an unset one leaves
   two-factor authentication unavailable (startup logs enrolled accounts it
   cannot ask). The host clock must be NTP-synced: drift beyond 30 s breaks
   enrolled logins.

   Keep the file `0640 root:nipa`. Do **not** set `SNOWFLAKE_NODE_ID`: the
   colors run concurrently during a flip and lease distinct node ids from
   postgres (a fixed id would let two instances mint colliding ids).

4. **Per-color env files.**

   ```
   sudo cp deploy/nipad-ee.env.sample /etc/nipa/blue.env
   sudo cp deploy/nipad-ee.env.sample /etc/nipa/green.env
   sudo sed -i 's/^SERVER_PORT=.*/SERVER_PORT=8002/' /etc/nipa/green.env
   ```

   `SHUTDOWN_TIMEOUT_SECONDS` bounds the whole graceful shutdown (in-flight
   pushes/merges plus the dispatcher and exporter drain); set it above your
   longest expected operation (60 is a good start) and keep the unit's
   `TimeoutStopSec=180` above it. To take `/metrics` and pprof off the main
   port, set `METRICS_ADDRESS` per color (e.g. `9101` blue, `9102` green;
   a bare port binds loopback) and scrape that port.

5. **Install the unit and start the blue color.**

   ```
   sudo install -m 0644 deploy/nipad-ee@.service /etc/systemd/system/nipad-ee@.service
   sudo systemctl daemon-reload
   sudo systemctl enable nipad-ee@blue
   sudo systemctl start nipad-ee@blue     # migrates the schema, then serves
   curl -fsS http://127.0.0.1:8001/readyz
   ```

   `nipad-ee` applies pending postgres migrations at startup before listening;
   the unit's `ExecStartPost` fails the start if `/readyz` never turns green.
   Only the active color is enabled at boot: `upgrade.sh` enables the new color
   and disables the old one on every flip and rollback, so a reboot starts the
   color Caddy points at.

6. **Caddy.**

   ```
   sudo install -m 0644 deploy/caddy/Caddyfile /etc/caddy/Caddyfile
   sudo install -D -m 0644 deploy/caddy/maintenance/index.html /etc/caddy/maintenance/index.html
   sudo install -m 0640 -g caddy deploy/caddy/caddy.env.sample /etc/caddy/caddy.env
   sudoedit /etc/caddy/caddy.env           # MARKETING_UPSTREAM=https://<site>.netlify.app
   sudo install -D -m 0644 deploy/caddy/caddy.service.d/nipa.conf \
     /etc/systemd/system/caddy.service.d/nipa.conf
   sudo systemctl daemon-reload
   sudo systemctl enable --now caddy
   sudo systemctl restart caddy            # pick up the drop-in if caddy was running
   echo blue | sudo tee /var/lib/nipa/active-color
   ```

   On a host other than `nipalab.com`, change the site address and the ACME
   `email` in `/etc/caddy/Caddyfile` first.

   The Caddyfile already points at `127.0.0.1:8001` (blue), sets HSTS and the
   basic security headers, logs requests as JSON to the journal, and answers
   404 for `/metrics`, `/readyz` and `/debug/pprof` (probe them on the
   loopback port; `/healthz` and `/version` stay public). Keep the
   `reverse_proxy 127.0.0.1:<port> {` line shape: `upgrade.sh` rewrites it.
   When no color answers, its `handle_errors` block serves the maintenance
   page (Caddy 2.8+; gRPC and API callers get a maintenance refusal instead,
   see [MAINTENANCE.md](MAINTENANCE.md#hard-downtime-the-caddy-maintenance-page)).

   Chunk uploads in proxy mode (`CHUNK_UPLOAD_MODE=proxy`, set in
   `deploy/nipad-ee.env.sample` for the SaaS R2 bucket) flow through Caddy to
   `nipad-ee` as bundles of many chunks, up to `CHUNK_BUNDLE_MAX_MIB`
   (default 64 MiB) per request: do not add a `request_body max_size` below
   that (the shipped Caddyfile sets none). The server holds at most
   `CHUNK_PROXY_BUFFER_MIB` (default 256) of bundle bodies in memory and
   writes R2 itself, so server to R2 traffic counts against the VPS
   outbound transfer; bring-your-own storage projects still upload directly.
   Each instance also keeps up to `TREE_CACHE_BYTES` (default 256 MiB) of
   decoded tree listings and chunk lists in memory (a 100,000-file project's
   whole tree is ~62 MiB); size the container for both. The cache needs no
   coordination between colors or instances (see
   `docs/internals/server.md` "Tree cache").
   The SaaS default is provisional until the push-throughput loadtest rerun
   (MinIO, R2 direct, R2 proxy) picks it. Directly uploaded chunks (direct
   mode, bring-your-own storage) are read back and hashed at confirm; with
   `CHUNK_VERIFY_MODE=head` confirm only HEADs them for their size and trusts
   the client's hash (a bad object breaks only its own project, clients
   catch it on download and report it with `ReportCorruptChunks`, which
   re-hashes the object and deletes it when it is really bad so a push of
   the content uploads it again; see `docs/internals/protocol.md`, Confirm
   and Corrupt chunk reports).

   `upgrade.sh` refuses to run while `MARKETING_UPSTREAM` is empty and passes
   `/etc/caddy/caddy.env` to `caddy validate --envfile`, so the check sees
   the same values as the running Caddy (`NIPA_CADDY_ENV` overrides the path).

7. **First admin.** Register the first account through the web UI (SaaS mode),
   confirm the email, then promote it directly in postgres:

   ```sql
   UPDATE users SET is_admin = true, is_super_admin = true
   WHERE email = 'you@example.com';
   ```

8. **Smoke test** with a real client over TLS (requires a client build that
   supports `https://` URLs):

   ```
   nipa login --host https://nipalab.com
   nipa version --server https://nipalab.com/org/project
   curl -fsS https://nipalab.com/healthz
   curl -sI https://nipalab.com/ | grep -i strict-transport-security
   ```

## Pre-launch checklist

- [ ] DNS `A`/`AAAA` for the host point at the VPS; firewall allows only 22/80/443.
- [ ] Postgres reachable with `sslmode=require` (or stricter); connection limit
      sized for `2 × pool + headroom`; automated backups/PITR on.
- [ ] S3 bucket versioning on; credentials scoped to the bucket/prefix.
- [ ] `JWT_KEY` and `CHUNK_URL_SIGNING_KEY` generated with `openssl rand -base64 48`
      (the server refuses weak values); `config.yaml` is `0640 root:nipa`.
- [ ] `MFA_ENCRYPTION_KEY` generated with `openssl rand -base64 32` and backed up;
      NTP active (`timedatectl` shows `System clock synchronized: yes`).
- [ ] `SAAS_MODE=1`, `EMAIL_BASE_URL`, `EMAIL_SENDER` + provider keys set, and a
      registration email actually arrives.
- [ ] `/etc/caddy/caddy.env` has the Netlify origin; `curl -sI https://<host>/pricing`
      is 200 and `/docs` is the API docs.
- [ ] First admin registered and promoted.
- [ ] One full `upgrade.sh` run and one `--rollback` done on the host.
- [ ] A reboot after a flip brings back the active color only
      (`systemctl is-enabled nipad-ee@blue nipad-ee@green`).

## Upgrades (zero downtime)

```
deploy/upgrade.sh /path/to/nipad-ee <sha256>   # normal upgrade
deploy/upgrade.sh --rollback                   # flip back to the previous color
```

What the script does:

1. Reads the active color (state file, falling back to the Caddyfile upstream).
2. Verifies the checksum, installs the binary into the **idle** color
   (`install` + atomic rename).
3. Starts the idle color and waits for `/readyz` (postgres ping) plus a
   `/version` smoke check.
4. Rewrites the `reverse_proxy` upstream, validates the Caddyfile (with
   `/etc/caddy/caddy.env`) and reloads Caddy. Reloads never drop established
   connections; new traffic goes to the new color, which is now enabled at boot.
5. Waits for the old color's connections to drain (`ss`, bounded by
   `NIPA_DRAIN_TIMEOUT`), then `systemctl stop` → SIGTERM → graceful shutdown:
   `/readyz` answers 503 while draining, in-flight requests get the
   `SHUTDOWN_TIMEOUT_SECONDS` budget (shared with the dispatcher and exporter
   drain), then the process exits, and the old color is disabled at boot.
6. Writes the new active color.

Failure behavior: every failure before the Caddy reload stops the idle color,
restores the Caddyfile and leaves production untouched. The previous binary
stays on disk, so `--rollback` re-starts the old color and flips back. Roll
back **before** the next migration if the release changed the schema (see
below).

### In-flight behavior

- gRPC/REST calls on established connections finish during the drain window;
  long pushes are safe if `SHUTDOWN_TIMEOUT_SECONDS` covers them. Operations
  still running when the window expires are cut off (the server logs
  `server shutdown incomplete`), so keep the budget above your slowest
  operation.
- Chunk transfers in the enterprise server go directly to S3 via presigned
  URLs, so they do not touch the server or Caddy and survive a flip. Keep
  `CHUNK_URL_SIGNING_KEY` stable across restarts; presigned URLs issued before
  a flip remain valid until `CHUNK_PRESIGN_TTL_SECONDS` expires.
- The SPA keeps working: it holds no server-side session state (JWT + HttpOnly
  refresh cookie only).
- `nipa serve` daemons and MCP sessions reconnect to Caddy on the next call;
  an operation that errors mid-flip can simply be retried (pushes are
  idempotent).
- During the overlap both colors run webhook dispatchers; a webhook event can
  be delivered twice in the worst case. Consumers should treat deliveries as
  idempotent (the delivery id/event payload repeats). Email notifications are
  claimed atomically in postgres and are not affected.

### Schema migrations

Both colors apply pending migrations at startup, and the old color keeps
serving while the idle one migrates. Keep migrations **forward compatible** for
one release (add columns with defaults, backfill, then drop in a later
release). A rollback across a migration that dropped or renamed something may
be incompatible; when in doubt, upgrade forward and roll the code back only to
releases that share the current schema.

Known exception: the first release after `v26.11.1` drops
`refresh_tokens.token` (sqlite `000021`, postgres `000006`) and requires the
JWT `iss`/`aud` claims. While both colors run, the `v26.11.1` color fails
logins and token refreshes, every user signs in again once, and the code
cannot be rolled back to `v26.11.1` without `migrate-down`. Keep that flip
short.

### Tree redesign release (stop, back up, upgrade)

The release that drops the old tree tables (sqlite `000034`, postgres
`000025_drop_old_tree_tables`) is not a blue/green upgrade for a database
still on the old tree layout (anything before sqlite `000033` / postgres
`000024_tree_listings`, or at that version and not yet converted): an older
color writes the old tables while the new one converts and then drops them.
Deploy it with a short outage:

1. Stop both colors (`systemctl stop nipad-ee@blue nipad-ee@green`, or the
   free `nipad`).
2. Take a backup (managed-postgres snapshot, or a copy of the sqlite file
   with its `-wal`/`-shm` files). The drop is irreversible: its down
   migration refuses on a database with commits.
3. Install the new binary and start one color. At startup it migrates up to
   the tree listings version, converts every project (logged as `tree
   conversion: ...`; resumable, a crash or restart continues where it
   stopped), verifies every converted commit against the old tables, and
   only then drops them and applies the rest; `/readyz` stays down until
   then. A verifier mismatch or a conversion error keeps the old tables and
   the server exits with the reason. Several `nipad-ee` instances starting
   together wait on one another and upgrade once.
4. Start the other color as usual.

To convert and check by hand first, run `ee/cmd/migrate` (or `cmd/migrate`
for sqlite) with `-action convert-trees` (stops before the drop), then
`-action verify-trees`, then `-action up`. A database already past the drop
upgrades as usual.

### Per-project chunks release (wipe, not a rolling upgrade)

The release that introduces per-project chunks (sqlite `000029`, postgres
`000020_per_project_chunks`, chunk protocol 2) is a breaking release with no
backward compatibility: clients and servers must be upgraded together (an
older client is refused with `FailedPrecondition` "upgrade nipa", a newer
client refuses an older server), and existing chunk data is **wiped**, not
moved. The migration still backfills `chunks.project_id` and migrates a
non-empty database without errors (it refuses only when a chunk is linked to
two projects or a file references a chunk no project links), but objects
stored under the old global keys (`<prefix>/ab/cdef...`) are never read by the
new server, which uses `<prefix>/p/<project>/ab/cdef...`. Do not blue/green
this release; deploy it with a short outage:

1. Stop both colors (`systemctl stop nipad-ee@blue nipad-ee@green`, or the free
   `nipad`).
2. Reset the database: drop and recreate the postgres database (or schema)
   the server uses, e.g. `dropdb nipa && createdb -O nipa nipa`; for the free
   server delete the sqlite file (`nipa.db` plus its `-wal`/`-shm` files).
3. Empty the chunk storage: every object under `CHUNK_S3_PREFIX` in
   `CHUNK_S3_BUCKET` (e.g. `mc rm --recursive --force <alias>/<bucket>/<prefix>/`
   or `aws s3 rm --recursive s3://<bucket>/<prefix>/`), or the free server's
   `CHUNK_STORAGE_DIR`. Own-storage (BYO) buckets belong to customers: tell
   them to empty their prefix as well, the server never deletes there.
4. Install the new binary and start one color; it migrates the empty
   database at startup. Then upgrade every client (`nipa`, desktop, plugins)
   and push the test projects again.

## CI deploys (dev + production)

`.github/workflows/server-deploy.yml` builds `nipad-ee` on GitHub Actions and
runs `upgrade.sh` on the target host over SSH (`deploy/ci-deploy.sh`), so a CI
deploy is the same blue/green flip as a manual one. Each environment is its own
VPS set up with the steps above (its own domain in the Caddyfile, its own
`config.yaml`, database and bucket).

| Environment | Trigger | Gate |
|---|---|---|
| `dev` | every green `Build and Test` run on `main` | none |
| `production` | pushing a `v*` tag (full release) or a `server-v*` tag (server only) | the tagged commit must have a green `Build and Test` run, then the environment's required reviewers approve |
| either | **Actions → Server deploy → Run workflow** (`deploy` or `rollback`) | production `deploy` only from a `v*` or `server-v*` tag |

Deploys of one environment never overlap (`concurrency: deploy-<env>`). After
the flip the job polls `<DEPLOY_URL>/version` until it reports the built
version (`git describe --tags --always` over `v*` and `server-v*` tags, the
`server-` prefix dropped, so `server-v26.11.3` reports `v26.11.3`) and fails
otherwise. **Rollback** runs
`upgrade.sh --rollback` (flip back to the previous color's binary) without
building.

### On each host (once)

```
sudo useradd --create-home --shell /bin/bash deploy
sudo install -d -o deploy -g deploy -m 0700 ~deploy/.ssh
sudo tee ~deploy/.ssh/authorized_keys <<<'ssh-ed25519 AAAA... github-deploy-<env>'
sudo chown deploy:deploy ~deploy/.ssh/authorized_keys && sudo chmod 0600 ~deploy/.ssh/authorized_keys

# upgrade.sh lives outside the repo checkout, owned by root so the CI key
# cannot change what runs as root.
sudo install -o root -g root -m 0755 deploy/upgrade.sh /opt/nipa/upgrade.sh
echo 'deploy ALL=(root) NOPASSWD: /opt/nipa/upgrade.sh *' | sudo tee /etc/sudoers.d/nipa-deploy
sudo chmod 0440 /etc/sudoers.d/nipa-deploy && sudo visudo -c
```

The CI key can only upload binaries into `~deploy/releases` (the last 5 are
kept) and run `upgrade.sh`; sudo's `env_reset` drops any `NIPA_*` overrides.
Re-install `/opt/nipa/upgrade.sh` by hand when `deploy/upgrade.sh` changes.
Generate one key pair per environment (`ssh-keygen -t ed25519 -N '' -f
deploy-<env>`) and record the host key with `ssh-keyscan -p <port> <host>`
(verify the fingerprint against the server console).

### In GitHub (once)

**Settings → Environments**, create `dev` and `production`:

| Kind | Name | Value |
|---|---|---|
| variable | `DEPLOY_HOST` | host name or IP |
| variable | `DEPLOY_USER` | `deploy` |
| variable | `DEPLOY_PORT` | SSH port (optional, default 22) |
| variable | `DEPLOY_URL` | public origin, e.g. `https://dev.nipalab.com` / `https://nipalab.com` |
| secret | `DEPLOY_SSH_KEY` | that environment's private key |
| secret | `DEPLOY_KNOWN_HOSTS` | the `ssh-keyscan` line(s) |

For `production` also enable **Required reviewers** and set **Deployment
branches and tags** to the tag patterns `v*` and `server-v*` only; for `dev` restrict it to
`main`. Runners connect from GitHub's IP ranges, so SSH must be reachable from
them (or front it with Tailscale / a self-hosted runner and point
`DEPLOY_HOST` at that address).

Release flow: merge to `main` (dev updates), then `make release
version=vX.Y.Z && git push origin vX.Y.Z` and approve the production run. A
`v*` tag also publishes the GitHub release (`release.yml`: `nipa`/`nipad`) and
the desktop app (`desktop-release.yml`, which installed apps update from).

Server-only flow: `make release-server version=vX.Y.Z && git push origin
server-vX.Y.Z` deploys `nipad-ee` to production the same way and starts no
other workflow (no GitHub release, no desktop update). Both targets refuse a
version already used by either prefix. Versions are CalVer `vYY.MM.N` (`N` =
the month's release counter, shared by both prefixes), so a server hotfix is
the next counter: `v26.11.2` full, `server-v26.11.3` hotfix, `v26.11.4` or
`v26.12.1` next full release. `make` and
the desktop build describe only `v*` tags, so client builds never take a
server version.

## Day-2 operations

- **Logs:** `journalctl -u nipad-ee@blue -f` (JSON with `LOG_FORMAT=json`).
- **Health/metrics:** `/healthz` (liveness), `/readyz` (postgres readiness;
  503 while draining), `/version` (unauthenticated build info), `/metrics`
  (Prometheus, `METRICS_ENABLED=true` by default). Keep these on the loopback
  ports for probes; the sample Caddyfile answers 404 for `/metrics` and
  `/debug/pprof` on the public host, and `METRICS_ADDRESS` moves both to a
  separate loopback listener (the main port then answers 404 for them). To scrape metrics externally, add a
  matcher restricted to the scraper (or a basic-auth protected route) instead
  of removing that block outright.
- **Backups:** managed-postgres automated backups/PITR; S3 bucket versioning
  plus lifecycle rules. The VPS itself holds no state worth backing up
  (config + binaries only).
- **Timeouts:** the server sets `HTTP_READ_HEADER_TIMEOUT_SECONDS` (30) and
  `HTTP_IDLE_TIMEOUT_SECONDS` (300; on h2c only connections without an active
  stream are closed, clients reconnect) but no read/write timeout, so long
  chunk transfers and gRPC streams are never cut.
- **Capacity:** two color instances can be live briefly during a flip, so size
  the postgres connection limit for `2 × pool + headroom` (the pool is
  `DATABASE_MAX_OPEN_CONNS`, default 32; see `docs/POSTGRES.md`).
- **Maintenance windows:** `nipad-ee maintenance set read_only|full|frozen`
  from `/etc/nipa` (`cd /etc/nipa && sudo -u nipa /opt/nipa/<color>/nipad-ee
  maintenance status`), the admin page or the org and project settings.
  `frozen` is the mode for copying or moving the database: the server stops
  writing (deliveries, quota reconcile and lease renewal pause, sign-in and
  refresh are refused) and `/readyz` stays 200. A color started during the
  window still migrates and claims a node lease, so start one only against a
  writable database. Guide and runbooks (planned windows, moving postgres to
  another VPS, the keys that must stay identical) in
  [MAINTENANCE.md](MAINTENANCE.md).
- **Key rotation:** rotate `JWT_KEY` to invalidate all sessions, and
  `CHUNK_URL_SIGNING_KEY` to invalidate outstanding chunk URLs. Do this as a
  normal two-color rolling change (both colors read the same config file), not
  mid-flip, and expect existing presigned transfers to fail once.

## Growing beyond one VPS

The same unit and script scale out later: put a load balancer (or Caddy on a
separate host) in front of several VPSes, each running one or two colors, and
run `upgrade.sh` per VPS. `nipad-ee` already leases its snowflake node id from
postgres, so any number of instances can run concurrently.
