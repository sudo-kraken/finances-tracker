import { parseAmount } from "./money";
import type { BillFields, FieldErrors, IncomeFields } from "../api/types";

/**
 * Client-side validation mirroring app/forms.py. Messages reproduce the
 * WTForms wording the Flask app flashed (defaults plus the custom Regexp and
 * NumberRange messages), so the UI reads the same after the rewrite.
 */

export const MESSAGES = {
  required: "This field is required.",
  usernameLength: "Field must be between 3 and 64 characters long.",
  usernameMaxLength: "Field must be at most 64 characters long.",
  usernamePattern: "Use letters, numbers, dots, hyphens, or underscores.",
  passwordLength: "Field must be between 12 and 128 characters long.",
  passwordMismatch: "Field must be equal to Password.",
  amountPrecision: "Use no more than two decimal places.",
  amountRange: "Enter an amount between 0.01 and 9999999999.99.",
  amountFinite: "Enter a finite amount.",
  destinationRequired: "Choose a destination account for a transfer.",
  destinationSame: "A transfer must use a different destination account.",
  invalidDate: "Not a valid date value.",
} as const;

const USERNAME_PATTERN = /^[A-Za-z0-9][A-Za-z0-9_.-]*$/;
const NUMERIC_PATTERN = /^-?\d+(\.\d+)?$/;
const AMOUNT_RANGE_MIN_CENTS = 1; // 0.01
const AMOUNT_RANGE_MAX_CENTS = 999_999_999_999; // 9999999999.99

function push(errors: FieldErrors, field: string, message: string): void {
  const existing = errors[field];
  if (existing) existing.push(message);
  else errors[field] = [message];
}

export function hasErrors(errors: FieldErrors): boolean {
  return Object.keys(errors).length > 0;
}

/** True when a single field's error list is present and non-empty. */
export function fieldHasErrors(errors?: string[]): boolean {
  return errors !== undefined && errors.length > 0;
}

function validateTextField(
  errors: FieldErrors,
  field: string,
  value: string,
  maxLength: number,
): string {
  const trimmed = value.trim();
  if (trimmed === "") {
    push(errors, field, MESSAGES.required);
    return trimmed;
  }
  if (trimmed.length > maxLength) {
    push(errors, field, `Field must be at most ${maxLength} characters long.`);
  }
  return trimmed;
}

export interface LoginValues {
  username: string;
  password: string;
}

export function validateLogin(values: LoginValues): FieldErrors {
  const errors: FieldErrors = {};
  if (values.username.trim() === "") push(errors, "username", MESSAGES.required);
  else if (values.username.trim().length > 64) push(errors, "username", MESSAGES.usernameMaxLength);
  if (values.password === "") push(errors, "password", MESSAGES.required);
  return errors;
}

export interface RegistrationValues {
  username: string;
  password: string;
  confirmPassword: string;
}

export function validateRegistration(values: RegistrationValues): FieldErrors {
  const errors: FieldErrors = {};
  const username = values.username.trim();
  if (username === "") push(errors, "username", MESSAGES.required);
  else {
    // Length keeps validating past a failure (ValidationError, not StopValidation).
    if (username.length < 3 || username.length > 64) push(errors, "username", MESSAGES.usernameLength);
    if (!USERNAME_PATTERN.test(username)) push(errors, "username", MESSAGES.usernamePattern);
  }
  if (values.password === "") push(errors, "password", MESSAGES.required);
  else if (values.password.length < 12 || values.password.length > 128) {
    push(errors, "password", MESSAGES.passwordLength);
  }
  if (values.confirmPassword === "") push(errors, "confirmPassword", MESSAGES.required);
  else if (values.confirmPassword !== values.password) push(errors, "confirmPassword", MESSAGES.passwordMismatch);
  return errors;
}

export function validateMonthName(name: string): FieldErrors {
  const errors: FieldErrors = {};
  validateTextField(errors, "name", name, 50);
  return errors;
}

export function validateAccountName(name: string): FieldErrors {
  const errors: FieldErrors = {};
  validateTextField(errors, "name", name, 100);
  return errors;
}

function validateAmount(errors: FieldErrors, field: string, value: string): void {
  const raw = value.trim();
  if (raw === "") {
    push(errors, field, MESSAGES.required);
    return;
  }
  if (!NUMERIC_PATTERN.test(raw)) {
    push(errors, field, MESSAGES.amountFinite);
    return;
  }
  const decimals = (raw.split(".")[1] ?? "").length;
  if (decimals > 2) {
    // validate_currency_precision raises StopValidation: range is not checked.
    push(errors, field, MESSAGES.amountPrecision);
    return;
  }
  const cents = parseAmount(raw) ?? 0;
  if (cents < AMOUNT_RANGE_MIN_CENTS || cents > AMOUNT_RANGE_MAX_CENTS) {
    push(errors, field, MESSAGES.amountRange);
  }
}

function validateOptionalText(errors: FieldErrors, field: string, value: string, maxLength: number): void {
  const trimmed = value.trim();
  if (trimmed !== "" && trimmed.length > maxLength) {
    push(errors, field, `Field must be at most ${maxLength} characters long.`);
  }
}

function isValidIsoDate(value: string): boolean {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(value);
  if (!match) return false;
  const year = Number(match[1]);
  const month = Number(match[2]);
  const day = Number(match[3]);
  const date = new Date(year, month - 1, day);
  return (
    date.getFullYear() === year && date.getMonth() === month - 1 && date.getDate() === day
  );
}

/** Bill add/edit validation; sourceAccountId enables the transfer rules. */
export function validateBill(fields: BillFields, sourceAccountId: number | null): FieldErrors {
  const errors: FieldErrors = {};
  validateTextField(errors, "name", fields.name, 100);
  validateAmount(errors, "amount", fields.amount);
  const dueDate = fields.dueDate.trim();
  if (dueDate !== "" && !isValidIsoDate(dueDate)) push(errors, "dueDate", MESSAGES.invalidDate);
  validateOptionalText(errors, "category", fields.category, 50);
  validateOptionalText(errors, "owner", fields.owner, 50);
  if (fields.transfer) {
    if (fields.destinationAccountId === 0) push(errors, "destinationAccountId", MESSAGES.destinationRequired);
    else if (sourceAccountId !== null && fields.destinationAccountId === sourceAccountId) {
      push(errors, "destinationAccountId", MESSAGES.destinationSame);
    }
  }
  return errors;
}

export function validateIncome(fields: IncomeFields): FieldErrors {
  const errors: FieldErrors = {};
  validateTextField(errors, "name", fields.name, 100);
  validateAmount(errors, "amount", fields.amount);
  validateOptionalText(errors, "contributor", fields.contributor, 50);
  return errors;
}
