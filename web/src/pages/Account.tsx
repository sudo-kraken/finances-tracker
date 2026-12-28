import { useEffect, useState } from "react";
import { getOidcSettings, postFollowRedirect } from "../api/client";
import type { OidcSettings } from "../api/types";
import { apiErrorMessage } from "../lib/errors";
import { usePageTitle } from "../lib/usePageTitle";
import { useToast } from "../toast";

/**
 * Mirror of app/templates/auth_settings.html, fed by GET /api/oidc/settings.
 * Connect/Disconnect POST with the CSRF header; the server answers with a
 * redirect (or JSON), which postFollowRedirect turns into window.location.
 */
export default function Account() {
  const { notify } = useToast();
  const [settings, setSettings] = useState<OidcSettings | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [working, setWorking] = useState(false);
  usePageTitle("Account - Finance Tracker");

  useEffect(() => {
    let cancelled = false;
    getOidcSettings()
      .then((next) => {
        if (!cancelled) setSettings(next);
      })
      .catch((error: unknown) => {
        if (!cancelled) setLoadError(apiErrorMessage(error, "The account settings could not be loaded."));
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const oidcAction = async (path: string, fallbackError: string): Promise<void> => {
    setWorking(true);
    try {
      await postFollowRedirect(path);
    } catch (error) {
      setWorking(false);
      notify(apiErrorMessage(error, fallbackError), "error");
    }
    // On success the server redirects and the page reloads; no local reset.
  };

  if (loadError) {
    return (
      <div className="auth-layout">
        <div className="alert alert-danger" role="alert">
          {loadError}
        </div>
      </div>
    );
  }

  if (!settings) {
    return (
      <div className="text-center py-5">
        <div className="spinner-border" role="status">
          <span className="visually-hidden">Loading…</span>
        </div>
      </div>
    );
  }

  const displayName = settings.displayName;
  const identity = settings.identity;

  return (
    <div className="auth-layout">
      <div className="card form-card auth-card">
        <h1 className="h3 mb-3">Account</h1>
        <h2 className="h5">{displayName}</h2>
        {identity ? (
          <>
            <p className="text-muted-readable mb-0">
              Connected
              {identity.email ? <> as {identity.email}</> : null}. You can now sign in with {displayName}.
              {settings.oidcOnly
                ? "Username and password sign-in is disabled by the administrator."
                : "Your local password remains available if you have one."}
            </p>
            {settings.canDisconnect ? (
              <button
                type="button"
                className="btn btn-danger w-100 mt-3"
                disabled={working}
                onClick={() => void oidcAction("/auth/oidc/disconnect", "The connection could not be removed.")}
              >
                Disconnect {displayName}
              </button>
            ) : settings.oidcOnly ? (
              <p className="text-muted-readable small mt-3 mb-0">
                This connection cannot be disconnected while OIDC-only login is enabled.
              </p>
            ) : (
              <p className="text-muted-readable small mt-3 mb-0">
                To change this connection, sign out and sign back in with your local password first.
              </p>
            )}
          </>
        ) : settings.oidcOnly ? (
          <p className="text-muted-readable mb-0">
            No identity provider is connected. Temporarily disable OIDC-only login and sign in locally to connect one.
          </p>
        ) : (
          <>
            <p className="text-muted-readable">
              Connect this account before using {displayName} to sign in. Your existing months and password will stay
              unchanged.
            </p>
            <button
              type="button"
              className="btn btn-primary w-100"
              disabled={working}
              onClick={() => void oidcAction("/auth/oidc/link", "The connection could not be started.")}
            >
              Connect {displayName}
            </button>
          </>
        )}
      </div>
    </div>
  );
}
