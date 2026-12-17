"""C3: server-side session revocation."""

from __future__ import annotations

import re
from datetime import datetime, timedelta

import pytest

PASSWORD = "correct-horse-123"


@pytest.fixture
def csrf_app(app_module):
    from app.extensions import db

    application = app_module.create_app(
        {
            "TESTING": True,
            "SECRET_KEY": "server-session-test-secret",
            "SQLALCHEMY_DATABASE_URI": "sqlite://",
            "WTF_CSRF_ENABLED": True,
        }
    )
    yield application
    with application.app_context():
        db.session.remove()
        db.drop_all()
        db.engine.dispose()


def csrf_token_from(response):
    match = re.search(rb'name="csrf_token"[^>]* value="([^"]+)"', response.data)
    assert match is not None, "The rendered page did not contain a CSRF token."
    return match.group(1).decode()


def add_user(application, username):
    from app.extensions import db
    from app.models import User

    with application.app_context():
        user = User(username=username)
        user.set_password(PASSWORD)
        db.session.add(user)
        db.session.commit()
        return user.id


def log_in(client, username):
    response = client.post(
        "/login",
        data={"csrf_token": csrf_token_from(client.get("/login")), "username": username, "password": PASSWORD},
    )
    assert response.headers["Location"].endswith("/months")
    return response


def sign_out(client, *, everywhere=False):
    data = {"csrf_token": csrf_token_from(client.get("/months"))}
    if everywhere:
        data["scope"] = "all"
    response = client.post("/logout", data=data)
    assert response.headers["Location"].endswith("/login")


def redirected_to_login(response):
    return response.status_code == 302 and response.headers["Location"].startswith("/login")


def test_login_issues_a_fixed_expiry_server_session_and_secure_cookie(csrf_app, monkeypatch):
    from app import sessions
    from app.extensions import db
    from app.models import ServerSession

    add_user(csrf_app, "alice")
    clock = [datetime(2026, 12, 11, 12)]
    monkeypatch.setattr(sessions, "utc_now", lambda: clock[0])
    client = csrf_app.test_client()

    cookie = log_in(client, "alice").headers["Set-Cookie"]
    assert all(flag in cookie for flag in ("Secure", "HttpOnly", "SameSite=Lax"))
    with client.session_transaction() as browser_session:
        token = browser_session["session_token"]
    hours = csrf_app.config["AUTH_SESSION_HOURS"]
    with csrf_app.app_context():
        record = db.session.scalar(db.select(ServerSession))
        assert record.token_digest == sessions.token_digest(token) != token
        assert record.auth_method == "password"
        assert record.expires_at == clock[0] + timedelta(hours=hours)

    clock[0] += timedelta(hours=hours, seconds=-1)
    assert client.get("/months").status_code == 200
    clock[0] += timedelta(seconds=1)
    assert redirected_to_login(client.get("/months"))


def test_sign_out_revokes_the_current_session_or_every_session(csrf_app):
    from app.extensions import db
    from app.models import ServerSession

    alice_id = add_user(csrf_app, "alice")
    bob_id = add_user(csrf_app, "bob")
    first, second, third = (csrf_app.test_client() for _ in range(3))
    bob = csrf_app.test_client()
    for client in (first, second, third):
        log_in(client, "alice")
    log_in(bob, "bob")

    sign_out(first)
    assert redirected_to_login(first.get("/months"))
    assert second.get("/months").status_code == third.get("/months").status_code == 200

    sign_out(second, everywhere=True)
    assert redirected_to_login(second.get("/months"))
    assert redirected_to_login(third.get("/months"))
    assert bob.get("/months").status_code == 200
    with csrf_app.app_context():
        records = db.session.scalars(db.select(ServerSession).order_by(ServerSession.id)).all()
        assert [(row.user_id, row.revocation_scope) for row in records] == [
            (alice_id, "current"),
            (alice_id, "all"),
            (alice_id, "all"),
            (bob_id, None),
        ]


def test_cookie_replayed_after_sign_out_is_rejected(csrf_app):
    add_user(csrf_app, "alice")
    client = csrf_app.test_client()
    log_in(client, "alice")
    stolen_cookie = client.get_cookie("session").value

    sign_out(client)

    attacker = csrf_app.test_client()
    attacker.set_cookie("session", stolen_cookie)
    assert redirected_to_login(attacker.get("/months"))


def test_signed_cookie_without_a_server_session_is_rejected(csrf_app):
    alice_id = add_user(csrf_app, "alice")
    client = csrf_app.test_client()
    with client.session_transaction() as browser_session:
        browser_session["_user_id"] = str(alice_id)
        browser_session["_fresh"] = True
        browser_session["session_token"] = "guessed-token"

    assert redirected_to_login(client.get("/months"))


def test_oidc_only_mode_revokes_password_sessions(csrf_app):
    from app.extensions import db
    from app.models import ServerSession

    add_user(csrf_app, "alice")
    client = csrf_app.test_client()
    log_in(client, "alice")

    csrf_app.config["OIDC_ONLY"] = True
    assert redirected_to_login(client.get("/months"))
    with csrf_app.app_context():
        assert db.session.scalar(db.select(ServerSession.revoked_at)) is not None
