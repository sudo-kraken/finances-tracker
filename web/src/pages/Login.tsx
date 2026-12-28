import { useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { login, postFollowRedirect } from "../api/client";
import type { FieldErrors } from "../api/types";
import { useAuth } from "../auth";
import { apiErrorMessage, fieldErrorsOf } from "../lib/errors";
import { fieldHasErrors, hasErrors, validateLogin } from "../lib/validation";
import { usePageTitle } from "../lib/usePageTitle";
import FieldErrorList, { controlClass } from "../components/FieldErrorList";
import { useToast } from "../toast";

/** Mirror of app/templates/login.html. */
export default function Login() {
  const { me, refresh } = useAuth();
  const { notify } = useToast();
  const navigate = useNavigate();
  const [values, setValues] = useState({ username: "", password: "" });
  const [errors, setErrors] = useState<FieldErrors>({});
  const [submitting, setSubmitting] = useState(false);
  usePageTitle("Login - Finance Tracker");

  const localLoginEnabled = me?.localLoginEnabled ?? true;
  const oidcEnabled = me?.oidc.enabled ?? false;
  const oidcDisplayName = me?.oidc.displayName ?? "Pocket ID";
  const registrationOpen = me?.registrationOpen ?? true;

  const handleSubmit = async (event: FormEvent<HTMLFormElement>): Promise<void> => {
    event.preventDefault();
    const validation = validateLogin(values);
    if (hasErrors(validation)) {
      setErrors(validation);
      return;
    }
    setErrors({});
    setSubmitting(true);
    try {
      await login(values.username.trim(), values.password);
      await refresh();
      navigate("/months");
    } catch (error) {
      const serverErrors = fieldErrorsOf(error);
      if (hasErrors(serverErrors)) setErrors(serverErrors);
      else notify(apiErrorMessage(error, "Unable to reach the server."), "error");
    } finally {
      setSubmitting(false);
    }
  };

  const oidcLogin = async (): Promise<void> => {
    try {
      await postFollowRedirect("/auth/oidc/login");
    } catch (error) {
      notify(apiErrorMessage(error, "Unable to start the sign-in flow."), "error");
    }
  };

  return (
    <div className="auth-layout">
      <div className="card form-card auth-card">
        <h1 className="h3 mb-4 text-center">Login</h1>
        {localLoginEnabled ? (
          <form onSubmit={(event) => void handleSubmit(event)} noValidate>
            <div className="mb-3">
              <label className="form-label" htmlFor="login-username">
                Username
              </label>
              <input
                type="text"
                className={controlClass(errors.username)}
                id="login-username"
                autoComplete="username"
                autoFocus
                aria-describedby="login-username-errors"
                aria-invalid={fieldHasErrors(errors.username) ? "true" : "false"}
                value={values.username}
                onChange={(event) => setValues({ ...values, username: event.target.value })}
              />
              <FieldErrorList id="login-username-errors" errors={errors.username} />
            </div>
            <div className="mb-3">
              <label className="form-label" htmlFor="login-password">
                Password
              </label>
              <input
                type="password"
                className={controlClass(errors.password)}
                id="login-password"
                autoComplete="current-password"
                aria-describedby="login-password-errors"
                aria-invalid={fieldHasErrors(errors.password) ? "true" : "false"}
                value={values.password}
                onChange={(event) => setValues({ ...values, password: event.target.value })}
              />
              <FieldErrorList id="login-password-errors" errors={errors.password} />
            </div>
            <button type="submit" className="btn btn-primary w-100 mb-3" disabled={submitting}>
              Login
            </button>
          </form>
        ) : (
          <p className="text-muted-readable text-center mb-4">Use {oidcDisplayName} to continue.</p>
        )}
        {oidcEnabled ? (
          <>
            {localLoginEnabled ? (
              <div className="d-flex align-items-center gap-3 my-3" aria-hidden="true">
                <hr className="flex-grow-1 m-0" />
                <span className="text-muted-readable small">or</span>
                <hr className="flex-grow-1 m-0" />
              </div>
            ) : null}
            <button
              type="button"
              className={`btn ${localLoginEnabled ? "btn-secondary" : "btn-primary"} w-100 mb-3`}
              onClick={() => void oidcLogin()}
            >
              <i className="fas fa-shield-halved" aria-hidden="true"></i>
              Sign in with {oidcDisplayName}
            </button>
          </>
        ) : null}
        {registrationOpen ? (
          <div className="text-center">
            <small className="text-muted-readable">Don't have an account?</small>
            <br />
            <Link to="/register" className="btn btn-secondary btn-sm mt-2">
              Register
            </Link>
          </div>
        ) : null}
      </div>
    </div>
  );
}
