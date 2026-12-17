"""C2: password throttling."""

from __future__ import annotations

import re
from datetime import datetime, timedelta

import pytest

PASSWORD = "correct-horse-123"
INVALID = b"Invalid username or password."


@pytest.fixture
def csrf_app(app_module):
    from app.extensions import db

    application = app_module.create_app(
        {
            "TESTING": True,
            "SECRET_KEY": "password-throttle-test-secret",
            "SQLALCHEMY_DATABASE_URI": "sqlite://",
            "WTF_CSRF_ENABLED": True,
        }
    )
    yield application
    with application.app_context():
        db.session.remove()
        db.drop_all()
        db.engine.dispose()


def add_user(application, username):
    from app.extensions import db
    from app.models import User

    with application.app_context():
        user = User(username=username)
        user.set_password(PASSWORD)
        db.session.add(user)
        db.session.commit()


def log_in(client, username, password=PASSWORD, *, follow_redirects=False):
    page = client.get("/login")
    token = re.search(rb'name="csrf_token"[^>]* value="([^"]+)"', page.data).group(1).decode()
    return client.post(
        "/login",
        data={"csrf_token": token, "username": username, "password": password},
        follow_redirects=follow_redirects,
    )


def signed_in(response):
    return response.headers["Location"].endswith("/months")


def test_failed_logins_cool_down_and_normalise_usernames(csrf_app, monkeypatch):
    from app import password_checks
    from app.extensions import db
    from app.models import PasswordAttempt

    add_user(csrf_app, "alice")
    clock = [datetime(2026, 12, 11, 12)]
    monkeypatch.setattr(password_checks, "utc_now", lambda: clock[0])
    client = csrf_app.test_client()

    for username in ("Alice", "ALICE", "alice", " alice ", "aLiCe"):
        assert INVALID in log_in(client, username, "incorrect-password", follow_redirects=True).data
    assert INVALID in log_in(client, "unknown", "incorrect-password", follow_redirects=True).data

    # The correct password is refused with the same message during the cooldown.
    assert INVALID in log_in(client, "Alice", follow_redirects=True).data
    assert client.get("/months").headers["Location"].startswith("/login")
    with csrf_app.app_context():
        attempts = db.session.scalars(db.select(PasswordAttempt).order_by(PasswordAttempt.username)).all()
        assert [attempt.username for attempt in attempts] == ["alice"] * 5 + ["unknown"]
        assert all(attempt.failed for attempt in attempts)

    clock[0] += timedelta(minutes=5)
    assert signed_in(log_in(client, "Alice"))


def test_successful_login_keeps_failures_counted_against_the_source(csrf_app, monkeypatch):
    from app import password_checks
    from app.extensions import db
    from app.models import PasswordAttempt

    add_user(csrf_app, "alice")
    add_user(csrf_app, "bob")
    monkeypatch.setitem(password_checks._LIMITS, "login", (3, 2))
    client = csrf_app.test_client()

    assert INVALID in log_in(client, "alice", "incorrect-password", follow_redirects=True).data
    assert signed_in(log_in(client, "alice"))
    with csrf_app.app_context():
        failure = db.session.scalar(db.select(PasswordAttempt))
        assert failure.username is None
        assert failure.source == "127.0.0.1"

    another = csrf_app.test_client()
    log_in(another, "unknown", "incorrect-password")
    assert INVALID in log_in(another, "bob", follow_redirects=True).data
    assert another.get("/months").headers["Location"].startswith("/login")


def test_unknown_users_and_wrong_passwords_get_the_same_response(csrf_app):
    add_user(csrf_app, "alice")
    client = csrf_app.test_client()

    unknown = log_in(client, "nobody", "incorrect-password")
    wrong = log_in(client, "alice", "incorrect-password")
    assert unknown.status_code == wrong.status_code == 302
    assert unknown.headers["Location"] == wrong.headers["Location"]
