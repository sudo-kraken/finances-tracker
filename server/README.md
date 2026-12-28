# Finances Tracker — Go backend

This is the Go rewrite of the Flask backend (`app/`) described in
`REWRITE_SPEC.md`. It exposes the same URLs, the same database schema and
migrations, Werkzeug-compatible password hashes, and the JSON HTTP API for
the React frontend in `web/`.

## Layout

```
server/
  go.mod, go.sum
  cmd/server/                  entrypoint: env validation, migrations, graceful shutdown
  internal/config/             env parsing (SECRET_KEY, PORT, DATABASE_FOLDER, SQLALCHEMY_DATABASE_URI, ALLOW_REGISTRATION, OIDC_*, SESSION_COOKIE_SECURE)
  internal/db/                 driver selection (SQLite default, PostgreSQL, MySQL best-effort) + migration engine (ports of app/schema_migrations.py migrations 1–7)
  internal/models/             row structs matching the schema exactly
  internal/auth/               Werkzeug-compatible password hashing (scrypt:32768:8:1 / pbkdf2:<digest>:<iter>)
  internal/session/            HMAC-SHA256 signed JSON cookie ("session", HttpOnly, SameSite=Lax) + CSRF token
  internal/oidc/               OIDC client: startup validation, discovery, PKCE S256, token exchange, userinfo validation
  internal/api/                all HTTP handlers, CSV export, SPA serving, middleware (CSRF, security headers, OIDC-only enforcement)
  internal/api/*_test.go       httptest-based integration tests
  webui/                       //go:embed of the SPA build (web/dist copied to webui/dist by the Docker build)
  scripts/werkzeug-crosscheck  helper that prints a Go-generated hash for verification with Werkzeug
```

## Running

```
SECRET_KEY=$(python -c "import secrets; print(secrets.token_urlsafe(32))") \
DATABASE_FOLDER=./data go run ./cmd/server
```

- Listens on `0.0.0.0:$PORT` (default 7070); refuses to start without
  `SECRET_KEY` ("SECRET_KEY must be set to a long, random value.").
- The bundled SQLite database lives at `$DATABASE_FOLDER/finances.db`
  (default `/app/app/db`). `SQLALCHEMY_DATABASE_URI` overrides it
  (`sqlite:////path`, `postgresql://…`, `postgresql+psycopg://…`,
  `mysql://…`).
- Migrations run at startup under a dialect-appropriate lock
  (`BEGIN IMMEDIATE` on SQLite, `pg_advisory_xact_lock(1179535694)` on
  PostgreSQL, `GET_LOCK` on MySQL). On an up-to-date database they are a
  no-op that still recreates any missing table (create_all semantics).
- SQLite connections set `PRAGMA foreign_keys = ON` and
  `PRAGMA busy_timeout = 30000`.

## Testing

```
go build ./...
go vet ./...
gofmt -l .        # must print nothing
go test ./...
```

Coverage highlights (`go test ./... -v`):

- `internal/auth`: verifies four real Werkzeug-generated hash vectors
  (default scrypt and `pbkdf2:sha256`, unicode and 128-character
  passwords), generation format/round-trip, malformed-hash handling. The
  reverse direction (Werkzeug verifying a Go-generated hash) was verified
  with Werkzeug 3.x; `scripts/werkzeug-crosscheck` reproduces it.
- `internal/db`: fresh-schema migration, idempotence, hand-created
  pre-migration ("legacy-shaped") database upgraded to the same result the
  Python engine produces, legacy-owner creation, SQLite owner triggers,
  missing-table recreation on a fully migrated database.
- `internal/api`: registration gate + legacy-owner claim, login/logout,
  CSRF enforcement, garbage-cookie handling, month CRUD + duplication with
  calendar-clamped due dates (`addMonthsClamped`: Jan 31 → Feb 28/29, Aug 31
  → Sep 30), transfer bill create/edit lifecycle (linked income updates and
  deletion), account delete unlinking, income delete unlinking, amount
  validation, `update_position` bounds (400/350 min, 10000/1200 max,
  y ≤ 10000), CSV export byte parity (BOM, CRLF, minimal quoting, formula
  guard), security headers, SPA routes/fallbacks, legacy
  `POST /months/<id>` form endpoints, and the full OIDC flows
  (login auto-provision, link with `prompt=login`, disconnect, expired
  state, provider failure, username collision, registration-gate claim,
  OIDC-only mode) against a mock provider.
