import { MIN_CARD_HEIGHT, MIN_CARD_WIDTH } from "../lib/canvas";
import { addAmounts, subtractAmounts } from "../lib/money";
import { defaultCanvasMinHeight } from "../lib/canvas";
import type {
  Account,
  Bill,
  FieldErrors,
  Income,
  Me,
  MonthDetail,
  MonthSummary,
  OidcSettings,
} from "./types";

/**
 * Typed fetch client for the Go backend (REWRITE_SPEC.md API table).
 * - Relative URLs only; cookies are same-origin session cookies.
 * - Every POST sends the CSRF token in the X-CSRFToken header.
 * - Errors are normalised to ApiError { message, status, fieldErrors }.
 * - JSON payloads are normalised defensively at this boundary: camelCase keys
 *   per the spec, with snake_case aliases accepted so either backend spelling
 *   works.
 */

export class ApiError extends Error {
  readonly status: number;
  readonly fieldErrors: FieldErrors;

  constructor(message: string, status: number, fieldErrors: FieldErrors = {}, options?: { cause?: unknown }) {
    super(message, options);
    this.name = "ApiError";
    this.status = status;
    this.fieldErrors = fieldErrors;
  }
}

let csrfToken = "";

export function setCsrfToken(token: string): void {
  if (token) csrfToken = token;
}

export function getCsrfToken(): string {
  return csrfToken;
}

type Raw = Record<string, unknown>;

function asRecord(value: unknown): Raw | null {
  return typeof value === "object" && value !== null && !Array.isArray(value)
    ? (value as Raw)
    : null;
}

function str(obj: Raw | null, keys: string[], fallback = ""): string {
  if (obj) {
    for (const key of keys) {
      const value = obj[key];
      if (typeof value === "string" && value !== "") return value;
      if (typeof value === "number" && Number.isFinite(value)) return String(value);
    }
  }
  return fallback;
}

function optStr(obj: Raw | null, keys: string[]): string | null {
  if (obj) {
    for (const key of keys) {
      const value = obj[key];
      if (typeof value === "string") return value;
      if (typeof value === "number" && Number.isFinite(value)) return String(value);
    }
  }
  return null;
}

function num(obj: Raw | null, keys: string[], fallback = 0): number {
  if (obj) {
    for (const key of keys) {
      const value = obj[key];
      if (typeof value === "number" && Number.isFinite(value)) return value;
      if (typeof value === "string" && value.trim() !== "" && Number.isFinite(Number(value))) {
        return Number(value);
      }
    }
  }
  return fallback;
}

function optNum(obj: Raw | null, keys: string[]): number | null {
  if (obj) {
    for (const key of keys) {
      const value = obj[key];
      if (typeof value === "number" && Number.isFinite(value)) return value;
      if (typeof value === "string" && value.trim() !== "" && Number.isFinite(Number(value))) {
        return Number(value);
      }
    }
  }
  return null;
}

function bool(obj: Raw | null, keys: string[], fallback = false): boolean {
  if (obj) {
    for (const key of keys) {
      const value = obj[key];
      if (typeof value === "boolean") return value;
      if (value === "true") return true;
      if (value === "false") return false;
    }
  }
  return fallback;
}

function arr(obj: Raw | null, key: string): Raw[] {
  const value = obj?.[key];
  if (!Array.isArray(value)) return [];
  return value.filter((item): item is Raw => asRecord(item) !== null);
}

const FIELD_KEY_ALIASES: Record<string, string> = {
  confirm_password: "confirmPassword",
  due_date: "dueDate",
  destination_account: "destinationAccountId",
  is_paid: "isPaid",
};

/** Map server field-error keys onto the camelCase names used by the forms. */
function normalizeFieldErrors(raw: unknown): FieldErrors {
  const errors: FieldErrors = {};
  const obj = asRecord(raw);
  if (!obj) return errors;
  for (const [key, value] of Object.entries(obj)) {
    if (!Array.isArray(value)) continue;
    const messages = value.filter((message): message is string => typeof message === "string");
    if (messages.length === 0) continue;
    errors[FIELD_KEY_ALIASES[key] ?? key] = messages;
  }
  return errors;
}

