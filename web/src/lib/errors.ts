import { ApiError } from "../api/client";
import type { FieldErrors } from "../api/types";

/** Human message for an unknown failure, with the server's wording preferred. */
export function apiErrorMessage(error: unknown, fallback: string): string {
  if (error instanceof ApiError) return error.message;
  if (error instanceof Error && error.message) return error.message;
  return fallback;
}

/** Server-side per-field validation errors, if any. */
export function fieldErrorsOf(error: unknown): FieldErrors {
  return error instanceof ApiError ? error.fieldErrors : {};
}
