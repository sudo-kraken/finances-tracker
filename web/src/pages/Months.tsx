import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { createMonth, deleteMonth, duplicateMonth, getMonths, renameMonth } from "../api/client";
import type { FieldErrors, MonthSummary } from "../api/types";
import { apiErrorMessage, fieldErrorsOf } from "../lib/errors";
import { fieldHasErrors, hasErrors, validateMonthName } from "../lib/validation";
import { usePageTitle } from "../lib/usePageTitle";
import FieldErrorList, { controlClass } from "../components/FieldErrorList";
import MonthNameModal from "../components/details/MonthNameModal";
import { useToast } from "../toast";

/** Mirror of app/templates/months.html. */
export default function Months() {
  const { notify } = useToast();
  const [months, setMonths] = useState<MonthSummary[] | null>(null);
  const [name, setName] = useState("");
  const [errors, setErrors] = useState<FieldErrors>({});
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<MonthSummary | null>(null);
  usePageTitle("Months - Finance Tracker");

  const refresh = useCallback(async (): Promise<void> => {
    try {
      setMonths(await getMonths());
    } catch (error) {
      notify(apiErrorMessage(error, "Could not load months."), "error");
    }
  }, [notify]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const handleCreate = async (event: FormEvent<HTMLFormElement>): Promise<void> => {
    event.preventDefault();
    const validation = validateMonthName(name);
    if (hasErrors(validation)) {
      setErrors(validation);
      return;
    }
    setErrors({});
    setCreating(true);
    try {
      await createMonth(name.trim());
      notify("Month created.", "success");
      setName("");
      await refresh();
    } catch (error) {
      const serverErrors = fieldErrorsOf(error);
      if (hasErrors(serverErrors)) setErrors(serverErrors);
      else notify(apiErrorMessage(error, "The month could not be created."), "error");
    } finally {
      setCreating(false);
    }
  };

  const handleDuplicate = async (month: MonthSummary): Promise<void> => {
    try {
      await duplicateMonth(month.id);
      notify("Month duplicated successfully.", "success");
      await refresh();
    } catch (error) {
      notify(apiErrorMessage(error, "The month could not be duplicated."), "error");
    }
  };

  const handleDelete = async (month: MonthSummary): Promise<void> => {
    if (!window.confirm("Are you sure you want to delete this month?")) return;
    try {
      await deleteMonth(month.id);
      notify("Month deleted.", "success");
      await refresh();
    } catch (error) {
      notify(apiErrorMessage(error, "The month could not be deleted."), "error");
    }
  };

  const list = months ?? [];

  return (
    <div className="page-shell">
      <h1 className="h2 mb-4 text-center">Months</h1>

      <div className="form-card centered-panel mb-4">
        <form className="centered-form" noValidate onSubmit={(event) => void handleCreate(event)}>
          <div className="mb-3">
            <label className="form-label" htmlFor="create-month-name">
              Month Name
            </label>
            <input
              type="text"
              className={controlClass(errors.name)}
              id="create-month-name"
              placeholder="e.g. February 2025"
              aria-describedby="create-month-name-errors"
              aria-invalid={fieldHasErrors(errors.name) ? "true" : "false"}
              value={name}
              onChange={(event) => setName(event.target.value)}
            />
            <FieldErrorList id="create-month-name-errors" errors={errors.name} />
          </div>
          <button type="submit" className="btn btn-primary" disabled={creating}>
            Create Month
          </button>
        </form>
      </div>

      <div className="card form-card centered-panel">
        <ul className="list-group">
          {months === null ? (
            <li className="list-group-item empty-state">Loading months...</li>
          ) : list.length === 0 ? (
            <li className="list-group-item empty-state">No months created yet.</li>
          ) : (
            list.map((month) => (
              <li className="list-group-item month-list-item" key={month.id}>
                <Link className="btn btn-info btn-sm month-link" to={`/months/${month.id}`}>
                  {month.name}
                </Link>
                <div className="month-actions" aria-label={`Actions for ${month.name}`}>
                  <button
                    type="button"
                    className="btn btn-dark btn-sm"
                    onClick={() => void handleDuplicate(month)}
                  >
                    Duplicate
                  </button>
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => setEditing(month)}
                  >
                    Edit
                  </button>
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    onClick={() => void handleDelete(month)}
                  >
                    Delete
                  </button>
                </div>
              </li>
            ))
          )}
        </ul>
      </div>

      {editing ? (
        <MonthNameModal
          title={`Edit Month: ${editing.name}`}
          initialName={editing.name}
          onClose={() => setEditing(null)}
          onSubmit={async (newName) => {
            await renameMonth(editing.id, newName);
            notify("Month updated.", "success");
            setEditing(null);
            await refresh();
          }}
        />
      ) : null}
    </div>
  );
}
