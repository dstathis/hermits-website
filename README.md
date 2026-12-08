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

For production, generate secrets with `openssl rand -hex 32`.

## Features

- **Event management** — create, edit, delete events from the admin panel
- **Email subscriptions** — double opt-in confirmation email flow
- **Event notifications** — notify confirmed subscribers about new events with per-subscriber unsubscribe tokens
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
links and event notifications all keep working; only new signups stop.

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
internal/middleware/           — CSRF, rate limiting, auth, session signing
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
