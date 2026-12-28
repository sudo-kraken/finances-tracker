import type { Bill } from "../../api/types";
import { formatDueDate, formatGBP } from "../../lib/money";

/** Bills table from month_details.html (columns, badges, totals row). */
export default function BillsTable({
  bills,
  totalBills,
  onEditBill,
  onDeleteBill,
}: {
  bills: Bill[];
  totalBills: string;
  onEditBill: (bill: Bill) => void;
  onDeleteBill: (bill: Bill) => void;
}) {
  return (
    <div className="table-responsive account-table-wrap">
      <table className="table table-sm table-bordered align-middle">
        <thead>
          <tr>
            <th scope="col">Name</th>
            <th scope="col">Owner</th>
            <th scope="col">Due</th>
            <th scope="col">Category</th>
            <th scope="col">Amount</th>
            <th scope="col">Actions</th>
          </tr>
        </thead>
        <tbody>
          {bills.map((bill) => (
            <tr key={bill.id} className={bill.isPaid ? "bill-paid-row" : undefined}>
              <td>
                <span className="item-name">{bill.name}</span>
                <span className={`status-badge ${bill.isPaid ? "status-paid" : "status-unpaid"}`}>
                  {bill.isPaid ? (
                    <>
                      <i className="fa-solid fa-check" aria-hidden="true"></i> Paid
                    </>
                  ) : (
                    "Unpaid"
                  )}
                </span>
                {bill.transferAccountName ? (
                  <span
                    className="status-badge status-transfer"
                    title={`Transfer to ${bill.transferAccountName}`}
                  >
                    <i className="fa-solid fa-arrow-right-arrow-left" aria-hidden="true"></i>
                    Transfer to {bill.transferAccountName}
                  </span>
                ) : null}
              </td>
              <td>{bill.owner || "--"}</td>
              <td>{bill.dueDate ? formatDueDate(bill.dueDate) : "--"}</td>
              <td>{bill.category || "--"}</td>
              <td className="text-nowrap">{formatGBP(bill.amount)}</td>
              <td>
                <div className="table-actions">
                  <button type="button" className="btn btn-primary btn-sm" onClick={() => onEditBill(bill)}>
                    Edit
                  </button>
                  <button type="button" className="btn btn-danger btn-sm" onClick={() => onDeleteBill(bill)}>
                    Delete
                  </button>
                </div>
              </td>
            </tr>
          ))}
          {bills.length === 0 ? (
            <tr>
              <td colSpan={6} className="table-empty">
                No bills added yet.
              </td>
            </tr>
          ) : null}
          <tr className="total-row">
            <th scope="row" colSpan={4}>
              Total bills
            </th>
            <td colSpan={2}>
              <strong>{formatGBP(totalBills)}</strong>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  );
}
