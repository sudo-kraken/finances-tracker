import { useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { logout } from "../api/client";
import { useAuth } from "../auth";

/**
 * Navbar from base.html. Bootstrap's collapse JS is replaced with a small
 * controlled state; classes and markup stay identical.
 */
export default function Navbar() {
  const { me, refresh } = useAuth();
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);

  const handleLogout = async (): Promise<void> => {
    try {
      await logout();
    } catch {
      // The session may already be gone; continue to the login page either way.
    }
    await refresh();
    navigate("/login");
  };

  if (me === null) {
    return (
      <nav className="navbar navbar-expand-lg navbar-custom">
        <div className="container">
          <span className="navbar-brand">Finance Tracker</span>
        </div>
      </nav>
    );
  }

  return (
    <nav className="navbar navbar-expand-lg navbar-custom">
      <div className="container">
        <Link className="navbar-brand" to="/months">
          Finance Tracker
        </Link>
        <button
          className="navbar-toggler"
          type="button"
          aria-controls="navbarContent"
          aria-expanded={open}
          aria-label="Toggle navigation"
          onClick={() => setOpen((previous) => !previous)}
        >
          <span className="navbar-toggler-icon"></span>
        </button>
        <div
          className={`collapse navbar-collapse justify-content-end${open ? " show" : ""}`}
          id="navbarContent"
        >
          <ul className="navbar-nav">
            {me.authenticated && me.oidc.enabled ? (
              <li className="nav-item">
                <Link className="nav-link btn btn-outline-light me-2" to="/account">
                  <i className="fas fa-user-shield" aria-hidden="true"></i> Account
                </Link>
              </li>
            ) : null}
            {me.authenticated ? (
              <li className="nav-item">
                <button
                  className="nav-link btn btn-outline-light me-2"
                  type="button"
                  onClick={() => void handleLogout()}
                >
                  <i className="fas fa-sign-out-alt" aria-hidden="true"></i> Logout
                </button>
              </li>
            ) : (
              <li className="nav-item">
                <Link className="nav-link btn btn-outline-light me-2" to="/login">
                  <i className="fas fa-sign-in-alt" aria-hidden="true"></i> Login
                </Link>
              </li>
            )}
          </ul>
        </div>
      </div>
    </nav>
  );
}
