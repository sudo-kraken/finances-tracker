import { Navigate, Outlet } from "react-router-dom";
import { useAuth } from "../auth";
import { ToastContainer } from "../toast";
import Navbar from "./Navbar";
import PageLoading from "./PageLoading";

/**
 * App shell: navbar + <main class="container app-main"> containing the
 * flash/toast area (where base.html rendered flashed messages) and the
 * visually-hidden aria-live region used by the account canvas.
 */
export function Layout() {
  return (
    <>
      <Navbar />
      <main className="container app-main" id="main-content">
        <ToastContainer />
        <div id="layout-status" className="visually-hidden" role="status" aria-live="polite"></div>
        <Outlet />
      </main>
    </>
  );
}

/** Protected routes wait for the /api/me boot probe, then require a session. */
export function RequireAuth() {
  const { me } = useAuth();
  if (me === null) return <PageLoading />;
  if (!me.authenticated) return <Navigate to="/login" replace />;
  return <Outlet />;
}

/** Login/register bounce to /months when a session already exists. */
export function GuestOnly() {
  const { me } = useAuth();
  if (me === null) return <PageLoading />;
  if (me.authenticated) return <Navigate to="/months" replace />;
  return <Outlet />;
}

/** GET / -> /months (authenticated) or /login, like the Flask index route. */
export function HomeRedirect() {
  const { me } = useAuth();
  if (me === null) return <PageLoading />;
  return <Navigate to={me.authenticated ? "/months" : "/login"} replace />;
}
