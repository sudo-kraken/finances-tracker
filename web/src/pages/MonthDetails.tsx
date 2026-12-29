import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type FormEvent,
} from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import interact from "interactjs";
import {
  createAccount,
  createBill,
  createIncome,
  deleteAccount,
  deleteBill,
  deleteIncome,
  deleteMonth,
  duplicateMonth,
  editBill,
  editIncome,
  getMonth,
  renameAccount,
  renameMonth,
  updateAccountPosition,
} from "../api/client";
import type { BillFields, IncomeFields, MonthDetail } from "../api/types";
import { announce } from "../lib/announce";
import {
  DESKTOP_QUERY,
  GAP,
  MAX_CARD_HEIGHT,
  MAX_LAYOUT_WIDTH,
  MIN_CARD_HEIGHT,
  MIN_CARD_WIDTH,
  clamp,
  findOpenPosition,
  numberValue,
  overlaps,
  type CardGeometry,
  type Rect,
} from "../lib/canvas";
import { apiErrorMessage, fieldErrorsOf } from "../lib/errors";
import { hasErrors, validateAccountName, fieldHasErrors } from "../lib/validation";
import { usePageTitle } from "../lib/usePageTitle";
import AccountCard from "../components/details/AccountCard";
import AccountModal from "../components/details/AccountModal";
import BillModal, { fieldsFromBill } from "../components/details/BillModal";
import IncomeModal, { fieldsFromIncome } from "../components/details/IncomeModal";
import MonthNameModal from "../components/details/MonthNameModal";
import FieldErrorList, { controlClass } from "../components/FieldErrorList";
import { useToast } from "../toast";

type ModalState =
  | { kind: "renameMonth" }
  | { kind: "addBill"; accountId: number }
  | { kind: "addIncome"; accountId: number }
  | { kind: "editBill"; accountId: number; billId: number }
  | { kind: "editIncome"; accountId: number; incomeId: number }
  | { kind: "editAccount"; accountId: number };

/** Convert form fields into the API payload (empty optionals become null). */
function toBillPayload(fields: BillFields) {
  return {
    name: fields.name.trim(),
    amount: fields.amount.trim(),
    dueDate: fields.dueDate.trim() === "" ? null : fields.dueDate.trim(),
    category: fields.category.trim() === "" ? null : fields.category.trim(),
    owner: fields.owner.trim() === "" ? null : fields.owner.trim(),
    isPaid: fields.isPaid,
    transfer: fields.transfer,
    destinationAccountId:
      fields.transfer && fields.destinationAccountId !== 0 ? fields.destinationAccountId : null,
  };
}

function toIncomePayload(fields: IncomeFields) {
  return {
    name: fields.name.trim(),
    amount: fields.amount.trim(),
    contributor: fields.contributor.trim() === "" ? null : fields.contributor.trim(),
  };
}

