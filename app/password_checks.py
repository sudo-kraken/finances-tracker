"""Shared password admission and verification for sign-in and OIDC settings."""

from datetime import timedelta
from secrets import token_urlsafe

from flask import current_app, request
from sqlalchemy.exc import IntegrityError
from werkzeug.security import check_password_hash, generate_password_hash

from .extensions import db
from .models import PasswordAttempt, PasswordThrottleGate, User, utc_now
from .schema_migrations import is_legacy_owner

_DUMMY_HASH = generate_password_hash(token_urlsafe(32))
_LIMITS = {"login": (5, 20), "oidc_confirmation": (5, 10)}
_PENDING_LIFETIME = timedelta(seconds=60)
_COOLDOWN = timedelta(minutes=5)


def _lock_admission():
    # The singleton serialises admission and settlement across workers. No
    # password hashing or provider calls run while this write lock is held.
    lock = db.update(PasswordThrottleGate).where(PasswordThrottleGate.id == 1).values(id=1)
    if db.session.execute(lock).rowcount:
        return
    try:
        with db.session.begin_nested():
            db.session.add(PasswordThrottleGate(id=1))
    except IntegrityError:
        db.session.execute(lock)


def _reserve(purpose, username, source):
    name_limit, source_limit = _LIMITS[purpose]
    _lock_admission()
    now = utc_now()
    db.session.execute(db.delete(PasswordAttempt).where(PasswordAttempt.expires_at <= now))
    attempts = db.select(db.func.count()).select_from(PasswordAttempt).where(PasswordAttempt.purpose == purpose)
    if (
        db.session.scalar(attempts.where(PasswordAttempt.username == username)) >= name_limit
        or db.session.scalar(attempts.where(PasswordAttempt.source == source)) >= source_limit
    ):
        db.session.commit()
        return None

    attempt = PasswordAttempt(purpose=purpose, username=username, source=source, expires_at=now + _PENDING_LIFETIME)
    db.session.add(attempt)
    db.session.flush()
    attempt_id = attempt.id
    db.session.commit()
    return attempt_id


def _settle(attempt_id, purpose, username, verified):
    _lock_admission()
    attempt = db.session.get(PasswordAttempt, attempt_id)
    if attempt is None or attempt.expires_at <= utc_now():
        db.session.commit()
        return False

    if verified:
        # Keep failed attempts in their source buckets. In-flight attempts
        # settle separately so simultaneous requests cannot erase failures.
        db.session.execute(
            db.update(PasswordAttempt)
            .where(
                PasswordAttempt.purpose == purpose,
                PasswordAttempt.username == username,
                PasswordAttempt.failed.is_(True),
            )
            .values(username=None)
        )
        db.session.delete(attempt)
    else:
        attempt.failed = True
        attempt.expires_at = utc_now() + _COOLDOWN

    db.session.commit()
    return verified


def verify_password(username, password, *, purpose, expected_user=None):
    username = username.strip().lower()
    # remote_addr is the direct peer unless the operator installs a trusted
    # proxy middleware. Never read forwarding headers here.
    attempt_id = _reserve(purpose, username, request.remote_addr or "unknown")
    if attempt_id is None:
        current_app.logger.info("Password check temporarily limited (%s)", purpose)
        return None

    user = (
        expected_user
        if expected_user is not None
        else db.session.scalar(db.select(User).where(db.func.lower(User.username) == username))
    )
    if user is None or is_legacy_owner(user.username, user.password_hash):
        check_password_hash(_DUMMY_HASH, password)
        verified = False
    else:
        verified = user.check_password(password)

    return user if _settle(attempt_id, purpose, username, verified) else None
