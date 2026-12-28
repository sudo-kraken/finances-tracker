import type { Income } from "../../api/types";
import { formatGBP } from "../../lib/money";

/** Income table from month_details.html (columns, totals row). */
export default function IncomesTable({
  incomes,
  totalIncomes,
  onEditIncome,
  onDeleteIncome,
}: {
  incomes: Income[];
  totalIncomes: string;
  onEditIncome: (income: Income) => void;
  onDeleteIncome: (income: Income) => void;
}) {
  return (
    <div className="table-responsive account-table-wrap">
      <table className="table table-sm table-bordered align-middle income-table">
        <thead>
          <tr>
            <th scope="col">Name</th>
            <th scope="col">Contributor</th>
            <th scope="col">Amount</th>
            <th scope="col">Actions</th>
          </tr>
        </thead>
        <tbody>
          {incomes.map((income) => (
            <tr key={income.id}>
              <td>{income.name}</td>
              <td>{income.contributor || "--"}</td>
              <td className="text-nowrap">{formatGBP(income.amount)}</td>
              <td>
                <div className="table-actions">
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    onClick={() => onEditIncome(income)}
                  >
                    Edit
                  </button>
                  <button type="button" className="btn btn-danger btn-sm" onClick={() => onDeleteIncome(income)}>
                    Delete
                  </button>
                </div>
              </td>
            </tr>
          ))}
          {incomes.length === 0 ? (
            <tr>
              <td colSpan={4} className="table-empty">
                No income added yet.
              </td>
            </tr>
          ) : null}
          <tr className="total-row">
            <th scope="row" colSpan={2}>
              Total income
            </th>
            <td colSpan={2}>
              <strong>{formatGBP(totalIncomes)}</strong>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  );
}
