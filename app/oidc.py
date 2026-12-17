from __future__ import annotations

import secrets
from collections.abc import Mapping
from datetime import timedelta
from urllib.parse import urlsplit

from authlib.integrations.flask_client import OAuth
from flask import Blueprint, abort, current_app, flash, g, redirect, render_template, request, session, url_for
from flask_login import current_user, login_required
from sqlalchemy.exc import IntegrityError

from .extensions import db
from .models import OidcIdentity, OidcLinkApproval, User, utc_now
from .password_checks import verify_password
from .sessions import lock_current_session, start_session, token_digest

bp = Blueprint("oidc", __name__, url_prefix="/auth/oidc")

_EXTENSION_KEY = "finances_tracker_oidc"
_FLOW_KEY = "oidc_flow"
_CORE_SETTINGS = (
    "OIDC_ISSUER_URL",
    "OIDC_CLIENT_ID",
    "OIDC_CLIENT_SECRET",
    "OIDC_REDIRECT_URI",
)
_LINK_WINDOW = timedelta(minutes=5)


def init_oidc(app) -> None:
    """Validate and register the optional OpenID Connect client."""

    oidc_only = _config_flag(app.config.get("OIDC_ONLY", False))
    app.config["OIDC_ONLY"] = oidc_only
    values = {name: app.config.get(name) or "" for name in _CORE_SETTINGS}
    configured = {name for name, value in values.items() if str(value).strip()}
    if not configured:
        if oidc_only:
            raise RuntimeError(
                "OIDC_ONLY requires a complete OIDC configuration; set OIDC_ISSUER_URL, "
                "OIDC_CLIENT_ID, OIDC_CLIENT_SECRET and OIDC_REDIRECT_URI"
            )
        app.config["OIDC_ENABLED"] = False
        app.config["OIDC_DISPLAY_NAME"] = _display_name(app)
        return

    missing = [name for name in _CORE_SETTINGS if name not in configured]
    if missing:
        names = ", ".join(missing)
        raise RuntimeError(f"OIDC configuration is incomplete; also set: {names}")

    issuer = str(values["OIDC_ISSUER_URL"]).strip()
    redirect_uri = str(values["OIDC_REDIRECT_URI"]).strip()
    _validate_url("OIDC_ISSUER_URL", issuer)
    _validate_url("OIDC_REDIRECT_URI", redirect_uri, callback=True)
    if len(issuer) > 255:
        raise RuntimeError("OIDC_ISSUER_URL must be no longer than 255 characters")

    app.config.update(
        OIDC_ENABLED=True,
        OIDC_ISSUER_URL=issuer,
        OIDC_CLIENT_ID=str(values["OIDC_CLIENT_ID"]).strip(),
        OIDC_CLIENT_SECRET=str(values["OIDC_CLIENT_SECRET"]),
        OIDC_REDIRECT_URI=redirect_uri,
        OIDC_DISPLAY_NAME=_display_name(app),
        OIDC_ONLY=oidc_only,
    )

    oauth = OAuth(app)
    oauth.register(
        name="oidc",
        client_id=app.config["OIDC_CLIENT_ID"],
        client_secret=app.config["OIDC_CLIENT_SECRET"],
        server_metadata_url=f"{issuer.rstrip('/')}/.well-known/openid-configuration",
        client_kwargs={
            "scope": "openid profile email",
            "code_challenge_method": "S256",
        },
    )
    app.extensions[_EXTENSION_KEY] = oauth


def _config_flag(value) -> bool:
    if isinstance(value, str):
        return value.lower() in {"1", "true", "yes", "on"}
    return bool(value)


def _display_name(app) -> str:
    display_name = str(app.config.get("OIDC_DISPLAY_NAME") or "Pocket ID").strip()
    return (display_name or "Pocket ID")[:64]


def _validate_url(name: str, value: str, *, callback: bool = False) -> None:
    invalid_url_message = f"{name} must be an absolute HTTP(S) URL without a query or fragment"
    if any(character.isspace() or ord(character) < 32 for character in value):
        raise RuntimeError(invalid_url_message)

    try:
        parsed = urlsplit(value)
        hostname = parsed.hostname
        _ = parsed.port
    except ValueError:
        raise RuntimeError(invalid_url_message) from None

    if (
        parsed.scheme not in {"http", "https"}
        or not parsed.netloc
        or not hostname
        or parsed.username is not None
        or parsed.password is not None
        or parsed.query
        or parsed.fragment
    ):
        raise RuntimeError(invalid_url_message)
    if parsed.scheme != "https" and hostname not in {"localhost", "127.0.0.1", "::1"}:
        raise RuntimeError(f"{name} must use HTTPS except on localhost")
    if callback and parsed.path != "/auth/oidc/callback":
        raise RuntimeError("OIDC_REDIRECT_URI must end with /auth/oidc/callback")


