from pathlib import Path
import importlib.util
import sys
import tempfile
import types
import unittest


def _load_request_scripts_module():
    """Import request_scripts with minimal stubs when textual isn't installed."""
    try:
        from posting.widgets.request import request_scripts

        return request_scripts
    except ModuleNotFoundError:
        pass

    stubs: dict[str, types.ModuleType] = {}

    def _stub(name: str, **attrs: object) -> types.ModuleType:
        mod = types.ModuleType(name)
        for k, v in attrs.items():
            setattr(mod, k, v)
        stubs[name] = mod
        return mod

    class _Binding:
        def __init__(self, *args: object, **kwargs: object) -> None:
            pass

    class _Input:
        def __init__(self, value: str = "", *args: object, **kwargs: object) -> None:
            self.value = value
            self.app = types.SimpleNamespace(
                notifications=[],
                notify=lambda **kw: self.app.notifications.append(kw),
            )

    _stub("textual")
    _stub("textual.app", ComposeResult=object)
    _stub("textual.binding", Binding=_Binding)
    _stub("textual.containers", VerticalScroll=object)
    _stub("textual.widget", Widget=object)
    _stub("textual.widgets", Input=_Input, Label=object)
    _stub(
        "textual_autocomplete",
        AutoComplete=object,
        DropdownItem=object,
        TargetState=object,
    )
    _stub("posting.scripts", uncache_module=lambda *a, **kw: None)
    _stub("posting.collection", Scripts=object)
    _stub("posting.config", SETTINGS=None)

    previous = {name: sys.modules.get(name) for name in stubs}
    sys.modules.update(stubs)
    try:
        module_path = (
            Path(__file__).resolve().parents[1]
            / "src"
            / "posting"
            / "widgets"
            / "request"
            / "request_scripts.py"
        )
        spec = importlib.util.spec_from_file_location(
            "posting_test_request_scripts", module_path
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


class TestScriptPathInput(unittest.TestCase):
    def setUp(self) -> None:
        self.mod = _load_request_scripts_module()

    def _make_input(self, root: Path, value: str):
        widget = self.mod.ScriptPathInput(collection_root=root)
        widget.value = value
        if not hasattr(widget, "app"):
            widget.app = types.SimpleNamespace(
                notifications=[],
                notify=lambda **kw: widget.app.notifications.append(kw),
            )
        return widget

    def test_strips_function_suffix(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            script = root / "auth.py"
            script.write_text("def prepare(posting): pass\n")

            widget = self._make_input(root, "auth.py:prepare")
            self.assertEqual(widget._get_script_path(), script)

    def test_preserves_colon_in_path_with_function_suffix(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            colon_dir = root / "dir:v1"
            colon_dir.mkdir()
            script = colon_dir / "auth.py"
            script.write_text("def prepare(posting): pass\n")

            widget = self._make_input(root, "dir:v1/auth.py:prepare")
            self.assertEqual(widget._get_script_path(), script)

    def test_preserves_colon_in_path_without_function_suffix(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            colon_dir = root / "dir:v1"
            colon_dir.mkdir()
            script = colon_dir / "auth.py"
            script.write_text("def prepare(posting): pass\n")

            widget = self._make_input(root, "dir:v1/auth.py")
            self.assertEqual(widget._get_script_path(), script)

    def test_preserves_colon_in_filename_without_function_suffix(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            script = root / "auth:v1.py"
            script.write_text("def prepare(posting): pass\n")

            widget = self._make_input(root, "auth:v1.py")
            self.assertEqual(widget._get_script_path(), script)


if __name__ == "__main__":
    unittest.main()
