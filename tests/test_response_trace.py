import asyncio
import importlib.util
from pathlib import Path
import sys
import types
import unittest


def _load_response_trace_module():
    """Import response_trace with minimal stubs when textual isn't installed."""
    try:
        from posting.widgets.response import response_trace

        return response_trace
    except ModuleNotFoundError:
        pass

    stubs: dict[str, types.ModuleType] = {}

    def _stub(name: str, **attrs: object) -> types.ModuleType:
        mod = types.ModuleType(name)
        for k, v in attrs.items():
            setattr(mod, k, v)
        stubs[name] = mod
        return mod

    class _VerticalScroll:
        def __init__(self, *args: object, **kwargs: object) -> None:
            pass

        async def recompose(self) -> None:
            pass

    class _Label:
        def __init__(self, text: str = "") -> None:
            self.text = text

    _stub("textual")
    _stub("textual.app", ComposeResult=object)
    _stub("textual.containers", VerticalScroll=_VerticalScroll)
    _stub("textual.widgets", Label=_Label)

    previous = {name: sys.modules.get(name) for name in stubs}
    sys.modules.update(stubs)
    try:
        module_path = (
            Path(__file__).resolve().parents[1]
            / "src"
            / "posting"
            / "widgets"
            / "response"
            / "response_trace.py"
        )
        spec = importlib.util.spec_from_file_location(
            "posting_test_response_trace", module_path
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


class TestResponseTrace(unittest.TestCase):
    def setUp(self) -> None:
        self.mod = _load_response_trace_module()

    def test_complete_before_started_does_not_raise(self) -> None:
        trace = self.mod.ResponseTrace()
        asyncio.run(trace.log_event("http11.response_closed.complete", {}))
        labels = [str(getattr(label, "text", label)) for label in trace.compose()]
        self.assertEqual(labels, ["[b]http11.response_closed[/b]: [green]complete[/green]"])

    def test_failed_before_started_does_not_raise(self) -> None:
        trace = self.mod.ResponseTrace()
        asyncio.run(trace.log_event("connection.connect_tcp.failed", {}))
        labels = [str(getattr(label, "text", label)) for label in trace.compose()]
        self.assertEqual(labels, ["[b]connection.connect_tcp[/b]: [red]failed[/red]"])

    def test_started_then_complete_reports_duration(self) -> None:
        trace = self.mod.ResponseTrace()
        asyncio.run(trace.log_event("connection.connect_tcp.started", {}))
        asyncio.run(trace.log_event("connection.connect_tcp.complete", {}))
        labels = [str(getattr(label, "text", label)) for label in trace.compose()]
        self.assertEqual(len(labels), 1)
        self.assertTrue(labels[0].startswith("[b]connection.connect_tcp[/b]: [green]"))
        self.assertTrue(labels[0].endswith("ms[/green]"))

    def test_complete_after_trace_complete_does_not_raise(self) -> None:
        trace = self.mod.ResponseTrace()
        asyncio.run(trace.log_event("http11.response_closed.started", {}))
        trace.trace_complete()
        asyncio.run(trace.log_event("http11.response_closed.complete", {}))
        labels = [str(getattr(label, "text", label)) for label in trace.compose()]
        self.assertEqual(labels, ["[b]http11.response_closed[/b]: [green]complete[/green]"])


if __name__ == "__main__":
    unittest.main()
