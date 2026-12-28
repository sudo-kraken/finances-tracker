import { useState, type FormEvent } from "react";
import type { Account, Bill, BillFields } from "../../api/types";
import { fieldHasErrors, validateBill } from "../../lib/validation";
import Modal from "../Modal";
import FieldErrorList, { controlClass, selectClass } from "../FieldErrorList";
import { useModalSubmit } from "./useModalSubmit";

const NO_TRANSFER = 0;

function fieldsFromBill(
  bill: Bill,
  linkedIncomeAccountId: number | null,
): BillFields {
  // Same initial values the template gave bill_edit_forms: transfer is on when
  // either the transfer link or the linked income exists; destination falls
  // back to the linked income's account.
  const transfer = Boolean(bill.transferAccountId !== null || bill.linkedIncomeId !== null);
  const destinationAccountId = bill.transferAccountId ?? linkedIncomeAccountId ?? NO_TRANSFER;
  return {
    name: bill.name,
    owner: bill.owner ?? "",
    amount: bill.amount,
    dueDate: bill.dueDate ?? "",
    category: bill.category ?? "",
    isPaid: bill.isPaid,
    transfer,
    destinationAccountId,
  };
}

export function emptyBillFields(): BillFields {
  return {
    name: "",
    owner: "",
    amount: "",
    dueDate: "",
    category: "",
    isPaid: false,
    transfer: false,
    destinationAccountId: NO_TRANSFER,
  };
}

/**
 * Add/Edit bill modal (AddBillModal / EditBillModal in month_details.html).
 * Fields: Name, Owner, Amount, "Due Date (YYYY-MM-DD)", Category,
 * "Mark as Paid?", "Is Transfer?", "Destination Account".
 */
export default function BillModal({
  title,
  submitLabel,
  accounts,
  sourceAccountId,
  initial,
  onSubmit,
  onClose,
}: {
  title: string;
  submitLabel: string;
  /** All accounts in the month; feeds the destination select. */
  accounts: Account[];
  /** The account the bill belongs to (null disables the "same account" check). */
  sourceAccountId: number | null;
  initial?: BillFields;
  /** Called with validated, trimmed fields. Throws ApiError on failure. */
  onSubmit: (fields: BillFields) => Promise<void>;
  onClose: () => void;
}) {
  const { errors, submitting, submit } = useModalSubmit();
  const [fields, setFields] = useState<BillFields>(initial ?? emptyBillFields());

  const update = (patch: Partial<BillFields>): void => {
    setFields((previous) => ({ ...previous, ...patch }));
  };

  const handleSubmit = async (event: FormEvent<HTMLFormElement>): Promise<void> => {
    event.preventDefault();
    const validation = validateBill(fields, sourceAccountId);
    await submit(validation, () => onSubmit(fields));
  };

  return (
    <Modal title={title} onClose={onClose}>
      <form noValidate onSubmit={(event) => void handleSubmit(event)}>
        <div className="mb-3">
          <label className="form-label" htmlFor="bill-name">
            Bill Name
          </label>
          <input
            type="text"
            className={controlClass(errors.name)}
            id="bill-name"
            aria-describedby="bill-name-errors"
            aria-invalid={fieldHasErrors(errors.name) ? "true" : "false"}
            value={fields.name}
            onChange={(event) => update({ name: event.target.value })}
          />
          <FieldErrorList id="bill-name-errors" errors={errors.name} />
        </div>
        <div className="mb-3">
          <label className="form-label" htmlFor="bill-owner">
            Owner
          </label>
          <input
            type="text"
            className={controlClass(errors.owner)}
            id="bill-owner"
            aria-describedby="bill-owner-errors"
            aria-invalid={fieldHasErrors(errors.owner) ? "true" : "false"}
            value={fields.owner}
            onChange={(event) => update({ owner: event.target.value })}
          />
          <FieldErrorList id="bill-owner-errors" errors={errors.owner} />
        </div>
        <div className="mb-3">
          <label className="form-label" htmlFor="bill-amount">
            Amount
          </label>
          <input
            type="text"
            inputMode="decimal"
            className={controlClass(errors.amount)}
            id="bill-amount"
            aria-describedby="bill-amount-errors"
            aria-invalid={fieldHasErrors(errors.amount) ? "true" : "false"}
            value={fields.amount}
            onChange={(event) => update({ amount: event.target.value })}
          />
          <FieldErrorList id="bill-amount-errors" errors={errors.amount} />
        </div>
        <div className="mb-3">
          <label className="form-label" htmlFor="bill-due-date">
            Due Date (YYYY-MM-DD)
          </label>
          <input
            type="text"
            className={controlClass(errors.dueDate)}
            id="bill-due-date"
            aria-describedby="bill-due-date-errors"
            aria-invalid={fieldHasErrors(errors.dueDate) ? "true" : "false"}
            value={fields.dueDate}
            onChange={(event) => update({ dueDate: event.target.value })}
          />
          <FieldErrorList id="bill-due-date-errors" errors={errors.dueDate} />
        </div>
        <div className="mb-3">
          <label className="form-label" htmlFor="bill-category">
            Category
          </label>
          <input
            type="text"
            className={controlClass(errors.category)}
            id="bill-category"
            aria-describedby="bill-category-errors"
            aria-invalid={fieldHasErrors(errors.category) ? "true" : "false"}
            value={fields.category}
            onChange={(event) => update({ category: event.target.value })}
          />
          <FieldErrorList id="bill-category-errors" errors={errors.category} />
        </div>
        <div className="form-check mb-3">
          <input
            type="checkbox"
            className="form-check-input"
            id="bill-is-paid"
            checked={fields.isPaid}
            onChange={(event) => update({ isPaid: event.target.checked })}
          />
          <label className="form-check-label" htmlFor="bill-is-paid">
            Mark as Paid?
          </label>
        </div>
        <div className="form-check mb-3">
          <input
            type="checkbox"
            className="form-check-input"
            id="bill-transfer"
            checked={fields.transfer}
            onChange={(event) => update({ transfer: event.target.checked })}
          />
          <label className="form-check-label" htmlFor="bill-transfer">
            Is Transfer?
          </label>
        </div>
        <div className="mb-3">
          <label className="form-label" htmlFor="bill-destination">
            Destination Account
          </label>
          <select
            className={selectClass(errors.destinationAccountId)}
            id="bill-destination"
            aria-describedby="bill-destination-errors"
            aria-invalid={fieldHasErrors(errors.destinationAccountId) ? "true" : "false"}
            value={String(fields.destinationAccountId)}
            onChange={(event) => update({ destinationAccountId: Number(event.target.value) })}
          >
            <option value={String(NO_TRANSFER)}>-- No Transfer --</option>
            {accounts.map((account) => (
              <option key={account.id} value={String(account.id)}>
                {account.name}
              </option>
            ))}
          </select>
          <FieldErrorList id="bill-destination-errors" errors={errors.destinationAccountId} />
        </div>
        <div className="modal-footer px-0 pb-0">
          <button type="button" className="btn btn-secondary btn-sm" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary btn-sm" disabled={submitting}>
            {submitLabel}
          </button>
        </div>
      </form>
    </Modal>
  );
}

export { fieldsFromBill };
