/**
 * Inline field errors, mirroring the `field_errors` macro in
 * app/templates/_form_helpers.html (invalid-feedback + d-block + role=alert).
 */
export default function FieldErrorList({ id, errors }: { id: string; errors?: string[] }) {
  const shown = errors !== undefined && errors.length > 0;
  return (
    <div
      id={id}
      className={`invalid-feedback${shown ? " d-block" : ""}`}
      role={shown ? "alert" : undefined}
      hidden={!shown}
    >
      {shown ? errors.map((error) => <span key={error} className="d-block">{error}</span>) : null}
    </div>
  );
}

/** Input class helper matching `"form-control" ~ (" is-invalid" if errors else "")`. */
export function controlClass(errors?: string[]): string {
  return `form-control${errors !== undefined && errors.length > 0 ? " is-invalid" : ""}`;
}

export function selectClass(errors?: string[]): string {
  return `form-select${errors !== undefined && errors.length > 0 ? " is-invalid" : ""}`;
}