def _require_enabled() -> None:
    if not current_app.config["OIDC_ENABLED"]:
        abort(404)


def _client():
    return current_app.extensions[_EXTENSION_KEY].create_client("oidc")


def _authorization_redirect(action: str, state: str | None = None):
    session[_FLOW_KEY] = {"action": action}
    authorization_parameters = {"nonce": secrets.token_urlsafe(32)}
    if state is not None:
        authorization_parameters["state"] = state
    if action == "link":
        authorization_parameters["prompt"] = "login"
    try:
        return _client().authorize_redirect(
            current_app.config["OIDC_REDIRECT_URI"],
            **authorization_parameters,
        )
    except Exception as error:  # Provider and discovery failures vary by HTTP client.
        session.pop(_FLOW_KEY, None)
        current_app.logger.warning("OIDC authorization could not start (%s)", type(error).__name__)
        if current_app.config["OIDC_ONLY"]:
            flash("Could not contact the identity provider. Please try again later.", "error")
        else:
            flash("Could not contact the identity provider. Local password sign-in is still available.", "error")
        destination = "oidc.settings" if current_user.is_authenticated else "main.login"
        return redirect(url_for(destination))


@bp.post("/login")
def login():
    _require_enabled()
    if current_user.is_authenticated:
        return redirect(url_for("main.months"))
    return _authorization_redirect("login")


@bp.get("/settings")
@login_required
def settings():
    _require_enabled()
    identity = db.session.scalar(
        db.select(OidcIdentity).where(
            OidcIdentity.user_id == current_user.id,
            OidcIdentity.issuer == current_app.config["OIDC_ISSUER_URL"],
        )
    )
    return render_template(
        "auth_settings.html",
        identity=identity,
        oidc_only=current_app.config["OIDC_ONLY"],
        oidc_display_name=current_app.config["OIDC_DISPLAY_NAME"],
    )


@bp.post("/link")
@login_required
def link():
    _require_enabled()
    if current_app.config["OIDC_ONLY"]:
        flash("Account linking is disabled while OIDC-only login is enabled.", "warning")
        return redirect(url_for("oidc.settings"))
    if not _confirm_password():
        return redirect(url_for("oidc.settings"))

    existing = db.session.scalar(
        db.select(OidcIdentity.id).where(
            OidcIdentity.user_id == current_user.id,
            OidcIdentity.issuer == current_app.config["OIDC_ISSUER_URL"],
        )
    )
    if existing is not None:
        flash(f"{current_app.config['OIDC_DISPLAY_NAME']} is already connected.")
        return redirect(url_for("oidc.settings"))
    state = secrets.token_urlsafe(32)
    now = utc_now()
    db.session.execute(db.delete(OidcLinkApproval).where(OidcLinkApproval.expires_at <= now))
    db.session.add(
        OidcLinkApproval(
            state_digest=token_digest(state),
            user_id=current_user.id,
            session_id=g.auth_session.id,
            expires_at=now + _LINK_WINDOW,
        )
    )
    db.session.commit()
    return _authorization_redirect("link", state)


@bp.post("/disconnect")
@login_required
def disconnect():
    _require_enabled()
    if current_app.config["OIDC_ONLY"]:
        flash(
            f"{current_app.config['OIDC_DISPLAY_NAME']} cannot be disconnected while OIDC-only login is enabled.",
            "warning",
        )
        return redirect(url_for("oidc.settings"))
    if not _confirm_password():
        return redirect(url_for("oidc.settings"))

    identity = db.session.scalar(
        db.select(OidcIdentity).where(
            OidcIdentity.user_id == current_user.id,
            OidcIdentity.issuer == current_app.config["OIDC_ISSUER_URL"],
        )
    )
    if identity is None:
        flash("No identity provider is connected to this account.")
        return redirect(url_for("oidc.settings"))

    db.session.delete(identity)
    db.session.commit()
    flash(f"{current_app.config['OIDC_DISPLAY_NAME']} disconnected.", "success")
    return redirect(url_for("oidc.settings"))


@bp.get("/callback")
def callback():
    _require_enabled()
    flow = session.pop(_FLOW_KEY, None)
    if not isinstance(flow, dict) or flow.get("action") not in {"login", "link"}:
        return _authentication_failed("The sign-in request expired. Please try again.")
    if flow["action"] == "link":
        if current_app.config["OIDC_ONLY"]:
            return _authentication_failed("Account linking is disabled while OIDC-only login is enabled.", flow)
        if not current_user.is_authenticated or not request.args.get("state"):
            return _authentication_failed("The account-linking request expired. Start again from Account.", flow)

    try:
        token = _client().authorize_access_token()
        claims = token.get("userinfo") if isinstance(token, Mapping) else None
    except Exception as error:  # Authlib and provider transport errors share no single base class.
        current_app.logger.warning("OIDC callback failed (%s)", type(error).__name__)
        return _authentication_failed("Identity provider sign-in failed. Please try again.", flow)

    identity = _validated_identity(claims)
    if identity is None:
        return _authentication_failed("Identity provider sign-in failed. Please try again.", flow)
    issuer, subject, email = identity

    if flow["action"] == "link":
        return _complete_link(flow, issuer, subject, email)
    return _complete_login(issuer, subject, email)


