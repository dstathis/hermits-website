# The Deranged Hermits — Website

MTG club website for The Deranged Hermits, hosting proxy-friendly Legacy and Premodern tournaments in Athens, Greece.

## Quick Start

### Prerequisites
- Docker & Docker Compose

### Run with Docker Compose

```bash
make run
```

The site will be available at **http://localhost** (Caddy reverse proxy on ports 80/443).

### Create an Admin User

```bash
make seed USER=admin PASS=your-password EMAIL=you@example.com
```

`EMAIL` is optional.

### Configuration

Copy `.env.example` to `.env` and edit as needed:

```bash
cp .env.example .env
```

| Variable | Description | Default |
|---|---|---|
| `DOMAIN` | Domain for Caddy HTTPS | `localhost` |
| `DATABASE_URL` | PostgreSQL connection string | `postgres://hermits:hermits@db:5432/hermits?sslmode=disable` |
| `PORT` | Internal HTTP listen port | `8080` |
| `SESSION_SECRET` | Secret for session signing & CSRF | `change-me-in-production` |
| `API_KEY` | Bearer token for `/api` routes | (empty — API disabled) |
| `BASE_URL` | Public URL of the site (used in emails) | `http://localhost` |
| `SMTP_HOST` | SMTP server hostname | (empty — email disabled) |
| `SMTP_PORT` | SMTP server port | `587` |
| `SMTP_USER` | SMTP username | |
| `SMTP_PASS` | SMTP password | |
| `SMTP_FROM` | From address for emails | `noreply@derangedhermits.com` |
| `NOTIFY_HOUR` | Hour (0-23, Europe/Athens) scheduled announcements go out | `11` |
| `OPENSWISS_API_KEY` | openswiss API key for mirroring events (see [openswiss mirroring](#openswiss-mirroring)) | (empty — mirroring disabled) |
| `OPENSWISS_BASE_URL` | openswiss instance to create them on; only self-hosters set this | `https://openswiss.dev` |

For production, generate secrets with `openssl rand -hex 32`.

## Features

- **Event management** — create, edit, delete events from the admin panel
- **Email subscriptions** — double opt-in confirmation email flow, with confirmation re-sends and hard-delete unsubscribes (see [Unsubscribing](#unsubscribing))
- **Scheduled event announcements** — each event opts in to an automatic email N days beforehand, with per-subscriber unsubscribe tokens (see [Scheduled event announcements](#scheduled-event-announcements))
- **openswiss mirroring** — a new event creates a matching tournament on openswiss.dev and links to it for registration (see [openswiss mirroring](#openswiss-mirroring))
- **iCal downloads** — add events to your calendar
- **JSON API** — programmatic access with Bearer token auth
- **CSRF protection** — double-submit cookie pattern on all browser forms
- **Rate limiting** — per-IP limits on login, subscribe, and API routes (see [Reverse proxy & trust model](#reverse-proxy--trust-model))
- **Subscription kill switch** — pause public signups from the admin panel when the form is being spammed (see [Anti-spam](#anti-spam))
- **Signed sessions** — HMAC-SHA256 signed session cookies
- **Caddy reverse proxy** — automatic HTTPS with Let's Encrypt in production
- **Health check** — `GET /health` endpoint
- **Graceful shutdown** — drains connections on SIGTERM
- **Structured logging** — JSON logs via `log/slog`

## openswiss mirroring

Tournaments are run on [openswiss](https://openswiss.dev), so each event here can
point at an openswiss tournament that players register through.

**What it does.** Saving an event whose **Registration URL** is empty creates a
tournament on openswiss with the same title, description, date and location,
opens its registration, and stores its public URL
(`https://openswiss.dev/tournaments/<id>`) back on the event as the registration
link. That link is shown on the home page, the events list, the event page, and
in the announcement email. Editing the event afterwards pushes the same four
fields to the openswiss tournament, so the description stays identical on both
sites. Deleting an event here does **not** delete the openswiss tournament.

Format and entry fee have no openswiss equivalent and live on this site only.

**Times.** openswiss has no timezone handling: its own form posts a naive
`2006-01-02T15:04`, and its pages print `scheduled_at` back without converting.
So the mirror sends the Athens wall clock the admin typed, labelled `Z` — the
digits players read on openswiss then match the digits on this site. Sending a
properly-offset instant instead made a 17:00 event display as 15:00 there.

**Setting it up.**

1. Register an account on the openswiss instance.
2. Have an openswiss site admin give that account the global **organizer** role
   (`/admin/users` there). Creating tournaments is organizer-only, so a plain
   player account gets `403 forbidden`.
3. Create an API key for the account at `/account`, and set it as
   `OPENSWISS_API_KEY`. The key's user becomes the admin of every tournament it
   creates, which is what lets later edits sync.
4. Self-hosting openswiss? Point `OPENSWISS_BASE_URL` at your instance, with no
   trailing path — registration URLs are built as `<base>/tournaments/<id>`.
   Otherwise leave it unset; it falls back to `https://openswiss.dev`.

`OPENSWISS_API_KEY` is the whole switch. Set it and events are mirrored; leave it
empty and mirroring is off — events are then saved with whatever registration
link the admin typed in, nothing is created anywhere, and the openswiss controls
and warnings are left out of the admin panel entirely.

**Per-event control.** The event form has two fields for this:

- **Registration URL** — fill it in to point somewhere else entirely (a form, a
  Discord thread, an openswiss tournament that already exists) and no tournament
  is created. A URL on the configured openswiss instance — pasted in or created
  here — also receives later edits.
- **Don't create a tournament on openswiss** — opts this event out completely.
  It is stored on the event, so editing an event that deliberately has no
  tournament does not create one later.

**When openswiss is unreachable.** The event is always saved. A failed mirror
just leaves the registration link empty, which the admin dashboard's
**Registration** column shows as `⚠ none`, and the flash message says so. Saving
the event again retries, so a key fixed or an outage over is one more save away.

## Scheduled event announcements

The event form arms an announcement per event: a checkbox (ticked by default for
a new event) and a lead time in days (7 by default). A background sweep every 15
minutes sends each armed announcement at `NOTIFY_HOUR` in Europe/Athens on the
day that many days before the event. Nothing is sent at creation time, and the
dashboard's **Notify** button remains the manual override for sending on demand.

The send ledger is the `notified_at` column on `events`, and the thing that makes
it reliable is that `db.ClaimDueEventNotifications` stamps it **inside the same
`UPDATE` that selects the due rows**. A claim and a read are therefore one
atomic operation, so a restart mid-sweep, two overlapping sweeps, or two app
instances cannot all send the same announcement — unlike the single-ingress
assumption the rate limiter depends on, this part is genuinely safe to run more
than one of.

Four behaviours that look like bugs and are not:

- **A lead time that has already passed counts as due.** Create an event three
  days out with a seven-day lead and it goes out on the next sweep rather than
  never. Skipping it would be a silent no-op, which is the exact failure this
  feature was built to end.
- **An announcement that reached nobody is not recorded.** If every single send
  fails — which is what an empty `SMTP_HOST` or a dead relay looks like — the
  claim is released and the next sweep retries, logging one `ERROR` per
  recipient. Zero *confirmed subscribers* is different: there was nobody to tell,
  so the claim stands and the event is not retried forever.
- **Editing an event never re-arms it.** `db.UpdateEvent` deliberately leaves
  `notified_at` alone, so fixing a typo in a title does not mail the list twice.
  The edit form says so when the announcement has already gone out.
- **`migrations/003_event_notifications.sql` defaults `notify_enabled` to
  `false`,** even though the form ticks the box. That default is what stops
  deploying the migration from announcing the entire existing calendar at once.
  Changing it to `true` would do exactly that on the next `make deploy`.

The scheduler is the only stoppable background worker in the codebase:
`cmd/server/main.go` cancels its context on SIGTERM and then *waits* for it,
because `defer database.Close()` would otherwise race a sweep still in flight.
Do not copy `internal/middleware/ratelimit.go`'s cleanup goroutine as a model —
it is a bare `for`/`sleep` loop with no exit condition and leaks one goroutine
per limiter.

## Unsubscribing

`/unsubscribe?token=...` **deletes** the subscriber row. It used to set
`confirmed = false` and keep the row, which made an unsubscribed person
indistinguishable from someone who signed up and never clicked their
confirmation link. Four things followed from that, none of them obvious:

- the admin panel showed them as "⏳ Pending", so who had left was unknowable
- `make purge-pending` deleted them as collateral, since it targets
  `confirmed = false`
- the dead row kept holding the `UNIQUE` email, so the subscribe form's
  `ON CONFLICT (email) DO NOTHING` told them "you're already subscribed" and sent
  nothing. **They could never get back on the list** without an admin deleting
  the row by hand
- `ConfirmSubscriber` matches `WHERE token = $1 AND confirmed = false`, so the
  confirmation link in their *original* signup email went live again and could
  silently resurrect a subscription they had deliberately cancelled

Two consequences of the hard delete worth knowing:

- **A second click on an unsubscribe link returns 404.** The row is gone, so
  there is nothing to match, and unsubscribe is no longer idempotent. This will
  happen in practice — `/unsubscribe` is a bare GET, and mail scanners and
  browser prefetchers follow GET links in email. The compensating fact is that an
  accidental unsubscribe is now **recoverable**: the email address is free again,
  so the person can simply subscribe once more. Under the old behaviour they were
  stuck until an admin intervened. `TestUnsubscribeByToken_SecondCallFails` pins
  the 404 so it reads as a decision rather than an accident.
- **`confirmed = false` now means exactly one thing**: signed up, never
  confirmed. That makes the admin panel's "⏳ Pending" badge unambiguous and
  `make purge-pending` do precisely what its name says.

Still open, and the reason the 404 above is tolerable rather than good:
`/unsubscribe` has no confirmation step, so a prefetcher can unsubscribe someone
who never clicked. The fix is a POST confirmation page; it is not implemented.

### Re-sending confirmation emails

`POST /subscribe` on an address that already has an **unconfirmed** row re-sends
the confirmation email rather than silently doing nothing, which is what used to
trap anyone whose first confirmation email was lost or filtered. The existing
token is reused, so a link from the earlier attempt keeps working.

`db.UpsertSubscriber` will only resend once per `confirmationResendAfter`
(15 minutes, `internal/handlers/subscribe.go`), tracked in
`subscribers.confirmation_sent_at`. That cooldown is load-bearing: the endpoint
is public, unauthenticated, and rate-limited only per-IP, so an unthrottled
resend would let anyone rotating addresses use the form to mail a victim
indefinitely. A throttled request is indistinguishable from a successful one to
the visitor — it still says to check the inbox, which is true, one went out
minutes ago.

A `NULL` `confirmation_sent_at` is immediately resendable. That is both the state
of every row predating `migrations/004_subscriber_confirmation.sql` and the
desired behaviour: it unsticks everyone currently stranded unconfirmed.

An address that is **already confirmed** gets no email and is told it is already
subscribed.

## Reverse proxy & trust model

The app must be reachable **only** through Caddy. `docker-compose.yml` uses
`expose:` rather than `ports:` for the app service precisely so that nothing can
reach it directly.

Rate limiting keys on the client IP from `middleware.ClientIP`, which takes the
**rightmost** entry of `X-Forwarded-For`. That is the only position a client
cannot write: Caddy appends the real peer address, so everything to its left is
client-supplied and trivially spoofable. Trusting the leftmost value would let an
attacker rotate the header and mint a fresh rate-limit bucket per request,
bypassing the limiter entirely. As defense in depth, the `Caddyfile` also sets
`header_up X-Forwarded-For {http.request.remote.host}`, which replaces the header
so the app only ever sees one entry.

Two ways to break this, both silent:

- **Exposing the app port directly** (`expose:` → `ports:`, or running
  `go run ./cmd/server` on a public host). Then there is no proxy appending
  anything, and any client can forge `X-Forwarded-For` freely.
- **Putting a CDN or second proxy in front of Caddy.** The rightmost entry then
  becomes that intermediary's address rather than the visitor's, collapsing every
  visitor into a single shared bucket — a self-inflicted global DoS rather than a
  bypass. If you do this, `internal/middleware/ratelimit.go` is the one file to
  change.

Note also that access logs come from chi's logger, which records
`r.RemoteAddr` — in production that is always Caddy's internal container
address, so a 429 cannot be attributed to a client from the logs alone. If you
fix that, use `middleware.ClientIP` in a custom log formatter; do **not** use
chi's `RealIP` middleware, which trusts `True-Client-IP` and `X-Real-IP`
(neither set by Caddy, so client-injectable) and otherwise reads the leftmost
`X-Forwarded-For` entry, reintroducing the bypass.

### Anti-spam

The subscribe form carries a honeypot field (`website`), hidden from humans by
the `.hp-field` rule in `static/style.css` and dropped server-side when non-empty.
The form lives in one shared partial, `templates/_subscribe_form.html`, so every
page that renders it gets the trap; `internal/handlers/templates.go` parses that
partial into every page template set so it cannot be omitted. Because the CSS is
the only thing hiding the decoy, a change that stops `static/style.css` being
served would surface a visible "Website" box whose contents are silently
discarded. Honeypot trips are logged at `WARN` with the client IP and user agent
and **no** submitted email, so autofill false positives are detectable without
recording who tried to subscribe.

#### Subscription kill switch

When the honeypot and the rate limiter aren't enough, the **Subscriptions**
section of the admin panel pauses public signups outright. While paused, the
shared form partial renders an explanation asking visitors to try again later
instead of the form, and `POST /subscribe` refuses to create rows regardless of
what the page showed — so a stale tab, a cached page, or a bot posting directly
is turned away too. Existing subscribers, pending confirmations, unsubscribe
links and event notifications all keep working; only new signups stop. Note that
"pending confirmations keep working" includes the re-send path, so a paused form
will not re-send either — the switch is checked before anything is stored.

The state lives in the `settings` table (key `subscriptions_enabled`) rather
than in process memory, so a restart or redeploy in the middle of a spam wave
can't silently reopen signups. A missing key means signups are open, which is
how every database that predates the switch behaves. It stays off until an
admin turns it back on.

`migrations/002_settings.sql` creates that table with `CREATE TABLE IF NOT
EXISTS`, and the server applies the file on every boot via
`db.ApplySchemaFile`. That is deliberate: Postgres runs
`docker-entrypoint-initdb.d` only when the data directory is *empty*, so an
already-deployed database would never see a migration added later. Schema
changes handled this way ship with `make deploy` and must stay idempotent.

## JSON API

All `/api` endpoints require `Authorization: Bearer <API_KEY>` header.

```bash
# List upcoming events
curl -H "Authorization: Bearer your-api-key" http://localhost/api/events?upcoming=true

# Create an event
curl -X POST http://localhost/api/events \
  -H "Authorization: Bearer your-api-key" \
  -H "Content-Type: application/json" \
  -d '{
    "title": "Legacy Tournament",
    "format": "Legacy",
    "date": "2026-04-05T16:00:00+03:00",
    "location": "Dragonphoenix Inn",
    "location_url": "https://maps.google.com/...",
    "entry_fee": "10€",
    "description": "Proxy-friendly Legacy tournament. All proxies must be color prints."
  }'
```

`POST`/`PUT /api/events` mirror to openswiss exactly as the admin form does:
omit `registration_url` to have a tournament created and its link returned in
the response, send one to use it as-is, or send `"openswiss_skip": true` to opt
out. An empty `registration_url` in the response means the mirror did not
happen.

## Testing

### Run all tests locally

```bash
make test
```

This starts a temporary PostgreSQL container on port 5433, runs the full test suite, and tears it down.

### Run unit tests only (no database required)

```bash
make test-unit
```

This compiles every test file and runs everything that does not need PostgreSQL.
Database-backed tests report as explicit `SKIP` rather than silently passing — if
`TEST_DATABASE_URL` is unset, `go test` would otherwise print `ok` for
`internal/handlers` and `internal/db` having run **zero** tests, which hides
whether a test has ever actually executed. `make test` is the real gate.

### Run with an existing database

```bash
export TEST_DATABASE_URL="postgres://hermits_test:hermits_test@localhost:5433/hermits_test?sslmode=disable"
docker compose -f docker-compose.test.yml up -d db
go test -v -count=1 -p 1 ./...
docker compose -f docker-compose.test.yml down
```

Tests also run automatically on pull requests and on pushes to `main` via GitHub Actions.

## Makefile

Run `make help` to see all available targets.

## Project Structure

```
cmd/server/main.go           — HTTP server entrypoint
cmd/seed/main.go             — CLI to create admin users
internal/config/              — Environment-based configuration
internal/db/                  — Database queries (events, subscribers, auth)
internal/handlers/            — HTTP handlers (home, events, subscribe, admin, API)
internal/mail/                — SMTP email sending
internal/middleware/          — CSRF, rate limiting, auth, session signing
internal/notify/              — Event announcement email + the scheduler that sends it
internal/openswiss/           — REST client for mirroring events to openswiss.dev
migrations/                   — SQL schema & migrations
templates/                    — Go HTML templates
static/                       — CSS, images
Caddyfile                     — Caddy reverse proxy config
```

## Hero Image

Place the hero image at `static/art.png` for the homepage hero background. Recommended resolution: 1920×640px.

## License

Copyright (C) 2026 Dylan Stephano-Shachter

This program is free software: you can redistribute it and/or modify it under the terms of the GNU Affero General Public License as published by the Free Software Foundation, either version 3 of the License, or (at your option) any later version.

See [LICENSE.txt](LICENSE.txt) for the full license text.