interface RequestOptions {
  method?: "GET" | "POST";
  body?: unknown;
}

async function safeJson(response: Response): Promise<unknown> {
  const text = await response.text();
  if (text === "") return null;
  try {
    return JSON.parse(text) as unknown;
  } catch {
    return null;
  }
}

/** Core request helper. Returns the parsed JSON body (or null when empty). */
async function requestJson(path: string, options: RequestOptions = {}): Promise<unknown> {
  const method = options.method ?? "GET";
  const headers: Record<string, string> = { Accept: "application/json" };
  let body: string | undefined;
  if (options.body !== undefined) {
    headers["Content-Type"] = "application/json";
    body = JSON.stringify(options.body);
  }
  if (method === "POST") headers["X-CSRFToken"] = csrfToken;

  let response: Response;
  try {
    response = await fetch(path, { method, headers, credentials: "same-origin", body });
  } catch (error) {
    throw new ApiError("Unable to reach the server.", 0, {}, { cause: error });
  }

  const payload = await safeJson(response);
  if (!response.ok) {
    const record = asRecord(payload);
    throw new ApiError(
      str(record, ["error"], `The request failed (${response.status}).`),
      response.status,
      normalizeFieldErrors(record?.fieldErrors ?? null),
    );
  }
  return payload;
}

// ---------------------------------------------------------------------------
// Auth / session
// ---------------------------------------------------------------------------

export async function getMe(): Promise<Me> {
  const raw = asRecord(await requestJson("/api/me"));
  const oidcRaw = asRecord(raw?.oidc);
  const flashRaw = asRecord(raw?.flash);
  const flashMessage = optStr(flashRaw, ["message"]);
  const rawCategory = str(flashRaw, ["category"], "info");
  const isCategory = (value: string): value is NonNullable<Me["flash"]>["category"] =>
    value === "error" || value === "warning" || value === "success" || value === "info";
  const me: Me = {
    authenticated: bool(raw, ["authenticated"]),
    userId: optNum(raw, ["userId", "user_id"]),
    username: optStr(raw, ["username"]),
    csrfToken: str(raw, ["csrfToken", "csrf_token"]),
    oidc: {
      enabled: bool(oidcRaw, ["enabled"]),
      only: bool(oidcRaw, ["only", "oidcOnly", "oidc_only"]),
      displayName: str(oidcRaw, ["displayName", "display_name"], "Pocket ID"),
    },
    registrationOpen: bool(raw, ["registrationOpen", "registration_open"], true),
    localLoginEnabled: bool(raw, ["localLoginEnabled", "local_login_enabled"], true),
    flash:
      flashMessage !== null
        ? { message: flashMessage, category: isCategory(rawCategory) ? rawCategory : "info" }
        : null,
  };
  setCsrfToken(me.csrfToken);
  return me;
}

/** GET /api/csrf — creates the session and returns the CSRF token. */
export async function getCsrf(): Promise<void> {
  const raw = asRecord(await requestJson("/api/csrf"));
  setCsrfToken(str(raw, ["csrfToken", "csrf_token"]));
}

export async function login(username: string, password: string): Promise<void> {
  await requestJson("/api/auth/login", { method: "POST", body: { username, password } });
}

export async function register(
  username: string,
  password: string,
  confirmPassword: string,
): Promise<void> {
  await requestJson("/api/auth/register", {
    method: "POST",
    body: { username, password, confirmPassword },
  });
}

/** POST /logout (spec: alias POST /api/auth/logout). */
export async function logout(): Promise<void> {
  await requestJson("/logout", { method: "POST" });
}

/**
 * POST to a page endpoint (OIDC login/link/disconnect) that answers with a
 * redirect. Browser navigation through the provider is cross-origin, which
 * fetch cannot follow, so JSON callers receive the target in `redirect` and
 * navigate themselves; legacy 302 responses are still honoured.
 */