- `internal/oidc`: startup validation error strings, URL validation,
  display-name normalization, identity validation, authorize-URL PKCE.
- `internal/session`: cookie round-trip, tampering/foreign-key rejection,
  clear semantics, single-use flow/flash, CSRF token stability.

## API contract (for the React frontend)

All JSON endpoints return errors as
`{"error": "<message>", "fieldErrors": {"field": ["msg"]}}` with a 4xx
status. Field validation messages match the WTForms texts (e.g.
"This field is required.", "Field must be between 3 and 64 characters
long.", "Use no more than two decimal places."). Unauthenticated JSON
requests get `401 {"error": "Authentication required."}`; missing owned
resources get `404 {"error": "Not found."}`.

Every mutating request requires the CSRF token via the `X-CSRFToken`
header (legacy form posts may use the `csrf_token` form field). Fetch it
from `GET /api/csrf`; `GET /api/me` also creates the session and returns
`{authenticated, userId, username, csrfToken, oidc: {enabled, only,
displayName}, registrationOpen, localLoginEnabled, flash?}` where `flash`
(message/category) carries one-shot messages from OIDC redirects.

Amounts are JSON strings with at most 2 decimals (`"12.34"`); dates are
`YYYY-MM-DD` strings or null. Success payloads:

| Endpoint | Success body |
|---|---|
| `POST /api/auth/login` | `{"ok": true}` (401 on bad credentials) |
| `POST /api/auth/register` | `{"ok": true}` (409 "Username already taken.") |
| `POST /logout`, `POST /api/auth/logout` | `{"ok": true}` |
| `GET /api/months` | `{"months": [{id, name, archived, createdAt}]}` newest first |
| `POST /months` | `{id, name, ...}` (form-encoded posts redirect 302, like the legacy pages) |
| `GET /api/months/<id>` | `{month, accounts: [{id, name, posX, posY, width, height, createdAt, totalBills, totalIncomes, remainder, bills: [...], incomes: [...]}]}` |
| `POST /months/<id>/edit` / `delete` / `duplicate` | `{"ok": true}` |
| `POST /months/<id>/accounts` | account object |
| `POST /months/<id>/bills` | bill object |
| `POST /months/<id>/incomes` | income object |
| `POST /account/<id>/edit` / `delete` | `{"ok": true}` |
| `POST /account/<id>/update_position` | `{"success": true}` |
| `POST /bill/<id>/edit` / `delete` | `{"ok": true}` |
| `POST /income/<id>/edit` / `delete` | `{"ok": true}` |
| `GET /api/oidc/settings` | `{connected, identity: {email, issuer, lastLoginAt}, canDisconnect, oidcOnly, displayName}` |
| `POST /auth/oidc/login` / `link` | `302` to the provider's authorize URL |
| `POST /auth/oidc/disconnect` | `{"ok": true}` for JSON requests, `302` to the settings page otherwise |
| `GET /months/<id>/export.csv` | CSV attachment (`Content-Disposition: attachment; filename="month-<id>.csv"`) |

Unknown `GET` paths serve the SPA shell (client routing); unknown `/api/*`
paths return JSON 404.

## Notes / deviations from the Python app

- The React build replaces `webui/dist` at Docker build time; a
  placeholder `index.html` is checked in so the server builds and tests
  without the frontend.
- Flash messages (Python `flash`) travel through the session and are
  surfaced by `GET /api/me` as a one-shot `flash` field instead of being
  rendered server-side.
- OIDC userinfo is validated from the userinfo endpoint (or unverified
  `id_token` claims when the provider publishes no userinfo endpoint),
  matching the claims authlib exposes; the nonce is sent but not echoed
  back by userinfo flows.
- PostgreSQL primary keys use `GENERATED BY DEFAULT AS IDENTITY`
  (spec DDL); SQLite uses the rowid alias, exactly like SQLAlchemy.
