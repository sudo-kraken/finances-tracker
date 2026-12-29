import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";

/**
 * Global flash-message replacement. Mirrors base.html: alerts rendered at the
 * top of <main> inside an aria-live region, auto-dismissed after 5 seconds
 * (the template's `.auto-dismiss` script). Categories match Flask's flash
 * categories ("error" renders as alert-danger).
 */

export type ToastCategory = "success" | "error" | "warning" | "info";

export interface ToastItem {
  id: number;
  message: string;
  category: ToastCategory;
}

export interface ToastApi {
  notify: (message: string, category?: ToastCategory) => void;
  toasts: ToastItem[];
  dismiss: (id: number) => void;
}

const ToastContext = createContext<ToastApi | null>(null);

let nextToastId = 1;

export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<ToastItem[]>([]);

  const dismiss = useCallback((id: number) => {
    setToasts((previous) => previous.filter((toast) => toast.id !== id));
  }, []);

  const notify = useCallback((message: string, category: ToastCategory = "info") => {
    const id = nextToastId++;
    setToasts((previous) => [...previous, { id, message, category }]);
  }, []);

  // notify and dismiss are stable, so the context value never changes when
  // toasts arrive; consumers that only call notify (AuthProvider) keep their
  // effects from re-running. ToastContainer still re-renders because the
  // provider itself re-renders on every toast change.
  // notify and dismiss are stable, so the context value never changes when
  // toasts arrive; consumers that only call notify (AuthProvider) keep their
  // effects from re-running. ToastContainer still re-renders because the
  // provider itself re-renders on every toast change. toasts is deliberately
  // excluded from the dependency array.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const value = useMemo<ToastApi>(() => ({ notify, toasts, dismiss }), [notify, dismiss]);

  return <ToastContext.Provider value={value}>{children}</ToastContext.Provider>;
}

/** Rendered inside <main> by Layout, where Flask flashed its messages. */
export function ToastContainer() {
  const { toasts, dismiss } = useToast();
  if (toasts.length === 0) return null;
  return (
    <div aria-live="polite" aria-atomic="true">
      {toasts.map((toast) => (
        <ToastView key={toast.id} toast={toast} dismiss={dismiss} />
      ))}
    </div>
  );
}

function ToastView({ toast, dismiss }: { toast: ToastItem; dismiss: (id: number) => void }) {
  useEffect(() => {
    const timer = window.setTimeout(() => dismiss(toast.id), 5000);
    return () => window.clearTimeout(timer);
  }, [toast.id, dismiss]);

  const bootstrapCategory = toast.category === "error" ? "danger" : toast.category;
  return (
    <div className={`alert alert-${bootstrapCategory} auto-dismiss`} role="status">
      {toast.message}
    </div>
  );
}

export function useToast(): ToastApi {
  const context = useContext(ToastContext);
  if (!context) throw new Error("useToast must be used within a ToastProvider");
  return context;
}
