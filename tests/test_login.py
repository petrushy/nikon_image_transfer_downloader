from click.testing import CliRunner

from nikon_downloader.cli import cli


def test_missing_browser_gives_instructions(monkeypatch, tmp_path):
    monkeypatch.setenv("PLAYWRIGHT_BROWSERS_PATH", str(tmp_path))  # empty
    monkeypatch.setenv("NIC_STATE_DIR", str(tmp_path / "state"))
    result = CliRunner().invoke(cli, ["auth", "login"])
    assert result.exit_code == 1
    assert "playwright install chromium" in result.output
    assert "Traceback" not in result.output
