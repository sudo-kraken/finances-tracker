import { useState, type FormEvent } from "react";
import { Link, useNavigate } from "react-router-dom";
import { register } from "../api/client";
import type { FieldErrors } from "../api/types";
import { useAuth } from "../auth";
import { apiErrorMessage, fieldErrorsOf } from "../lib/errors";
import { fieldHasErrors, hasErrors, validateRegistration } from "../lib/validation";
import { usePageTitle } from "../lib/usePageTitle";
import FieldErrorList, { controlClass } from "../components/FieldErrorList";
import { useToast } from "../toast";

/** Mirror of app/templates/register.html (username 3-64, password 12-128). */
export default function Register() {
  const { refresh } = useAuth();
  const { notify } = useToast();
  const navigate = useNavigate();
  const [values, setValues] = useState({ username: "", password: "", confirmPassword: "" });
  const [errors, setErrors] = useState<FieldErrors>({});
  const [submitting, setSubmitting] = useState(false);
  usePageTitle("Register - Finance Tracker");

  const handleSubmit = async (event: FormEvent<HTMLFormElement>): Promise<void> => {
    event.preventDefault();
    const validation = validateRegistration(values);
    if (hasErrors(validation)) {
      setErrors(validation);
      return;
    }
    setErrors({});
    setSubmitting(true);
    try {
      await register(values.username.trim(), values.password, values.confirmPassword);
      notify("User registered successfully.", "success");
      await refresh();
      navigate("/login");
    } catch (error) {
      const serverErrors = fieldErrorsOf(error);
      if (hasErrors(serverErrors)) setErrors(serverErrors);
      else notify(apiErrorMessage(error, "Unable to reach the server."), "error");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="auth-layout">
      <div className="card form-card auth-card">
        <h1 className="h3 mb-4 text-center">Register</h1>
        <form onSubmit={(event) => void handleSubmit(event)} noValidate>
          <div className="mb-3">
            <label className="form-label" htmlFor="register-username">
              Username
            </label>
            <input
              type="text"
              className={controlClass(errors.username)}
              id="register-username"
              autoComplete="username"
              autoFocus
              aria-describedby="register-username-errors"
              aria-invalid={fieldHasErrors(errors.username) ? "true" : "false"}
              value={values.username}
              onChange={(event) => setValues({ ...values, username: event.target.value })}
            />
            <FieldErrorList id="register-username-errors" errors={errors.username} />
          </div>
          <div className="mb-3">
            <label className="form-label" htmlFor="register-password">
              Password
            </label>
            <input
              type="password"
              className={controlClass(errors.password)}
              id="register-password"
              autoComplete="new-password"
              aria-describedby="register-password-errors"
              aria-invalid={fieldHasErrors(errors.password) ? "true" : "false"}
              value={values.password}
              onChange={(event) => setValues({ ...values, password: event.target.value })}
            />
            <FieldErrorList id="register-password-errors" errors={errors.password} />
          </div>
          <div className="mb-3">
            <label className="form-label" htmlFor="register-confirm-password">
              Confirm Password
            </label>
            <input
              type="password"
              className={controlClass(errors.confirmPassword)}
              id="register-confirm-password"
              autoComplete="new-password"
              aria-describedby="register-confirm-password-errors"
              aria-invalid={fieldHasErrors(errors.confirmPassword) ? "true" : "false"}
              value={values.confirmPassword}
              onChange={(event) => setValues({ ...values, confirmPassword: event.target.value })}
            />
            <FieldErrorList id="register-confirm-password-errors" errors={errors.confirmPassword} />
          </div>
          <button type="submit" className="btn btn-primary w-100 mb-3" disabled={submitting}>
            Register
          </button>
        </form>
        <div className="text-center">
          <small className="text-muted-readable">Already have an account?</small>
          <br />
          <Link to="/login" className="btn btn-secondary btn-sm mt-2">
            Login
          </Link>
        </div>
      </div>
    </div>
  );
}
