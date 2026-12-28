# web/ — React SPA frontend

Vite + React + TypeScript SPA for the Go + React rewrite of finances-tracker.
It is built to `web/dist` and served by the Go server (embedded) at the same
URLs as the original Flask app, per `REWRITE_SPEC.md`.

## Scripts

```sh
npm install     # install dependencies (Node 22)
npm run dev     # Vite dev server with a proxy to the Go backend (localhost:7070)
npm run build   # tsc -b (strict) && vite build -> web/dist
npm run lint    # eslint (typescript-eslint + react-hooks)
npm run preview # serve the production build locally
```

## Structure

```
src/
  main.tsx                 entry: BrowserRouter + App
  App.tsx                  routes: /login, /register, /months, /months/:id, /account, fallback -> /login
  auth.tsx                 boot probe: GET /api/me; guards render after it resolves
  toast.tsx                flash replacement: aria-live alerts at the top of <main>, auto-dismiss 5s
  api/
    types.ts               typed API payloads (amounts are decimal strings)
    client.ts              typed fetch client; CSRF via X-CSRFToken on every POST;
                           snake_case/camelCase tolerant payload normalisation
  pages/                   Login, Register, Months, MonthDetails, Account (OIDC settings)
  components/
    Layout.tsx             navbar + <main> shell + route guards (RequireAuth/GuestOnly)
    Modal.tsx              Bootstrap-styled modal without bootstrap's JS bundle
    details/               account card, bills/incomes tables, entry modals
  lib/
    canvas.ts              layout constants + findOpenPosition/overlap algorithm (ported verbatim)
    validation.ts          client-side validation mirroring app/forms.py messages
    money.ts               integer-cent amount parsing/formatting ("£" + 2 decimals)
  styles/                  Bootstrap 5 + Font Awesome via npm imports; dark theme copied
                           from app/static/css/style.css
```

## API contract notes

- `GET /api/me` runs on boot; anonymous users on protected routes are sent to
  `/login`. The `csrfToken` from `/api/me` (or `GET /api/csrf`) is sent as the
  `X-CSRFToken` header on every POST.
- `GET /api/months/:id` is expected to return `{ id, name, accounts: [{ id,
  name, posX, posY, width, height, bills: [...], incomes: [...], totalBills,
  totalIncomes, remainder }], canvasMinHeight }` with amounts as decimal
  strings and dates as `YYYY-MM-DD | null`. Snake_case aliases (e.g.
  `pos_x`, `due_date`, `total_bills`) are also accepted, and totals/
  `canvasMinHeight` are recomputed client-side if omitted.
- Field-level server errors are read from `fieldErrors` in the error envelope
  and shown inline; snake_case keys (`confirm_password`, `due_date`,
  `destination_account`, `is_paid`) are normalised to the camelCase form names.
- OIDC login/link/disconnect POST with the CSRF header; the server's redirect
  is followed with `window.location` (fetch reports the final URL).
- All asset URLs are absolute root paths (`base: '/'`); no CDN resources.

## Deviations from the Jinja templates

- Bootstrap's modal/collapse JS is replaced by small React components using
  the same Bootstrap classes; modals stay open on validation errors instead of
  being re-opened after a full page round-trip.
- Confirm dialogs use `window.confirm` with the exact template strings.
- Due date input renders as `type="text"` (WTForms default) validated against
  `YYYY-MM-DD`; amounts are text inputs with `inputmode="decimal"`.
- Validation messages reproduce the WTForms wording the Flask app flashed
  (e.g. "Field must be between 3 and 64 characters long.").
