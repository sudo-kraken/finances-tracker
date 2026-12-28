import { useCallback, useState } from "react";
import type { FieldErrors } from "../../api/types";
import { apiErrorMessage, fieldErrorsOf } from "../../lib/errors";
import { hasErrors } from "../../lib/validation";
import { useToast } from "../../toast";

/**
 * Shared submit behaviour for the entry modals: client validation first, then
 * the request; server field errors replace the inline ones, other errors are
 * toasted (mirroring the flashed "Label: message" wording server-side).
 */
export function useModalSubmit(): {
  errors: FieldErrors;
  submitting: boolean;
  submit: (validation: FieldErrors, action: () => Promise<void>) => Promise<void>;
} {
  const { notify } = useToast();
  const [errors, setErrors] = useState<FieldErrors>({});
  const [submitting, setSubmitting] = useState(false);

  const submit = useCallback(
    async (validation: FieldErrors, action: () => Promise<void>) => {
      if (hasErrors(validation)) {
        setErrors(validation);
        return;
      }
      setErrors({});
      setSubmitting(true);
      try {
        await action();
      } catch (error) {
        const serverErrors = fieldErrorsOf(error);
        if (hasErrors(serverErrors)) setErrors(serverErrors);
        else notify(apiErrorMessage(error, "The request failed. Please try again."), "error");
      } finally {
        setSubmitting(false);
      }
    },
    [notify],
  );

  return { errors, submitting, submit };
}
