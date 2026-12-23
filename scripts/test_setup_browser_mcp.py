import json
from pathlib import Path
import tempfile
import unittest

import setup_browser_mcp


class SetupBrowserMcpTest(unittest.TestCase):
    def test_update_json_mcp_file_preserves_existing_servers(self):
        with tempfile.TemporaryDirectory() as tmp:
            target = Path(tmp) / "mcp.json"
            target.write_text(
                json.dumps({"mcpServers": {"continuum": {"command": "python3", "args": ["scripts/continuum_mcp.py"]}}}),
                encoding="utf-8",
            )
            changed = setup_browser_mcp.update_json_mcp_file(target)
            self.assertTrue(changed)
            data = json.loads(target.read_text(encoding="utf-8"))
            self.assertIn("continuum", data["mcpServers"])
            self.assertIn("playwright", data["mcpServers"])
            self.assertIn("chrome-devtools", data["mcpServers"])
            self.assertIn("--isolated", data["mcpServers"]["playwright"]["args"])
            self.assertIn("--redactNetworkHeaders=true", data["mcpServers"]["chrome-devtools"]["args"])
            # Idempotent second run
            self.assertFalse(setup_browser_mcp.update_json_mcp_file(target))

    def test_configure_codex_and_claude_commands(self):
        calls = []

        def fake_run(cmd, **kwargs):
            calls.append(cmd)
            return None

        setup_browser_mcp.configure_codex("codex", runner=fake_run)
        setup_browser_mcp.configure_claude("claude", runner=fake_run)
        self.assertIn(["codex", "mcp", "remove", "playwright"], calls)
        self.assertTrue(any(c[:4] == ["codex", "mcp", "add", "playwright"] for c in calls))
        self.assertTrue(any(c[:4] == ["codex", "mcp", "add", "chrome-devtools"] for c in calls))
        self.assertTrue(any(c[:6] == ["claude", "mcp", "add", "-s", "user", "playwright"] for c in calls))
        self.assertTrue(any(c[:6] == ["claude", "mcp", "add", "-s", "user", "chrome-devtools"] for c in calls))

    def test_check_configs_reads_toml_and_json(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            codex = root / "config.toml"
            claude = root / ".claude.json"
            cursor = root / "mcp.json"
            codex.write_text('[mcp_servers.playwright]\ncommand="npx"\n', encoding="utf-8")
            claude.write_text('{"mcpServers":{"playwright":{},"chrome-devtools":{}}}', encoding="utf-8")
            cursor.write_text('{"mcpServers":{}}', encoding="utf-8")
            status = setup_browser_mcp.check_configs(codex, claude, cursor)
            self.assertTrue(status["codex"]["playwright"])
            self.assertFalse(status["codex"]["chrome-devtools"])
            self.assertTrue(status["claude-code"]["playwright"])
            self.assertTrue(status["claude-code"]["chrome-devtools"])
            self.assertFalse(status["cursor"]["playwright"])


if __name__ == "__main__":
    unittest.main()
