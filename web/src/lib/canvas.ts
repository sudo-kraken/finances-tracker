/**
 * Layout constants and pure algorithms for the account canvas, ported
 * verbatim from the <script> block in app/templates/month_details.html.
 */

export const GAP = 16;
export const MIN_CARD_WIDTH = 400;
export const MIN_CARD_HEIGHT = 350;
export const MAX_CARD_HEIGHT = 1200;
/** Mirror of the server's layout bound: x + width must stay within this. */
export const MAX_LAYOUT_WIDTH = 10000;
export const DESKTOP_QUERY = "(min-width: 768px)";

export interface Rect {
  x: number;
  y: number;
  width: number;
  height: number;
}

/** Geometry of one account card, including the last persisted layout. */
export interface CardGeometry extends Rect {
  layoutX: number;
  layoutY: number;
  layoutWidth: number;
  layoutHeight: number;
}

export function clamp(value: number, min: number, max: number): number {
  return Math.min(Math.max(value, min), Math.max(min, max));
}

export function numberValue(value: string | undefined, fallback = 0): number {
  const number = value === undefined ? Number.NaN : Number.parseFloat(value);
  return Number.isFinite(number) ? number : fallback;
}

export function overlaps(candidate: Rect, placed: Rect, spacing = GAP): boolean {
  return !(
    candidate.x + candidate.width + spacing <= placed.x ||
    placed.x + placed.width + spacing <= candidate.x ||
    candidate.y + candidate.height + spacing <= candidate.y ||
    placed.y + placed.height + spacing <= candidate.y
  );
}

/**
 * First free 50px-grid slot scanning top-down then left-right, ported from the
 * template script (y <= 5000, x <= maxX, remainder maxX x when not on grid,
 * fallback below the lowest placed card).
 */
export function findOpenPosition(
  width: number,
  height: number,
  placed: Rect[],
  canvasWidth: number,
): { x: number; y: number } {
  const maxX = Math.max(0, canvasWidth - width);
  for (let y = 0; y <= 5000; y += 50) {
    for (let x = 0; x <= maxX; x += 50) {
      const candidate = { x, y, width, height };
      if (!placed.some((item) => overlaps(candidate, item))) return { x, y };
    }
    if (maxX % 50 !== 0) {
      const candidate = { x: maxX, y, width, height };
      if (!placed.some((item) => overlaps(candidate, item))) return { x: maxX, y };
    }
  }
  const bottom = placed.reduce((maximum, item) => Math.max(maximum, item.y + item.height), 0);
  return { x: 0, y: bottom + GAP };
}

/**
 * Server-side canvas min-height rule: max(1200, max(pos_y + height + 100)).
 * Used when the API does not include an explicit canvasMinHeight.
 */
export function defaultCanvasMinHeight(
  accounts: Array<{ posY: number; height: number }>,
): number {
  return Math.max(
    1200,
    accounts.reduce((maximum, account) => Math.max(maximum, account.posY + account.height + 100), 0),
  );
}
