/**
 * Money helpers. Amounts arrive as decimal strings with at most two decimals
 * (per REWRITE_SPEC.md) and are always displayed as "£" + two decimals, the
 * same formatting the Jinja templates produced with `"%.2f"|format`.
 *
 * All arithmetic is done on integer cents to avoid float rounding artifacts.
 */

const AMOUNT_PATTERN = /^-?\d+(\.\d+)?$/;

/** Parse a decimal string into integer cents. Returns null when not numeric. */
export function parseAmount(value: string): number | null {
  const trimmed = value.trim();
  if (trimmed === "" || !AMOUNT_PATTERN.test(trimmed)) return null;
  const negative = trimmed.startsWith("-");
  const unsigned = negative ? trimmed.slice(1) : trimmed;
  const [wholePart, fractionPart = ""] = unsigned.split(".");
  const whole = Number.parseInt(wholePart, 10);
  const digits = fractionPart.padEnd(2, "0").slice(0, 2);
  let cents = whole * 100 + Number.parseInt(digits, 10);
  // Spec guarantees at most two decimals, but round defensively if more arrive.
  if (fractionPart.length > 2 && Number(fractionPart[2]) >= 5) cents += 1;
  return negative ? -cents : cents;
}

/** Format integer cents as a plain decimal string, e.g. -150 -> "-1.50". */
export function formatAmountCents(cents: number): string {
  const sign = cents < 0 ? "-" : "";
  const abs = Math.abs(Math.round(cents));
  const whole = Math.floor(abs / 100);
  const fraction = abs % 100;
  return `${sign}${whole}.${String(fraction).padStart(2, "0")}`;
}

/** Format an API amount string for display, e.g. "12.5" -> "£12.50". */
export function formatGBP(value: string): string {
  return `£${formatAmountCents(parseAmount(value) ?? 0)}`;
}

/** Sum a list of amount strings, returning a two-decimal string. */
export function addAmounts(values: string[]): string {
  const total = values.reduce((sum, value) => sum + (parseAmount(value) ?? 0), 0);
  return formatAmountCents(total);
}

/** a - b, as amount strings. */
export function subtractAmounts(a: string, b: string): string {
  return formatAmountCents((parseAmount(a) ?? 0) - (parseAmount(b) ?? 0));
}

/** True when the amount is negative (used for the red remainder panel). */
export function isNegative(value: string): boolean {
  return (parseAmount(value) ?? 0) < 0;
}

/** "2025-02-28" -> "28/02/2025" (the template's dd/mm/yyyy rendering). */
export function formatDueDate(value: string): string {
  const match = /^(\d{4})-(\d{2})-(\d{2})/.exec(value);
  if (!match) return value;
  return `${match[2]}/${match[3]}/${match[1]}`;
}
