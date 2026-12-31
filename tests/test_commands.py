import importlib.util
from pathlib import Path
import sys
import types
import unittest
from unittest.mock import patch


def _build_stubs() -> dict[str, types.ModuleType]:
    stubs: dict[str, types.ModuleType] = {}

    def _stub(name: str, **attrs: object) -> types.ModuleType:
        mod = types.ModuleType(name)
        for k, v in attrs.items():
            setattr(mod, k, v)
        stubs[name] = mod
        return mod

    _stub("textual")
    _stub(
        "textual.command",
        DiscoveryHit=object,
        Hit=object,
        Hits=object,
        Provider=object,
    )
    _stub("textual.content", Content=object)
    _stub("textual.types", IgnoreReturnCallbackType=object)
    _stub("posting")
    _stub("posting.app", MainScreen=type("MainScreen", (), {}))
    _stub("posting.collection", RequestModel=object)
    _stub(
        "posting.method_styles",
        get_method_label=lambda *a, **kw: "",
        get_method_style=lambda *a, **kw: "",
    )
    _stub("posting.widgets")
    _stub("posting.widgets.variables_modal", VariablesModal=object)
    _stub("posting.environment_commands", show_environment_palette=lambda *a, **kw: None)
    return stubs


class TestPostingProvider(unittest.TestCase):
    def setUp(self) -> None:
        try:
            from posting import commands

            self.mod = commands
        except ModuleNotFoundError:
            patcher = patch.dict(sys.modules, _build_stubs())
            patcher.start()
            self.addCleanup(patcher.stop)
            module_path = (
                Path(__file__).resolve().parents[1] / "src" / "posting" / "commands.py"
            )
            spec = importlib.util.spec_from_file_location(
                "posting_test_commands", module_path
            )
            assert spec is not None and spec.loader is not None
            module = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(module)
            self.mod = module

    def _command_names(self, *, ansi_color: bool) -> list[str]:
        provider = self.mod.PostingProvider()
        provider.screen = types.SimpleNamespace(
            app=types.SimpleNamespace(
                ansi_color=ansi_color,
                action_change_theme=lambda: None,
                push_screen=lambda *a: None,
                action_hide_help_panel=lambda: None,
                action_show_help_panel=lambda: None,
                action_open_web_docs=lambda: None,
                action_quit=lambda: None,
            ),
            query=lambda _sel: [],
        )
        return [name for name, *_ in provider.commands]

    def test_variables_command_available_in_ansi_color_mode(self) -> None:
        names = self._command_names(ansi_color=True)
        self.assertIn("variables: Show variables", names)
        self.assertNotIn("theme: Preview theme", names)

    def test_theme_and_variables_commands_available_in_default_mode(self) -> None:
        names = self._command_names(ansi_color=False)
        self.assertIn("variables: Show variables", names)
        self.assertIn("theme: Preview theme", names)


if __name__ == "__main__":
    unittest.main()
