"""Local administrator setup and invitation management."""

from datetime import timedelta
from secrets import token_urlsafe

import click
from flask import Blueprint, abort, make_response, redirect, render_template, request, url_for
from flask_login import current_user, login_required
from sqlalchemy.exc import IntegrityError

from .extensions import db
from .models import Invite, RegistrationAdmin, User, utc_now
from .schema_migrations import is_legacy_owner
from .sessions import token_digest

bp = Blueprint("invites", __name__, url_prefix="/admin/invites")


def register_invite_commands(app):
    @app.cli.command("set-registration-admin")
    @click.argument("username")
    def set_registration_admin(username):
        """Grant registration administration to a local account."""
        username = username.strip().lower()
        user = db.session.scalar(db.select(User).where(db.func.lower(User.username) == username))
        if user is None:
            if (
                not 3 <= len(username) <= 64
                or not username.isascii()
                or not username[0].isalnum()
                or any(not (char.isalnum() or char in "_.-") for char in username)
            ):
                raise click.ClickException("Use 3 to 64 letters, digits, periods, underscores or hyphens.")
            password = click.prompt("New administrator password", hide_input=True, confirmation_prompt=True)
            if not 12 <= len(password) <= 128:
                raise click.ClickException("Use a password between 12 and 128 characters.")
            user = User(username=username)
            user.set_password(password)
            db.session.add(user)
            db.session.flush()
        elif is_legacy_owner(user.username, user.password_hash):
            raise click.ClickException("The migration account cannot administer invitations.")

        if db.session.get(RegistrationAdmin, user.id) is None:
            db.session.add(RegistrationAdmin(user_id=user.id))
            try:
                db.session.commit()
            except IntegrityError as error:
                db.session.rollback()
                raise click.ClickException("The account changed during setup. Try again.") from error
        click.echo(f"Registration administrator: {user.username}")


def can_manage_invites():
    return current_user.is_authenticated and db.session.get(RegistrationAdmin, current_user.id) is not None


def _invite_page(token=None):
    invites = db.session.scalars(db.select(Invite).order_by(Invite.id.desc())).all()
    response = make_response(render_template("invites.html", invites=invites, token=token, now=utc_now()))
    response.headers["Cache-Control"] = "no-store"
    return response


@bp.get("")
@login_required
def list_invites():
    if not can_manage_invites():
        abort(403)
    return _invite_page()


@bp.post("")
@login_required
def issue():
    if not can_manage_invites():
        abort(403)
    token = token_urlsafe(32)
    db.session.add(
        Invite(
            token_digest=token_digest(token),
            expires_at=utc_now() + timedelta(hours=24),
            legacy_owner=request.form.get("legacy_owner") == "yes",
        )
    )
    db.session.commit()
    return _invite_page(token)


@bp.post("/<int:invite_id>/revoke")
@login_required
def revoke(invite_id):
    if not can_manage_invites():
        abort(403)
    db.session.execute(
        db.update(Invite)
        .where(Invite.id == invite_id, Invite.used_at.is_(None), Invite.revoked_at.is_(None))
        .values(revoked_at=utc_now())
    )
    db.session.commit()
    return redirect(url_for("invites.list_invites"))


def consume_invite(raw_token):
    digest = token_digest(raw_token)
    now = utc_now()
    result = db.session.execute(
        db.update(Invite)
        .where(
            Invite.token_digest == digest,
            Invite.expires_at > now,
            Invite.used_at.is_(None),
            Invite.revoked_at.is_(None),
        )
        .values(used_at=now)
    )
    if result.rowcount != 1:
        return None
    return db.session.scalar(db.select(Invite).where(Invite.token_digest == digest))
