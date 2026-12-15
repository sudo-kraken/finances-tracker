import re
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
from decimal import Decimal
from html.parser import HTMLParser
from threading import Barrier

import pytest

PASSWORD = "recovery-test-password"
MONTH_NAME = "April Recovery Workspace"
TRASH = "/months/trash"


class FormFields(HTMLParser):
    def __init__(self, action):
        super().__init__()
        self.action = action
        self.fields = {}
        self.in_form = False

    def handle_starttag(self, tag, attrs):
        attributes = dict(attrs)
        if tag == "form":
            self.in_form = attributes.get("action", "") == self.action
        elif tag == "input" and self.in_form and attributes.get("type") == "hidden":
            self.fields[attributes["name"]] = attributes.get("value", "")

    def handle_endtag(self, tag):
        if tag == "form":
            self.in_form = False


def form_fields(response, action=""):
    assert response.status_code == 200
    parser = FormFields(action)
    parser.feed(response.get_data(as_text=True))
    assert parser.fields.get("csrf_token"), f"No CSRF token on form for {action}"
    return parser.fields


@dataclass(frozen=True)
class Workspace:
    month: int
    source: int
    destination: int
    paid_bill: int
    unpaid_bill: int
    transfer_income: int
    salary: int

    @property
    def details(self):
        return f"/months/{self.month}"

    @property
    def delete(self):
        return f"{self.details}/delete"

    @property
    def restore(self):
        return f"{TRASH}/{self.month}/restore"

    @property
    def purge(self):
        return f"{TRASH}/{self.month}/purge"


@pytest.fixture
def recovery_app(app_module, tmp_path):
    from app.extensions import db

    app = app_module.create_app(
        {
            "TESTING": True,
            "SECRET_KEY": "recovery-integration-test-secret",
            "SQLALCHEMY_DATABASE_URI": f"sqlite:///{tmp_path / 'recovery.db'}",
            "WTF_CSRF_ENABLED": True,
            "OIDC_ONLY": False,
        }
    )
    yield app
    with app.app_context():
        db.session.remove()
        db.engine.dispose()


@pytest.fixture
def workspace(recovery_app):
    from app.extensions import db
    from app.models import Account, Bill, Income, Month, User

    with recovery_app.app_context():
        owner = User(username="owner")
        owner.set_password(PASSWORD)
        other = User(username="other")
        other.set_password(PASSWORD)
        month = Month(user=owner, name=MONTH_NAME)
        source = Account(month=month, name="Current")
        destination = Account(month=month, name="Savings")
        transfer_income = Income(account=destination, name="Transfer from Current", amount=Decimal("25.00"))
        salary = Income(account=source, name="Salary", amount=Decimal("100.00"))
        paid_bill = Bill(
            account=source,
            name="Paid transfer",
            amount=Decimal("25.00"),
            is_paid=True,
            transfer_account=destination,
            linked_income=transfer_income,
        )
        unpaid_bill = Bill(
            account=source,
            name="Scheduled transfer",
            amount=Decimal("15.00"),
            transfer_account=destination,
        )
        db.session.add_all([other, month, source, destination, transfer_income, salary, paid_bill, unpaid_bill])
        db.session.commit()
        return Workspace(
            month.id,
            source.id,
            destination.id,
            paid_bill.id,
            unpaid_bill.id,
            transfer_income.id,
            salary.id,
        )


def log_in(app, username="owner"):
    client = app.test_client()
    fields = form_fields(client.get("/login"))
    response = client.post("/login", data={**fields, "username": username, "password": PASSWORD})
    assert response.status_code == 302
    assert response.location == "/months"
    return client


def move_to_trash(client, workspace):
    fields = form_fields(client.get("/months"), workspace.delete)
    assert client.post(workspace.delete, data=fields).status_code == 302
    return fields


def assert_finances_retained(app, workspace):
    from app.extensions import db
    from app.models import Account, Bill, Income

    with app.app_context():
        assert db.session.get(Account, workspace.source).month_id == workspace.month
        assert db.session.get(Account, workspace.destination).month_id == workspace.month
        assert db.session.get(Income, workspace.salary).account_id == workspace.source
        assert db.session.get(Income, workspace.transfer_income).account_id == workspace.destination
        paid = db.session.get(Bill, workspace.paid_bill)
        assert (paid.account_id, paid.linked_income_id, paid.transfer_account_id, paid.is_paid) == (
            workspace.source,
            workspace.transfer_income,
            workspace.destination,
            True,
        )
        unpaid = db.session.get(Bill, workspace.unpaid_bill)
        assert (unpaid.account_id, unpaid.linked_income_id, unpaid.transfer_account_id, unpaid.is_paid) == (
            workspace.source,
            None,
            workspace.destination,
            False,
        )


def assert_workspace_purged(app, workspace):
    from app.extensions import db
    from app.models import Account, Bill, Income, Month

    with app.app_context():
        assert db.session.get(Month, workspace.month) is None
        assert db.session.get(Account, workspace.source) is None
        assert db.session.get(Account, workspace.destination) is None
        assert db.session.get(Bill, workspace.paid_bill) is None
        assert db.session.get(Bill, workspace.unpaid_bill) is None
        assert db.session.get(Income, workspace.transfer_income) is None
        assert db.session.get(Income, workspace.salary) is None


