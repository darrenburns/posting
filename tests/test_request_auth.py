import importlib.util
from pathlib import Path
import sys
import types
import unittest


def _load_request_auth_module():
    """Import request_auth with minimal stubs when textual isn't installed."""
    try:
        from posting.widgets.request import request_auth

        return request_auth
    except ModuleNotFoundError:
        pass

    stubs: dict[str, types.ModuleType] = {}

    def _stub(name: str, **attrs: object) -> types.ModuleType:
        mod = types.ModuleType(name)
        for k, v in attrs.items():
            setattr(mod, k, v)
        stubs[name] = mod
        return mod

    class _Base:
        pass

    class _Input:
        Changed = object

    class _Select:
        Changed = object

    _stub("httpx", Auth=object, BasicAuth=object, DigestAuth=object)
    _stub(
        "textual",
        on=lambda *a, **kw: (lambda f: f),
        log=types.SimpleNamespace(warning=lambda msg: None),
    )
    _stub("textual.app", ComposeResult=object)
    _stub("textual.binding", Binding=lambda *a, **kw: None)
    _stub("textual.containers", Horizontal=_Base, Vertical=_Base, VerticalScroll=_Base)
    _stub("textual.types", InputValidationOn=object)
    _stub("textual.validation", Length=object)
    _stub(
        "textual.widgets",
        ContentSwitcher=object,
        Input=_Input,
        Label=object,
        Select=_Select,
        Static=object,
    )
    _stub("posting")
    _stub("posting.auth", HttpxBearerTokenAuth=object)
    _stub(
        "posting.collection",
        Auth=object,
        BasicAuth=object,
        BearerTokenAuth=object,
        DigestAuth=object,
    )
    _stub("posting.widgets")
    _stub("posting.widgets.select", PostingSelect=object)
    _stub("posting.widgets.variable_input", VariableInput=object)

    previous = {name: sys.modules.get(name) for name in stubs}
    sys.modules.update(stubs)
    try:
        module_path = (
            Path(__file__).resolve().parents[1]
            / "src"
            / "posting"
            / "widgets"
            / "request"
            / "request_auth.py"
        )
        spec = importlib.util.spec_from_file_location(
            "posting_test_request_auth", module_path
        )
        assert spec is not None and spec.loader is not None
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        return module
    finally:
        for name, prev in previous.items():
            if prev is None:
                sys.modules.pop(name, None)
            else:
                sys.modules[name] = prev


class TestRequestAuthLoadAuth(unittest.TestCase):
    def setUp(self) -> None:
        self.mod = _load_request_auth_module()

    def test_missing_credentials_do_not_change_selected_auth_type(self) -> None:
        for auth_type in ("basic", "digest", "bearer_token"):
            with self.subTest(auth_type=auth_type):
                select = types.SimpleNamespace(value=None)
                widget = self.mod.RequestAuth()
                widget.query_one = lambda _sel, _cls=None, s=select: s
                auth = types.SimpleNamespace(
                    type=auth_type, basic=None, digest=None, bearer_token=None
                )
                widget.load_auth(auth)
                self.assertIsNone(select.value)

    def test_valid_basic_auth_sets_select_and_form_values(self) -> None:
        select = types.SimpleNamespace(value=None)
        captured: dict[str, str] = {}
        form = types.SimpleNamespace(
            set_values=lambda u, p: captured.update(username=u, password=p)
        )
        widget = self.mod.RequestAuth()
        widget.query_one = lambda sel, _cls=None: (
            select if sel == "#auth-type-select" else form
        )
        auth = types.SimpleNamespace(
            type="basic",
            basic=types.SimpleNamespace(username="alice", password="secret"),
            digest=None,
            bearer_token=None,
        )
        widget.load_auth(auth)
        self.assertEqual(select.value, "basic")
        self.assertEqual(captured, {"username": "alice", "password": "secret"})


if __name__ == "__main__":
    unittest.main()