export async function postFollowRedirect(path: string): Promise<void> {
  const response = await fetch(path, {
    method: "POST",
    headers: { "X-CSRFToken": csrfToken, Accept: "application/json" },
    credentials: "same-origin",
  });
  if (!response.ok) {
    const record = asRecord(await safeJson(response));
    throw new ApiError(
      str(record, ["error", "message"], `The request failed (${response.status}).`),
      response.status,
      normalizeFieldErrors(record?.fieldErrors ?? null),
    );
  }
  const payload = asRecord(await safeJson(response));
  const redirect = optStr(payload, ["redirect", "redirectUrl", "redirect_url"]);
  if (redirect) {
    window.location.href = redirect;
    return;
  }
  if (response.redirected && response.url) {
    window.location.href = response.url;
  }
}

// ---------------------------------------------------------------------------
// Months
// ---------------------------------------------------------------------------

function normalizeMonthSummary(raw: Raw): MonthSummary {
  return { id: num(raw, ["id"]), name: str(raw, ["name"]) };
}

export async function getMonths(): Promise<MonthSummary[]> {
  const raw = asRecord(await requestJson("/api/months"));
  return arr(raw, "months").map(normalizeMonthSummary);
}

export async function createMonth(name: string): Promise<MonthSummary | null> {
  const raw = asRecord(await requestJson("/months", { method: "POST", body: { name } }));
  const monthRaw = asRecord(raw?.month) ?? raw;
  if (!monthRaw || optNum(monthRaw, ["id"]) === null) return null;
  return normalizeMonthSummary(monthRaw);
}

function normalizeBill(raw: Raw): Bill {
  return {
    id: num(raw, ["id"]),
    name: str(raw, ["name"]),
    amount: str(raw, ["amount"], "0.00"),
    dueDate: optStr(raw, ["dueDate", "due_date"]),
    category: optStr(raw, ["category"]),
    owner: optStr(raw, ["owner"]),
    isPaid: bool(raw, ["isPaid", "is_paid"]),
    transferAccountId: optNum(raw, ["transferAccountId", "transfer_account_id"]),
    transferAccountName: optStr(raw, ["transferAccountName", "transfer_account_name"]),
    linkedIncomeId: optNum(raw, ["linkedIncomeId", "linked_income_id"]),
  };
}

function normalizeIncome(raw: Raw): Income {
  return {
    id: num(raw, ["id"]),
    name: str(raw, ["name"]),
    amount: str(raw, ["amount"], "0.00"),
    contributor: optStr(raw, ["contributor"]),
  };
}

function normalizeAccounts(rawList: Raw[]): Account[] {
  const parsed = rawList.map((raw) => {
    const bills = arr(raw, "bills").map(normalizeBill);
    const incomes = arr(raw, "incomes").map(normalizeIncome);
    return {
      raw,
      account: {
        id: num(raw, ["id"]),
        name: str(raw, ["name"]),
        posX: num(raw, ["posX", "pos_x", "x"], 0),
        posY: num(raw, ["posY", "pos_y", "y"], 0),
        width: num(raw, ["width"], MIN_CARD_WIDTH),
        height: num(raw, ["height"], MIN_CARD_HEIGHT),
        bills,
        incomes,
      },
    };
  });

  // Resolve transfer destination names from the month's account list when the
  // server only sends the id.
  const nameById = new Map<number, string>();
  for (const { account } of parsed) nameById.set(account.id, account.name);

  return parsed.map(({ raw, account }) => ({
    ...account,
    bills: account.bills.map((bill) => ({
      ...bill,
      transferAccountName:
        bill.transferAccountName ??
        (bill.transferAccountId !== null ? nameById.get(bill.transferAccountId) ?? null : null),
    })),
    totalBills:
      optStr(raw, ["totalBills", "total_bills"]) ?? addAmounts(account.bills.map((b) => b.amount)),
    totalIncomes:
      optStr(raw, ["totalIncomes", "total_incomes"]) ??
      addAmounts(account.incomes.map((i) => i.amount)),
    remainder:
      optStr(raw, ["remainder"]) ??
      subtractAmounts(
        optStr(raw, ["totalIncomes", "total_incomes"]) ??
          addAmounts(account.incomes.map((i) => i.amount)),
        optStr(raw, ["totalBills", "total_bills"]) ?? addAmounts(account.bills.map((b) => b.amount)),
      ),
  }));
}

