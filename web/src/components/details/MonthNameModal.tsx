import { useState, type FormEvent } from "react";
import type { FieldErrors } from "../../api/types";
import { apiErrorMessage, fieldErrorsOf } from "../../lib/errors";
import { fieldHasErrors, hasErrors, validateMonthName } from "../../lib/validation";
import Modal from "../Modal";
import FieldErrorList, { controlClass } from "../FieldErrorList";
import { useToast } from "../../toast";

/**
 * Rename/edit month modal, shared by the months list ("Edit Month: ...") and
 * the details page ("Rename ..."). Label, validation and footer match the
 * templates.
 */
export default function MonthNameModal({
  title,
  initialName,
  onSubmit,
  onClose,
}: {
  title: string;
  initialName: string;
  onSubmit: (name: string) => Promise<void>;
  onClose: () => void;
}) {
  const { notify } = useToast();
  const [name, setName] = useState(initialName);
  const [errors, setErrors] = useState<FieldErrors>({});
  const [submitting, setSubmitting] = useState(false);

  const handleSubmit = async (event: FormEvent<HTMLFormElement>): Promise<void> => {
    event.preventDefault();
    const validation = validateMonthName(name);
    if (hasErrors(validation)) {
      setErrors(validation);
      return;
    }
    setErrors({});
    setSubmitting(true);
    try {
      await onSubmit(name.trim());
    } catch (error) {
      const serverErrors = fieldErrorsOf(error);
      if (hasErrors(serverErrors)) setErrors(serverErrors);
      else notify(apiErrorMessage(error, "The month could not be saved."), "error");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal title={title} onClose={onClose}>
      <form noValidate onSubmit={(event) => void handleSubmit(event)}>
        <div className="mb-3">
          <label className="form-label" htmlFor="edit-month-name">
            Month Name
          </label>
          <input
            type="text"
            className={controlClass(errors.name)}
            id="edit-month-name"
            aria-describedby="edit-month-name-errors"
            aria-invalid={fieldHasErrors(errors.name) ? "true" : "false"}
            value={name}
            onChange={(event) => setName(event.target.value)}
          />
          <FieldErrorList id="edit-month-name-errors" errors={errors.name} />
        </div>
        <div className="modal-footer px-0 pb-0">
          <button type="button" className="btn btn-secondary" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary" disabled={submitting}>
            Save
          </button>
        </div>
      </form>
    </Modal>
  );
}
