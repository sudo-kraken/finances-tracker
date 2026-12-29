import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { getCsrf, getMe } from "./api/client";
import type { Me } from "./api/types";
import { useToast } from "./toast";

/**
 * Boot authentication state. `me === null` means the initial /api/me probe is
 * still running; protected routes wait for it before deciding. One-shot
 * server flash messages (Flask-style) surface as toasts when they arrive.
 */

const ANONYMOUS_FALLBACK: Me = {
  authenticated: false,
  userId: null,
  username: null,
  csrfToken: "",
  oidc: { enabled: false, only: false, displayName: "Pocket ID" },
  registrationOpen: true,
  localLoginEnabled: true,
  flash: null,
};

interface AuthState {
  me: Me | null;
  refresh: () => Promise<Me>;
}

const AuthContext = createContext<AuthState | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [me, setMe] = useState<Me | null>(null);
  const { notify } = useToast();

  // The flash is one-shot server-side; show it once and drop it so a refresh
  // never repeats it.
  const adopt = useCallback(
    (next: Me): Me => {
      if (next.flash) {
        const category =
          next.flash.category === "error" || next.flash.category === "warning" || next.flash.category === "success"
            ? next.flash.category
            : "info";
        notify(next.flash.message, category);
        return { ...next, flash: null };
      }
      return next;
    },
    [notify],
  );

  const refresh = useCallback(async (): Promise<Me> => {
    const next = adopt(await getMe());
    setMe(next);
    return next;
  }, [adopt]);

  useEffect(() => {
    let cancelled = false;
    const boot = async (): Promise<void> => {
      try {
        const next = adopt(await getMe());
        if (!cancelled) setMe(next);
      } catch {
        // The session may not exist yet; /api/csrf creates one and returns the
        // token, then /api/me should succeed.
        try {
          await getCsrf();
          const next = adopt(await getMe());
          if (!cancelled) setMe(next);
        } catch {
          if (!cancelled) setMe(ANONYMOUS_FALLBACK);
        }
      }
    };
    void boot();
    return () => {
      cancelled = true;
    };
  }, [adopt]);

  const value = useMemo<AuthState>(() => ({ me, refresh }), [me, refresh]);

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthState {
  const context = useContext(AuthContext);
  if (!context) throw new Error("useAuth must be used within an AuthProvider");
  return context;
}