export async function getMonth(id: number): Promise<MonthDetail> {
  const raw = asRecord(await requestJson(`/api/months/${id}`));
  const monthRaw = asRecord(raw?.month) ?? raw ?? {};
  const accounts = normalizeAccounts(arr(raw, "accounts"));
  return {
    id: num(monthRaw, ["id"], id),
    name: str(monthRaw, ["name"]),
    accounts,
    canvasMinHeight:
      optNum(raw, ["canvasMinHeight", "canvas_min_height"]) ?? defaultCanvasMinHeight(accounts),
  };
}

export async function renameMonth(id: number, name: string): Promise<void> {
  await requestJson(`/months/${id}/edit`, { method: "POST", body: { name } });
}

export async function deleteMonth(id: number): Promise<void> {
  await requestJson(`/months/${id}/delete`, { method: "POST" });
}

export async function duplicateMonth(id: number): Promise<void> {
  await requestJson(`/months/${id}/duplicate`, { method: "POST" });
}

// ---------------------------------------------------------------------------
// Accounts / bills / incomes
// ---------------------------------------------------------------------------

export async function createAccount(monthId: number, name: string): Promise<void> {
  await requestJson(`/months/${monthId}/accounts`, { method: "POST", body: { name } });
}

export interface BillPayload {
  accountId?: number;
  name: string;
  amount: string;
  dueDate: string | null;
  category: string | null;
  owner: string | null;
  isPaid: boolean;
  transfer: boolean;
  destinationAccountId: number | null;
}

export async function createBill(monthId: number, payload: BillPayload): Promise<void> {
  await requestJson(`/months/${monthId}/bills`, { method: "POST", body: payload });
}

export async function createIncome(
  monthId: number,
  payload: { accountId: number; name: string; amount: string; contributor: string | null },
): Promise<void> {
  await requestJson(`/months/${monthId}/incomes`, { method: "POST", body: payload });
}

export async function renameAccount(accountId: number, name: string): Promise<void> {
  await requestJson(`/account/${accountId}/edit`, { method: "POST", body: { name } });
}

export async function deleteAccount(accountId: number): Promise<void> {
  await requestJson(`/account/${accountId}/delete`, { method: "POST" });
}

export interface PositionPayload {
  x: number;
  y: number;
  width: number;
  height: number;
}

/** POST /account/:id/update_position — exact legacy bounds enforced server-side. */
export async function updateAccountPosition(
  accountId: number,
  payload: PositionPayload,
): Promise<void> {
  await requestJson(`/account/${accountId}/update_position`, { method: "POST", body: payload });
}

export async function editBill(billId: number, payload: BillPayload): Promise<void> {
  await requestJson(`/bill/${billId}/edit`, { method: "POST", body: payload });
}

export async function deleteBill(billId: number): Promise<void> {
  await requestJson(`/bill/${billId}/delete`, { method: "POST" });
}

export async function editIncome(
  incomeId: number,
  payload: { name: string; amount: string; contributor: string | null },
): Promise<void> {
  await requestJson(`/income/${incomeId}/edit`, { method: "POST", body: payload });
}

export async function deleteIncome(incomeId: number): Promise<void> {
  await requestJson(`/income/${incomeId}/delete`, { method: "POST" });
}

// ---------------------------------------------------------------------------
// OIDC settings (account page)
// ---------------------------------------------------------------------------

export async function getOidcSettings(): Promise<OidcSettings> {
  const raw = asRecord(await requestJson("/api/oidc/settings"));
  const identityRaw = asRecord(raw?.identity);
  return {
    connected: bool(raw, ["connected"]),
    identity: identityRaw
      ? {
          email: optStr(identityRaw, ["email"]),
          issuer: str(identityRaw, ["issuer"]),
          lastLoginAt: optStr(identityRaw, ["lastLoginAt", "last_login_at"]),
        }
      : null,
    canDisconnect: bool(raw, ["canDisconnect", "can_disconnect"]),
    oidcOnly: bool(raw, ["oidcOnly", "oidc_only"]),
    displayName: str(raw, ["displayName", "display_name"], "Pocket ID"),
  };
}
