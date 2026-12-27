import os
from pathlib import Path

from click.testing import CliRunner
import pytest

from posting.__main__ import cli
from posting.config import Settings


@pytest.fixture
def isolated_config(tmp_path, monkeypatch):
    for key in tuple(os.environ):
        if key.startswith("POSTING_"):
            monkeypatch.delenv(key)
    monkeypatch.setenv("XDG_CONFIG_HOME", str(tmp_path / "config"))
    monkeypatch.setenv("XDG_DATA_HOME", str(tmp_path / "data"))
    monkeypatch.chdir(tmp_path)
    default = tmp_path / "config" / "posting" / "config.yaml"
    default.parent.mkdir(parents=True)
    default.write_text("theme: galaxy\nlayout: vertical\n", encoding="utf-8")
    return default


def locate_config() -> Path:
    result = CliRunner().invoke(cli, ["locate", "config"])
    assert result.exit_code == 0, result.output
    return Path(result.output.splitlines()[-1])


@pytest.mark.parametrize("override", [None, ""])
def test_config_location_default(isolated_config, monkeypatch, override):
    if override is not None:
        monkeypatch.setenv("POSTING_CONFIG_FILE", override)
    assert locate_config() == isolated_config
    assert Settings(_env_file=None).layout == "vertical"


@pytest.mark.parametrize("relative", [False, True])
def test_config_location_override(isolated_config, monkeypatch, tmp_path, relative):
    override = tmp_path / "override.yaml"
    override.write_text("theme: nebula\nlayout: horizontal\n", encoding="utf-8")
    monkeypatch.setenv("POSTING_CONFIG_FILE", override.name if relative else str(override))
    # The location displayed must be the file whose values the app actually loads.
    assert Settings(_env_file=None).layout == "horizontal"
    assert locate_config() == override


def test_config_location_missing_override(isolated_config, monkeypatch, tmp_path):
    override = tmp_path / "missing.yaml"
    monkeypatch.setenv("POSTING_CONFIG_FILE", str(override))
    monkeypatch.setenv("POSTING_LAYOUT", "horizontal")
    assert Settings(_env_file=None).layout == "horizontal"
    assert locate_config() == override
    assert not override.exists()
