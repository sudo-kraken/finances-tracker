import { useState, type FormEvent } from "react";
import { apiErrorMessage } from "../../lib/errors";
import { fieldHasErrors, validateAccountName } from "../../lib/validation";
import Modal from "../Modal";
import FieldErrorList, { controlClass } from "../FieldErrorList";
import { useToast } from "../../toast";
import { useModalSubmit } from "./useModalSubmit";

/**
 * Edit account modal with the danger zone from month_details.html
 * ("Delete account" + confirm "Delete this account and all of its entries?").
 */
export default function AccountModal({
  title,
  initialName,
  onSubmit,
  onDelete,
  onClose,
}: {
  title: string;
  initialName: string;
  onSubmit: (name: string) => Promise<void>;
  onDelete: () => Promise<void>;
  onClose: () => void;
}) {
  const { notify } = useToast();
  const { errors, submitting, submit } = useModalSubmit();
  const [deleting, setDeleting] = useState(false);
  const [name, setName] = useState(initialName);

  const handleSubmit = async (event: FormEvent<HTMLFormElement>): Promise<void> => {
    event.preventDefault();
    await submit(validateAccountName(name), () => onSubmit(name.trim()));
  };

  const handleDelete = async (): Promise<void> => {
    if (!window.confirm("Delete this account and all of its entries?")) return;
    setDeleting(true);
    try {
      await onDelete();
    } catch (error) {
      notify(apiErrorMessage(error, "The account could not be deleted."), "error");
    } finally {
      setDeleting(false);
    }
  };

  return (
    <Modal title={title} onClose={onClose}>
      <form noValidate onSubmit={(event) => void handleSubmit(event)}>
        <div className="mb-3">
          <label className="form-label" htmlFor="edit-account-name">
            Account Name
          </label>
          <input
            type="text"
            className={controlClass(errors.name)}
            id="edit-account-name"
            aria-describedby="edit-account-name-errors"
            aria-invalid={fieldHasErrors(errors.name) ? "true" : "false"}
            value={name}
            onChange={(event) => setName(event.target.value)}
          />
          <FieldErrorList id="edit-account-name-errors" errors={errors.name} />
        </div>
        <div className="modal-footer px-0">
          <button type="button" className="btn btn-secondary btn-sm" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary btn-sm" disabled={submitting}>
            Save changes
          </button>
        </div>
      </form>
      <div className="danger-zone">
        <div>
          <strong>Delete account</strong>
          <p className="mb-0">This also deletes every bill and income in it.</p>
        </div>
        <button type="button" className="btn btn-danger btn-sm" disabled={deleting} onClick={() => void handleDelete()}>
          Delete
        </button>
      </div>
    </Modal>
  );
}
