/** Typed API payloads (REWRITE_SPEC.md "HTTP API for the React frontend"). */

export type FieldErrors = Record<string, string[]>;

/** GET /api/me */
export interface Me {
  authenticated: boolean;
  userId: number | null;
  username: string | null;
  csrfToken: string;
  oidc: {
    enabled: boolean;
    only: boolean;
    displayName: string;
  };
  registrationOpen: boolean;
  localLoginEnabled: boolean;
  /** One-shot server flash (Flask-style message surfaced by the backend). */
  flash: { message: string; category: "error" | "warning" | "success" | "info" } | null;
}

/** GET /api/months */
export interface MonthSummary {
  id: number;
  name: string;
}

/** GET /api/months/:id — one bill. */
export interface Bill {
  id: number;
  name: string;
  /** Decimal string with at most two decimals. */
  amount: string;
  /** "YYYY-MM-DD" or null. */
  dueDate: string | null;
  category: string | null;
  owner: string | null;
  isPaid: boolean;
  /** Set when the bill transfers to another account. */
  transferAccountId: number | null;
  /** Destination account name; resolved client-side if the server omits it. */
  transferAccountName: string | null;
  /** Set when the transfer generated the linked income in the destination. */
  linkedIncomeId: number | null;
}

/** GET /api/months/:id — one income. */
export interface Income {
  id: number;
  name: string;
  amount: string;
  contributor: string | null;
}

/** GET /api/months/:id — one account card. */
export interface Account {
  id: number;
  name: string;
  posX: number;
  posY: number;
  width: number;
  height: number;
  bills: Bill[];
  incomes: Income[];
  totalBills: string;
  totalIncomes: string;
  remainder: string;
}

/** GET /api/months/:id — full month payload for the details page. */
export interface MonthDetail {
  id: number;
  name: string;
  accounts: Account[];
  /** CSS min-height of the canvas (server: max(1200, maxY + height + 100)). */
  canvasMinHeight: number;
}

/** GET /api/oidc/settings */
export interface OidcSettings {
  connected: boolean;
  identity: {
    email: string | null;
    issuer: string;
    lastLoginAt: string | null;
  } | null;
  canDisconnect: boolean;
  oidcOnly: boolean;
  displayName: string;
}

/** Fields of the add/edit bill forms (camelCase, as sent to the API). */
export interface BillFields {
  name: string;
  owner: string;
  amount: string;
  dueDate: string;
  category: string;
  isPaid: boolean;
  transfer: boolean;
  /** 0 means "-- No Transfer --". */
  destinationAccountId: number;
}

/** Fields of the add/edit income forms. */
export interface IncomeFields {
  name: string;
  amount: string;
  contributor: string;
}