def rendered_balances(response):
    assert response.status_code == 200
    return re.findall(
        r'<div class="remainder-panel">.*?<strong[^>]*>\s*([^<]+?)\s*</strong>',
        response.get_data(as_text=True),
        flags=re.DOTALL,
    )


def test_trash_hides_workspaces_and_restore_preserves_balances(recovery_app, workspace):
    client = log_in(recovery_app)
    expected_balances = ["£25.00", "£60.00"]
    assert sorted(rendered_balances(client.get(workspace.details))) == expected_balances
    assert client.post(workspace.delete).status_code == 400
    assert client.get(workspace.details).status_code == 200

    fields = move_to_trash(client, workspace)
    assert MONTH_NAME not in client.get("/months").get_data(as_text=True)
    assert client.get(workspace.details).status_code == 404
    for path in (
        workspace.details,
        f"{workspace.details}/edit",
        f"{workspace.details}/duplicate",
        f"/account/{workspace.source}/update_position",
        f"/account/{workspace.source}/edit",
        f"/account/{workspace.source}/delete",
        f"/bill/{workspace.paid_bill}/edit",
        f"/bill/{workspace.paid_bill}/delete",
        f"/income/{workspace.transfer_income}/edit",
        f"/income/{workspace.transfer_income}/delete",
    ):
        assert client.post(path, data=fields).status_code == 404, path

    trash = client.get(TRASH)
    assert MONTH_NAME in trash.get_data(as_text=True)
    assert_finances_retained(recovery_app, workspace)

    restore = form_fields(trash, workspace.restore)
    assert client.post(workspace.restore, data={"trash_token": restore["trash_token"]}).status_code == 400
    assert client.post(workspace.restore, data=restore).status_code == 302
    assert sorted(rendered_balances(client.get(workspace.details))) == expected_balances
    assert_finances_retained(recovery_app, workspace)
    assert MONTH_NAME not in client.get(TRASH).get_data(as_text=True)


def test_trash_actions_are_owner_scoped(recovery_app, workspace):
    owner = log_in(recovery_app)
    other = log_in(recovery_app, "other")
    move_to_trash(owner, workspace)

    owner_trash = owner.get(TRASH)
    restore = form_fields(owner_trash, workspace.restore)
    other_trash = other.get(TRASH)
    assert other_trash.status_code == 200
    assert MONTH_NAME not in other_trash.get_data(as_text=True)
    assert recovery_app.test_client().get(TRASH).status_code == 302
    assert other.get(workspace.purge).status_code == 404

    other_csrf = form_fields(other.get("/months"))["csrf_token"]
    fields = {**restore, "csrf_token": other_csrf, "confirm": "delete"}
    assert other.post(workspace.restore, data=fields).status_code == 404
    assert other.post(workspace.purge, data=fields).status_code == 404
    assert MONTH_NAME in owner.get(TRASH).get_data(as_text=True)
    assert_finances_retained(recovery_app, workspace)


def test_purge_requires_confirmation_for_the_current_trash_entry(recovery_app, workspace):
    client = log_in(recovery_app)
    assert client.get(workspace.purge).status_code == 404
    move_to_trash(client, workspace)
    first_review = form_fields(client.get(workspace.purge), workspace.purge)

    unverified = {"trash_token": first_review["trash_token"], "confirm": "delete"}
    assert client.post(workspace.purge, data=unverified).status_code == 400
    assert client.post(workspace.purge, data=first_review).status_code == 400
    assert_finances_retained(recovery_app, workspace)

    restore = form_fields(client.get(TRASH), workspace.restore)
    assert client.post(workspace.restore, data=restore).status_code == 302
    move_to_trash(client, workspace)
    assert client.post(workspace.purge, data={**first_review, "confirm": "delete"}).status_code == 404

    current_review = form_fields(client.get(workspace.purge), workspace.purge)
    assert client.post(workspace.purge, data={**current_review, "confirm": "delete"}).status_code == 302
    assert_workspace_purged(recovery_app, workspace)
    assert MONTH_NAME not in client.get(TRASH).get_data(as_text=True)


def test_parallel_restore_and_purge_allow_only_one_transition(recovery_app, workspace):
    restorer = log_in(recovery_app)
    disposer = log_in(recovery_app)
    move_to_trash(restorer, workspace)
    restore = form_fields(restorer.get(TRASH), workspace.restore)
    purge = form_fields(disposer.get(workspace.purge), workspace.purge)
    ready = Barrier(2)

    def submit(client, path, data):
        ready.wait(timeout=10)
        return client.post(path, data=data).status_code

    with ThreadPoolExecutor(max_workers=2) as workers:
        restore_result = workers.submit(submit, restorer, workspace.restore, restore)
        purge_result = workers.submit(submit, disposer, workspace.purge, {**purge, "confirm": "delete"})
        statuses = (restore_result.result(timeout=35), purge_result.result(timeout=35))

    assert statuses in {(302, 404), (404, 302)}
    if statuses == (302, 404):
        assert restorer.get(workspace.details).status_code == 200
        assert_finances_retained(recovery_app, workspace)
    else:
        assert restorer.get(workspace.details).status_code == 404
        assert_workspace_purged(recovery_app, workspace)
