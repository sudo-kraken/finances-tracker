"""Issue and revoke fixed-lifetime application sessions."""

from datetime import timedelta
from hashlib import sha256
from secrets import token_urlsafe
from time import time

from flask import abort, current_app, g, session
from flask_login import login_user, logout_user

from .extensions import db, login_manager
from .models import ServerSession, User, utc_now


def token_digest(token):
    return sha256(token.encode()).hexdigest()


def active_session():
    return (
        ServerSession.revoked_at.is_(None),
        ServerSession.expires_at > utc_now(),
    )


@login_manager.user_loader
def load_user(user_id):
    token = session.get("session_token")
    if not isinstance(token, str) or not isinstance(user_id, str) or not user_id.isdecimal():
        return None
    result = db.session.execute(
        db.select(User, ServerSession)
        .join(ServerSession, ServerSession.user_id == User.id)
        .where(ServerSession.token_digest == token_digest(token), User.id == int(user_id), *active_session())
    ).one_or_none()
    if result is None:
        return None
    user, g.auth_session = result
    return user


def start_session(user, method):
    token = token_urlsafe(32)
    now = utc_now()
    db.session.add(
        ServerSession(
            token_digest=token_digest(token),
            user_id=user.id,
            auth_method=method,
            created_at=now,
            expires_at=now + timedelta(hours=current_app.config["AUTH_SESSION_HOURS"]),
        )
    )
    db.session.commit()
    session.clear()
    login_user(user, remember=False, fresh=True)
    session["session_token"] = token
    session["auth_method"] = method
    if method == "password":
        session["local_authenticated_at"] = int(time())


def lock_current_session():
    live_session = g.get("auth_session")
    if live_session is None:
        return False
    return bool(
        db.session.execute(
            db.update(ServerSession)
            .where(ServerSession.id == live_session.id, *active_session())
            .values(id=ServerSession.id)
        ).rowcount
    )


def revoke_sessions(*, everywhere=False):
    live_session = g.auth_session
    if not lock_current_session():
        abort(401)
    scope = ServerSession.user_id == live_session.user_id if everywhere else ServerSession.id == live_session.id
    db.session.execute(
        db.update(ServerSession)
        .where(scope, ServerSession.revoked_at.is_(None))
        .values(revoked_at=utc_now(), revocation_scope="all" if everywhere else "current")
    )
    db.session.commit()
    session.clear()
    logout_user()
