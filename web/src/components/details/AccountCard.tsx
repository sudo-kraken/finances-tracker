import { useState } from "react";
import type { Account, Bill, Income } from "../../api/types";
import type { CardGeometry } from "../../lib/canvas";
import { formatGBP, isNegative } from "../../lib/money";
import BillsTable from "./BillsTable";
import IncomesTable from "./IncomesTable";

/**
 * One absolutely-positioned account card, mirroring the <article> markup in
 * month_details.html. The parent (MonthDetails) supplies the geometry and
 * owns the drag/resize wiring; this component owns the collapsible controls
 * toggle, exactly like the template's aria-expanded button.
 */
export default function AccountCard({
  account,
  geometry,
  onEditAccount,
  onAddBill,
  onAddIncome,
  onEditBill,
  onDeleteBill,
  onEditIncome,
  onDeleteIncome,
}: {
  account: Account;
  geometry: CardGeometry;
  onEditAccount: () => void;
  onAddBill: () => void;
  onAddIncome: () => void;
  onEditBill: (bill: Bill) => void;
  onDeleteBill: (bill: Bill) => void;
  onEditIncome: (income: Income) => void;
  onDeleteIncome: (income: Income) => void;
}) {
  const [controlsOpen, setControlsOpen] = useState(false);
  const remainderNegative = isNegative(account.remainder);

  return (
    <article
      id={`account-${account.id}`}
      className="account-card card form-card"
      data-account-id={account.id}
      data-x={geometry.x}
      data-y={geometry.y}
      data-layout-x={geometry.layoutX}
      data-layout-y={geometry.layoutY}
      data-layout-width={geometry.layoutWidth}
      data-layout-height={geometry.layoutHeight}
      style={{
        width: geometry.width,
        height: geometry.height,
        transform: `translate(${geometry.x}px, ${geometry.y}px)`,
      }}
    >
      <div className="card-header account-card-header">
        <span className="account-drag-handle" title="Drag to move this account" aria-hidden="true">
          <i className="fa-solid fa-grip-vertical"></i>
        </span>
        <button
          type="button"
          className="account-controls-toggle"
          aria-expanded={controlsOpen}
          aria-controls={`controls-${account.id}`}
          onClick={() => setControlsOpen((previous) => !previous)}
        >
          <span>{account.name}</span>
          <i className="fa-solid fa-chevron-down account-toggle-icon" aria-hidden="true"></i>
        </button>
      </div>

      <div id={`controls-${account.id}`} className="account-controls" hidden={!controlsOpen}>
        <button type="button" className="btn btn-primary btn-sm" onClick={onEditAccount}>
          Edit account
        </button>
      </div>

      <div className="card-body account-card-body">
        <section aria-labelledby={`bills-heading-${account.id}`}>
          <div className="section-heading">
            <h3 className="h5 mb-0" id={`bills-heading-${account.id}`}>
              Bills
            </h3>
            <span className="section-total">{formatGBP(account.totalBills)}</span>
          </div>
          <BillsTable
            bills={account.bills}
            totalBills={account.totalBills}
            onEditBill={onEditBill}
            onDeleteBill={(bill) => {
              if (window.confirm("Delete this bill?")) onDeleteBill(bill);
            }}
          />
        </section>

        <section aria-labelledby={`incomes-heading-${account.id}`}>
          <div className="section-heading">
            <h3 className="h5 mb-0" id={`incomes-heading-${account.id}`}>
              Income
            </h3>
            <span className="section-total">{formatGBP(account.totalIncomes)}</span>
          </div>
          <IncomesTable
            incomes={account.incomes}
            totalIncomes={account.totalIncomes}
            onEditIncome={onEditIncome}
            onDeleteIncome={(income) => {
              if (window.confirm("Delete this income?")) onDeleteIncome(income);
            }}
          />
        </section>

        <div className="remainder-panel">
          <span>Remaining</span>
          <strong className={remainderNegative ? "amount-negative" : "amount-positive"}>
            {formatGBP(account.remainder)}
          </strong>
        </div>

        <div className="account-primary-actions" role="group" aria-label={`Add an item to ${account.name}`}>
          <button type="button" className="btn btn-secondary btn-sm" onClick={onAddBill}>
            Add Bill
          </button>
          <button type="button" className="btn btn-success btn-sm" onClick={onAddIncome}>
            Add Income
          </button>
        </div>
      </div>
    </article>
  );
}