def _validated_identity(claims) -> tuple[str, str, str | None] | None:
    if not isinstance(claims, Mapping):
        return None
    issuer = claims.get("iss")
    subject = claims.get("sub")
    if (
        not isinstance(issuer, str)
        or issuer != current_app.config["OIDC_ISSUER_URL"]
        or len(issuer) > 255
        or not isinstance(subject, str)
        or not subject
        or len(subject) > 255
    ):
        return None
    email = claims.get("email")
    if not isinstance(email, str) or len(email) > 320:
        email = None
    return issuer, subject, email


def _complete_link(flow: dict, issuer: str, subject: str, email: str | None):
    if current_app.config["OIDC_ONLY"]:
        return _authentication_failed("Account linking is disabled while OIDC-only login is enabled.", flow)
    if not lock_current_session():
        return _authentication_failed("The account-linking request expired. Start again from Account.", flow)

    consumed = db.session.execute(
        db.delete(OidcLinkApproval).where(
            OidcLinkApproval.state_digest == token_digest(request.args["state"]),
            OidcLinkApproval.user_id == current_user.id,
            OidcLinkApproval.session_id == g.auth_session.id,
            OidcLinkApproval.expires_at > utc_now(),
        )
    )
    if consumed.rowcount != 1:
        return _authentication_failed("The account-linking request expired. Start again from Account.", flow)

    claimed = db.session.scalar(
        db.select(OidcIdentity).where(OidcIdentity.issuer == issuer, OidcIdentity.subject == subject)
    )
    if claimed is not None:
        if claimed.user_id != current_user.id:
            db.session.commit()
            return _authentication_failed("That identity cannot be connected to this account.", flow)
        if email is not None:
            claimed.email = email
        db.session.commit()
        flash(f"{current_app.config['OIDC_DISPLAY_NAME']} is already connected.", "success")
        return redirect(url_for("oidc.settings"))

    current_provider = db.session.scalar(
        db.select(OidcIdentity.id).where(
            OidcIdentity.user_id == current_user.id,
            OidcIdentity.issuer == issuer,
        )
    )
    if current_provider is not None:
        db.session.commit()
        return _authentication_failed("This account already has an identity provider connection.", flow)

    try:
        # A uniqueness refusal rolls back the identity write and still consumes the approval.
        with db.session.begin_nested():
            db.session.add(OidcIdentity(user_id=current_user.id, issuer=issuer, subject=subject, email=email))
            db.session.flush()
    except IntegrityError:
        db.session.commit()
        return _authentication_failed("That identity cannot be connected to this account.", flow)

    db.session.commit()
    flash(f"{current_app.config['OIDC_DISPLAY_NAME']} connected successfully.", "success")
    return redirect(url_for("oidc.settings"))


def _complete_login(issuer: str, subject: str, email: str | None):
    identity = db.session.scalar(
        db.select(OidcIdentity).where(OidcIdentity.issuer == issuer, OidcIdentity.subject == subject)
    )
    if identity is not None:
        if email is not None:
            identity.email = email
        identity.last_login_at = utc_now()
        db.session.commit()
        return _log_in(identity.user)

    if current_app.config["OIDC_ONLY"]:
        message = "No linked account was found. Ask the administrator to help link your account."
    else:
        message = (
            "No linked account was found. Sign in with your password and connect the identity provider from Account."
        )
    flash(message, "warning")
    return redirect(url_for("main.login"))


def _confirm_password():
    password = request.form.get("password", "")
    if (
        0 < len(password) <= 128
        and verify_password(current_user.username, password, purpose="oidc_confirmation", expected_user=current_user)
        is not None
        and lock_current_session()
    ):
        return True
    flash("Password confirmation failed. Try again later.", "error")
    return False


def _log_in(user: User):
    start_session(user, "oidc")
    flash(f"Signed in with {current_app.config['OIDC_DISPLAY_NAME']}.", "success")
    return redirect(url_for("main.months"))


def _authentication_failed(message: str, flow: dict | None = None):
    flash(message, "error")
    if (flow or {}).get("action") == "link" and current_user.is_authenticated:
        return redirect(url_for("oidc.settings"))
    return redirect(url_for("main.login"))
