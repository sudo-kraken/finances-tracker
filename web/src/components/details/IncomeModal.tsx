import { useState, type FormEvent } from "react";
import type { Income, IncomeFields } from "../../api/types";
import { fieldHasErrors, validateIncome } from "../../lib/validation";
import Modal from "../Modal";
import FieldErrorList, { controlClass } from "../FieldErrorList";
import { useModalSubmit } from "./useModalSubmit";

export function emptyIncomeFields(): IncomeFields {
  return { name: "", amount: "", contributor: "" };
}

export function fieldsFromIncome(income: Income): IncomeFields {
  return {
    name: income.name,
    amount: income.amount,
    contributor: income.contributor ?? "",
  };
}

/** Add/Edit income modal (AddIncomeModal / EditIncomeModal). */
export default function IncomeModal({
  title,
  submitLabel,
  submitClassName,
  initial,
  onSubmit,
  onClose,
}: {
  title: string;
  submitLabel: string;
  /** "btn-success btn-sm" for Add income, "btn-primary btn-sm" for edits. */
  submitClassName: string;
  initial?: IncomeFields;
  onSubmit: (fields: IncomeFields) => Promise<void>;
  onClose: () => void;
}) {
  const { errors, submitting, submit } = useModalSubmit();
  const [fields, setFields] = useState<IncomeFields>(initial ?? emptyIncomeFields());

  const update = (patch: Partial<IncomeFields>): void => {
    setFields((previous) => ({ ...previous, ...patch }));
  };

  const handleSubmit = async (event: FormEvent<HTMLFormElement>): Promise<void> => {
    event.preventDefault();
    await submit(validateIncome(fields), () => onSubmit(fields));
  };

  return (
    <Modal title={title} onClose={onClose}>
      <form noValidate onSubmit={(event) => void handleSubmit(event)}>
        <div className="mb-3">
          <label className="form-label" htmlFor="income-name">
            Income Name
          </label>
          <input
            type="text"
            className={controlClass(errors.name)}
            id="income-name"
            aria-describedby="income-name-errors"
            aria-invalid={fieldHasErrors(errors.name) ? "true" : "false"}
            value={fields.name}
            onChange={(event) => update({ name: event.target.value })}
          />
          <FieldErrorList id="income-name-errors" errors={errors.name} />
        </div>
        <div className="mb-3">
          <label className="form-label" htmlFor="income-contributor">
            Contributor
          </label>
          <input
            type="text"
            className={controlClass(errors.contributor)}
            id="income-contributor"
            aria-describedby="income-contributor-errors"
            aria-invalid={fieldHasErrors(errors.contributor) ? "true" : "false"}
            value={fields.contributor}
            onChange={(event) => update({ contributor: event.target.value })}
          />
          <FieldErrorList id="income-contributor-errors" errors={errors.contributor} />
        </div>
        <div className="mb-3">
          <label className="form-label" htmlFor="income-amount">
            Amount
          </label>
          <input
            type="text"
            inputMode="decimal"
            className={controlClass(errors.amount)}
            id="income-amount"
            aria-describedby="income-amount-errors"
            aria-invalid={fieldHasErrors(errors.amount) ? "true" : "false"}
            value={fields.amount}
            onChange={(event) => update({ amount: event.target.value })}
          />
          <FieldErrorList id="income-amount-errors" errors={errors.amount} />
        </div>
        <div className="modal-footer px-0 pb-0">
          <button type="button" className="btn btn-secondary btn-sm" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className={submitClassName} disabled={submitting}>
            {submitLabel}
          </button>
        </div>
      </form>
    </Modal>
  );
}