/** Mirror of app/templates/month_details.html including its drag/resize script. */
export default function MonthDetails() {
  const { id } = useParams();
  const navigate = useNavigate();
  const { notify } = useToast();
  const monthId = Number.parseInt(id ?? "", 10);

  const [month, setMonth] = useState<MonthDetail | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [modal, setModal] = useState<ModalState | null>(null);
  const [accountName, setAccountName] = useState("");
  const [accountNameErrors, setAccountNameErrors] = useState<string[] | undefined>(undefined);
  const [creatingAccount, setCreatingAccount] = useState(false);

  // Card geometry: base values come from the server payload; overrides keep
  // the committed positions from drag/resize/normalization between reloads.
  const [overrides, setOverrides] = useState<Record<number, CardGeometry>>({});
  const overridesRef = useRef<Record<number, CardGeometry>>({});
  const canvasRef = useRef<HTMLElement | null>(null);

  usePageTitle(month ? `Month: ${month.name}` : "Finance Tracker");

  const commitGeometry = useCallback((accountId: number, geometry: CardGeometry) => {
    overridesRef.current = { ...overridesRef.current, [accountId]: geometry };
    setOverrides(overridesRef.current);
  }, []);

  const refresh = useCallback(async (): Promise<void> => {
    try {
      const next = await getMonth(monthId);
      overridesRef.current = {};
      setOverrides({});
      setMonth(next);
      setLoadError(null);
    } catch (error) {
      setLoadError(apiErrorMessage(error, "The month could not be loaded."));
    }
  }, [monthId]);

  useEffect(() => {
    if (Number.isFinite(monthId)) void refresh();
    else setLoadError("Month not found.");
  }, [refresh, monthId]);

  // ------------------------------------------------------------------ canvas

  const getWorkspaceWidth = useCallback((): number => canvasRef.current?.clientWidth ?? 0, []);

  const applyGeometry = useCallback(
    (card: HTMLElement, x: number, y: number, width: number, height: number) => {
      card.dataset.x = String(Math.round(x));
      card.dataset.y = String(Math.round(y));
      card.style.transform = `translate(${Math.round(x)}px, ${Math.round(y)}px)`;
      card.style.width = `${Math.round(width)}px`;
      card.style.height = `${Math.round(height)}px`;
    },
    [],
  );

  const resizeCanvasToContents = useCallback(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const desktop = window.matchMedia(DESKTOP_QUERY);
    if (!desktop.matches) {
      canvas.style.removeProperty("height");
      return;
    }
    let bottom = 0;
    canvas.querySelectorAll<HTMLElement>(".account-card").forEach((card) => {
      bottom = Math.max(bottom, numberValue(card.dataset.y) + card.offsetHeight);
    });
    canvas.style.height = `${Math.max(720, Math.ceil(bottom + GAP))}px`;
  }, []);

  const persistCard = useCallback(
    async (card: HTMLElement) => {
      const accountId = Number(card.dataset.accountId);
      if (!Number.isFinite(accountId) || accountId <= 0) return;

      const payload = {
        x: Math.round(numberValue(card.dataset.x)),
        y: Math.round(numberValue(card.dataset.y)),
        width: Math.round(card.offsetWidth),
        height: Math.round(card.offsetHeight),
      };

      try {
        await updateAccountPosition(accountId, payload);
        card.dataset.layoutX = String(payload.x);
        card.dataset.layoutY = String(payload.y);
        card.dataset.layoutWidth = String(payload.width);
        card.dataset.layoutHeight = String(payload.height);
        card.classList.remove("layout-save-error");
        commitGeometry(accountId, {
          x: payload.x,
          y: payload.y,
          width: payload.width,
          height: payload.height,
          layoutX: payload.x,
          layoutY: payload.y,
          layoutWidth: payload.width,
          layoutHeight: payload.height,
        });
      } catch (error) {
        card.classList.add("layout-save-error");
        announce(
          `${card.querySelector<HTMLElement>(".account-controls-toggle")?.innerText ?? "Account"} position was not saved.`,
        );
        console.error(error);
      }
    },
    [commitGeometry],
  );

  /**
   * Load-time layout: render every card exactly as saved. The canvas scrolls,
   * so a layout arranged on a wider window stays intact on a narrower one —
   * clamping or resizing cards to fit the viewport rewrote the arrangement on
   * every load and made saved positions appear to reset. The only
   * intervention is for cards that genuinely overlap (possible through manual
   * drags): the later card is relocated into free space and that relocation
   * is persisted, so the rendered layout and the stored one never diverge.
   */
  const normalizeDesktopLayout = useCallback(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const desktop = window.matchMedia(DESKTOP_QUERY);
    if (!desktop.matches) {
      resizeCanvasToContents();
      return;
    }

    const cards = Array.from(canvas.querySelectorAll<HTMLElement>(".account-card"));
    if (cards.length === 0) return;

    const canvasWidth = getWorkspaceWidth();
    const placed: Rect[] = [];

    cards.forEach((card) => {
      const saved = {
        x: numberValue(card.dataset.layoutX),
        y: numberValue(card.dataset.layoutY),
        width: numberValue(card.dataset.layoutWidth, MIN_CARD_WIDTH),
        height: numberValue(card.dataset.layoutHeight, MIN_CARD_HEIGHT),
      };
      const accountId = Number(card.dataset.accountId);

      // Render exactly what is stored.
      applyGeometry(card, saved.x, saved.y, saved.width, saved.height);

      const rendered: Rect = { x: saved.x, y: saved.y, width: saved.width, height: saved.height };
      if (placed.some((item) => overlaps(rendered, item, 0))) {
        // True overlap (two cards occupy the same space): relocate this card
        // visually into free space within the visible workspace. This is a
        // DISPLAY-ONLY adjustment (the original template behaved the same
        // way) — the normaliser never writes, so the stored layout can never
        // be rewritten by loading the page. The user fixes overlaps by
        // dragging, which persists through the normal drag path.
        const open = findOpenPosition(saved.width, saved.height, placed, canvasWidth);
        applyGeometry(card, open.x, open.y, saved.width, saved.height);
        rendered.x = open.x;
        rendered.y = open.y;
      }
      placed.push(rendered);

      if (Number.isFinite(accountId) && accountId > 0) {
        commitGeometry(accountId, {
          x: Math.round(rendered.x),
          y: Math.round(rendered.y),
          width: Math.round(rendered.width),
          height: Math.round(rendered.height),
          layoutX: saved.x,
          layoutY: saved.y,
          layoutWidth: saved.width,
          layoutHeight: saved.height,
        });
      }
    });

    resizeCanvasToContents();
    // persistCard is deliberately absent: the normaliser is display-only and
    // never writes, so loading a month can never rewrite the saved layout.
  }, [applyGeometry, commitGeometry, getWorkspaceWidth, resizeCanvasToContents]);

  // interact.js wiring: drag via grip handle with 50px snap + parent
  // restriction; resize right/bottom edges with 50px snapSize. Runs once per
  // canvas mount; card elements are matched dynamically by selector.
  const canvasReady = month !== null && loadError === null;
  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvasReady || !canvas) return;

    const desktop = window.matchMedia(DESKTOP_QUERY);

    const interaction = interact(".account-card")
      .draggable({
        enabled: desktop.matches,
        inertia: true,
        allowFrom: ".account-drag-handle",
        modifiers: [
          interact.modifiers.snap({
            targets: [interact.createSnapGrid({ x: 50, y: 50 })],
            range: 10,
          }),
        ],
        listeners: {
          move(event) {
            const target = event.target as HTMLElement;
            // Drag within the content extent (the visible workspace or the
            // rightmost card edge), not just the viewport: layouts arranged
            // on a wider window keep working on a narrower one.
            const contentWidth = Math.max(getWorkspaceWidth(), canvas.scrollWidth);
            const x = clamp(
              numberValue(target.dataset.x) + event.dx,
              0,
              contentWidth - target.offsetWidth,
            );
            const y = clamp(
              numberValue(target.dataset.y) + event.dy,
              0,
              canvas.clientHeight - target.offsetHeight,
            );
            target.dataset.x = String(x);
            target.dataset.y = String(y);
            target.style.transform = `translate(${x}px, ${y}px)`;
          },
          end(event) {
            void persistCard(event.target as HTMLElement);
            resizeCanvasToContents();
          },
        },
      })
      .resizable({
        enabled: desktop.matches,
        edges: { left: false, right: true, bottom: true, top: false },
        inertia: true,
        modifiers: [
          interact.modifiers.snapSize({
            targets: [interact.createSnapGrid({ x: 50, y: 50 })],
            range: 10,
          }),
          interact.modifiers.restrictSize({
            min: { width: MIN_CARD_WIDTH, height: MIN_CARD_HEIGHT },
          }),
        ],
        listeners: {
          move(event) {
            const target = event.target as HTMLElement;
            const x = numberValue(target.dataset.x);
            const y = numberValue(target.dataset.y);
            const width = clamp(event.rect.width, MIN_CARD_WIDTH, MAX_LAYOUT_WIDTH - x);
            const height = clamp(event.rect.height, MIN_CARD_HEIGHT, MAX_CARD_HEIGHT);
            applyGeometry(target, x, y, width, height);
            resizeCanvasToContents();
          },
          end(event) {
            void persistCard(event.target as HTMLElement);
          },
        },
      });

    const onDesktopChange = (event: MediaQueryListEvent): void => {
      interaction.draggable({ enabled: event.matches });
      interaction.resizable({ enabled: event.matches });
      if (event.matches) normalizeDesktopLayout();
      else resizeCanvasToContents();
    };
    const onWindowResize = (): void => {
      if (window.matchMedia(DESKTOP_QUERY).matches) normalizeDesktopLayout();
    };

    desktop.addEventListener("change", onDesktopChange);
    window.addEventListener("resize", onWindowResize);

    return () => {
      desktop.removeEventListener("change", onDesktopChange);
      window.removeEventListener("resize", onWindowResize);
      interaction.unset();
      canvas.style.removeProperty("height");
    };
  }, [
    canvasReady,
    applyGeometry,
    getWorkspaceWidth,
    normalizeDesktopLayout,
    persistCard,
    resizeCanvasToContents,
  ]);

  // Re-normalize whenever fresh server data renders (also the initial pass).
  useLayoutEffect(() => {
    if (!month) return;
    normalizeDesktopLayout();
  }, [month, normalizeDesktopLayout]);

  // -------------------------------------------------------------- handlers

  const handleAddAccount = async (event: FormEvent<HTMLFormElement>): Promise<void> => {
    event.preventDefault();
    if (!month) return;
    const validation = validateAccountName(accountName);
    if (hasErrors(validation)) {
      setAccountNameErrors(validation.name);
      return;
    }
    setAccountNameErrors(undefined);
    setCreatingAccount(true);
    try {
      await createAccount(month.id, accountName.trim());
      notify("Account added.", "success");
      setAccountName("");
      await refresh();
    } catch (error) {
      const serverErrors = fieldErrorsOf(error);
      if (hasErrors(serverErrors)) setAccountNameErrors(serverErrors.name);
      else notify(apiErrorMessage(error, "The account could not be added."), "error");
    } finally {
      setCreatingAccount(false);
    }
  };

  if (loadError) {
    return (
      <div className="page-shell">
        <div className="alert alert-danger" role="alert">
          {loadError}
        </div>
        <Link to="/months" className="btn btn-secondary">
          Back to Months
        </Link>
      </div>
    );
  }

  if (!month) {
    return (
      <div className="text-center py-5">
        <div className="spinner-border" role="status">
          <span className="visually-hidden">Loading...</span>
        </div>
      </div>
    );
  }

  const geometryFor = (accountId: number): CardGeometry => {
    const override = overrides[accountId];
    if (override) return override;
    const account = month.accounts.find((item) => item.id === accountId);
    if (!account) {
      return {
        x: 0,
        y: 0,
        width: MIN_CARD_WIDTH,
        height: MIN_CARD_HEIGHT,
        layoutX: 0,
        layoutY: 0,
        layoutWidth: MIN_CARD_WIDTH,
        layoutHeight: MIN_CARD_HEIGHT,
      };
    }
    return {
      x: account.posX,
      y: account.posY,
      width: account.width,
      height: account.height,
      layoutX: account.posX,
      layoutY: account.posY,
      layoutWidth: account.width,
      layoutHeight: account.height,
    };
  };

  const findAccount = (accountId: number) => month.accounts.find((item) => item.id === accountId);
  const findBill = (accountId: number, billId: number) =>
    findAccount(accountId)?.bills.find((bill) => bill.id === billId);
  const findIncome = (accountId: number, incomeId: number) =>
    findAccount(accountId)?.incomes.find((income) => income.id === incomeId);

  /** Account holding a linked transfer income (edit-modal destination default). */
  const findIncomeAccount = (incomeId: number | null) =>
    incomeId === null
      ? null
      : month.accounts.find((account) => account.incomes.some((income) => income.id === incomeId)) ??
        null;

  const canvasStyle = {
    "--canvas-min-height": `${month.canvasMinHeight}px`,
  } as CSSProperties;

  return (
    <div className="month-page">
      <header className="month-header">
        <div>
          <p className="eyebrow">Budget workspace</p>
          <h1 className="h2 mb-0">{month.name}</h1>
        </div>
        <div className="month-toolbar" aria-label="Month actions">
          <Link to="/months" className="btn btn-secondary">
            <i className="fa-solid fa-arrow-left" aria-hidden="true"></i>
            Back to Months
          </Link>
          <a href={`/months/${month.id}/export.csv`} className="btn btn-secondary">
            Export CSV
          </a>
          <button
            type="button"
            className="btn btn-dark"
            onClick={() => {
              void duplicateMonth(month.id)
                .then(async () => {
                  notify("Month duplicated successfully.", "success");
                  navigate("/months");
                })
                .catch((error: unknown) =>
                  notify(apiErrorMessage(error, "The month could not be duplicated."), "error"),
                );
            }}
          >
            Duplicate Month
          </button>
          <button
            type="button"
            className="btn btn-secondary"
            onClick={() => setModal({ kind: "renameMonth" })}
          >
            Rename Month
          </button>
          <button
            type="button"
            className="btn btn-danger"
            onClick={() => {
              if (!window.confirm("Delete this month?")) return;
              void deleteMonth(month.id)
                .then(() => {
                  notify("Month deleted.", "success");
                  navigate("/months");
                })
                .catch((error: unknown) =>
                  notify(apiErrorMessage(error, "The month could not be deleted."), "error"),
                );
            }}
          >
            Delete Month
          </button>
        </div>
      </header>

      <section className="form-card add-account-panel" aria-labelledby="add-account-heading">
        <div>
          <p className="eyebrow">Accounts</p>
          <h2 className="h4 mb-1" id="add-account-heading">
            Add a new account
          </h2>
          <p className="form-hint mb-0">Create a space for an account, card, or savings pot.</p>
        </div>
        <form className="add-account-form" noValidate onSubmit={(event) => void handleAddAccount(event)}>
          <div className="flex-grow-1">
            <label className="form-label" htmlFor="add-account-name">
              Account Name
            </label>
            <input
              type="text"
              className={controlClass(accountNameErrors)}
              id="add-account-name"
              placeholder="e.g. Main current account"
              aria-describedby="add-account-name-errors"
              aria-invalid={fieldHasErrors(accountNameErrors) ? "true" : "false"}
              value={accountName}
              onChange={(event) => setAccountName(event.target.value)}
            />
            <FieldErrorList id="add-account-name-errors" errors={accountNameErrors} />
          </div>
          <button type="submit" className="btn btn-primary add-account-submit" disabled={creatingAccount}>
            Save Account
          </button>
        </form>
      </section>

      <section
        ref={canvasRef}
        className="account-canvas"
        aria-label={`Accounts for ${month.name}`}
        style={canvasStyle}
      >
        {month.accounts.map((account) => (
          <AccountCard
            key={account.id}
            account={account}
            geometry={geometryFor(account.id)}
            onEditAccount={() => setModal({ kind: "editAccount", accountId: account.id })}
            onAddBill={() => setModal({ kind: "addBill", accountId: account.id })}
            onAddIncome={() => setModal({ kind: "addIncome", accountId: account.id })}
            onEditBill={(bill) => setModal({ kind: "editBill", accountId: account.id, billId: bill.id })}
            onDeleteBill={(bill) => {
              void deleteBill(bill.id)
                .then(async () => {
                  notify("Bill deleted.", "success");
                  await refresh();
                })
                .catch((error: unknown) =>
                  notify(apiErrorMessage(error, "The bill could not be deleted."), "error"),
                );
            }}
            onEditIncome={(income) =>
              setModal({ kind: "editIncome", accountId: account.id, incomeId: income.id })
            }
            onDeleteIncome={(income) => {
              void deleteIncome(income.id)
                .then(async () => {
                  notify("Income deleted.", "success");
                  await refresh();
                })
                .catch((error: unknown) =>
                  notify(apiErrorMessage(error, "The income could not be deleted."), "error"),
                );
            }}
          />
        ))}
        {month.accounts.length === 0 ? (
          <div className="account-empty-state">
            <i className="fa-regular fa-folder-open" aria-hidden="true"></i>
            <h2 className="h4">No accounts yet</h2>
            <p>Add your first account above to start planning this month.</p>
          </div>
        ) : null}
      </section>

      {modal?.kind === "renameMonth" ? (
        <MonthNameModal
          title={`Rename ${month.name}`}
          initialName={month.name}
          onClose={() => setModal(null)}
          onSubmit={async (name) => {
            await renameMonth(month.id, name);
            notify("Month updated.", "success");
            setModal(null);
            await refresh();
          }}
        />
      ) : null}

      {modal?.kind === "addBill"
        ? (() => {
            const account = findAccount(modal.accountId);
            if (!account) return null;
            return (
              <BillModal
                title={`Add bill to ${account.name}`}
                submitLabel="Save Bill"
                accounts={month.accounts}
                sourceAccountId={account.id}
                onClose={() => setModal(null)}
                onSubmit={async (fields) => {
                  await createBill(month.id, { accountId: account.id, ...toBillPayload(fields) });
                  notify("Bill added.", "success");
                  setModal(null);
                  await refresh();
                }}
              />
            );
          })()
        : null}

      {modal?.kind === "editBill"
        ? (() => {
            const account = findAccount(modal.accountId);
            const bill = findBill(modal.accountId, modal.billId);
            if (!account || !bill) return null;
            const linkedIncomeAccount = findIncomeAccount(bill.linkedIncomeId);
            return (
              <BillModal
                title={`Edit ${bill.name}`}
                submitLabel="Save bill"
                accounts={month.accounts}
                sourceAccountId={account.id}
                initial={fieldsFromBill(bill, linkedIncomeAccount?.id ?? null)}
                onClose={() => setModal(null)}
                onSubmit={async (fields) => {
                  await editBill(bill.id, toBillPayload(fields));
                  notify("Bill updated.", "success");
                  setModal(null);
                  await refresh();
                }}
              />
            );
          })()
        : null}

      {modal?.kind === "addIncome"
        ? (() => {
            const account = findAccount(modal.accountId);
            if (!account) return null;
            return (
              <IncomeModal
                title={`Add income to ${account.name}`}
                submitLabel="Save Income"
                submitClassName="btn btn-success btn-sm"
                onClose={() => setModal(null)}
                onSubmit={async (fields) => {
                  await createIncome(month.id, { accountId: account.id, ...toIncomePayload(fields) });
                  notify("Income added.", "success");
                  setModal(null);
                  await refresh();
                }}
              />
            );
          })()
        : null}

      {modal?.kind === "editIncome"
        ? (() => {
            const income = findIncome(modal.accountId, modal.incomeId);
            if (!income) return null;
            return (
              <IncomeModal
                title={`Edit ${income.name}`}
                submitLabel="Save income"
                submitClassName="btn btn-primary btn-sm"
                initial={fieldsFromIncome(income)}
                onClose={() => setModal(null)}
                onSubmit={async (fields) => {
                  await editIncome(income.id, toIncomePayload(fields));
                  notify("Income updated.", "success");
                  setModal(null);
                  await refresh();
                }}
              />
            );
          })()
        : null}

      {modal?.kind === "editAccount"
        ? (() => {
            const account = findAccount(modal.accountId);
            if (!account) return null;
            return (
              <AccountModal
                title={`Edit ${account.name}`}
                initialName={account.name}
                onClose={() => setModal(null)}
                onSubmit={async (name) => {
                  await renameAccount(account.id, name);
                  notify("Account updated.", "success");
                  setModal(null);
                  await refresh();
                }}
                onDelete={async () => {
                  await deleteAccount(account.id);
                  notify("Account deleted.", "success");
                  setModal(null);
                  await refresh();
                }}
              />
            );
          })()
        : null}
    </div>
  );
}
