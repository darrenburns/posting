import importlib.util
from pathlib import Path
import sys
import types
import unittest


def _load_response_area_module():
    """Import response_area with minimal stubs when textual isn't installed."""
    try:
        from posting.widgets.response import response_area

        return response_area
    except ModuleNotFoundError:
        pass

    stubs: dict[str, types.ModuleType] = {}

    def _stub(name: str, **attrs: object) -> types.ModuleType:
        mod = types.ModuleType(name)
        for k, v in attrs.items():
            setattr(mod, k, v)
        stubs[name] = mod
        return mod

    class _Reactive:
        @classmethod
        def __class_getitem__(cls, _item: object) -> type:
            return cls

    _stub("textual")
    _stub("textual.app", ComposeResult=object)
    _stub("textual.containers", Vertical=object)
    _stub("textual.lazy", Lazy=object)
    _stub("textual.reactive", Reactive=_Reactive, reactive=lambda *a, **kw: None)
    _stub("textual.widgets", Static=object, TabPane=object)
    _stub("textual.widgets._tabbed_content", ContentTabs=object)
    _stub("posting")
    _stub("posting.config", SETTINGS=None)
    _stub("posting.widgets")
    _stub("posting.widgets.response")
    _stub("posting.widgets.response.cookies_table", CookiesSection=object)
    _stub("posting.widgets.response.response_body", ResponseTextArea=object)
    _stub("posting.widgets.response.response_headers", ResponseHeadersTable=object)
    _stub("posting.widgets.response.response_trace", ResponseTrace=object)
    _stub("posting.widgets.response.script_output", ScriptOutput=object)
    _stub("posting.widgets.tabbed_content", PostingTabbedContent=object)
    _stub("posting.widgets.text_area", TextAreaFooter=object, TextEditor=object)

    previous = {name: sys.modules.get(name) for name in stubs}
    sys.modules.update(stubs)
    try:
        module_path = (
            Path(__file__).resolve().parents[1]
            / "src"
            / "posting"
            / "widgets"
            / "response"
            / "response_area.py"
        )
        spec = importlib.util.spec_from_file_location(
            "posting_test_response_area", module_path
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


class TestContentTypeToLanguage(unittest.TestCase):
    def setUp(self) -> None:
        self.mod = _load_response_area_module()

    def test_case_insensitive_and_trimmed(self) -> None:
        cases = [
            ("application/json", "json"),
            ("Application/JSON; charset=utf-8", "json"),
            ("Text/HTML; charset=utf-8", "html"),
            ("APPLICATION/XML", "html"),
            ("Text/CSS", "css"),
            ("TEXT/PLAIN; charset=utf-8", None),
            ("  text/plain  ", None),
        ]
        for content_type, expected in cases:
            with self.subTest(content_type=content_type):
                self.assertEqual(
                    self.mod.content_type_to_language(content_type), expected
                )


if __name__ == "__main__":
    unittest.main()
