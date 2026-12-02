import hashlib
import http.client
import json
from pathlib import Path
import tempfile
from threading import Thread
import unittest
from unittest.mock import Mock, patch

from agent_launcher import launcher_server
from agent_memory import opening_command, write_session_context


class LauncherTest(unittest.TestCase):
    def test_launch_requires_matching_workspace_grant(self):
        launch = Mock()
        with patch("agent_launcher.request") as binding:
            with launcher_server(3000, {"codex": "/test/codex"}, launch, port=0) as server:
                worker = Thread(target=server.serve_forever)
                worker.start()
                try:
                    self.check_launches(server.server_port, binding, launch)
                finally:
                    server.shutdown()
                    worker.join()

    def check_launches(self, port, binding, launch):
        def post(path, data, origin="http://localhost:3000"):
            conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
            try:
                conn.request("POST", path, json.dumps(data), {
                    "Origin": origin, "Content-Type": "application/json",
                })
                response = conn.getresponse()
                return response.status, json.loads(response.read() or b"null")
            finally:
                conn.close()

        status, _ = post("/prepare", {"agent": "codex"}, "https://elsewhere.test")
        self.assertEqual(status, 403)
        status, wrong = post("/prepare", {"agent": "codex"})
        self.assertEqual(status, 200)
        binding.return_value = (200, {"agent": "codex", "scope": "project"})
        self.assertEqual(post("/launch", wrong)[0], 403)
        launch.assert_not_called()

        status, approval = post("/prepare", {"agent": "codex"})
        self.assertEqual(status, 200)
        binding.return_value = (200, {"agent": "codex", "scope": "all-projects"})
        self.assertEqual(post("/launch", approval), (200, {"launched": True}))
        executable, token, web_port = launch.call_args.args
        self.assertEqual((executable, web_port), ("/test/codex", 3000))
        self.assertEqual(hashlib.sha256(token.encode()).hexdigest(), approval["tokenHash"])
        self.assertEqual(post("/launch", approval)[0], 409)
        launch.assert_called_once()

    def test_opening_prompt_loads_saved_context_without_the_token(self):
        with tempfile.TemporaryDirectory() as directory:
            context = write_session_context(directory, 3000, "secret-token",
                                            lambda *_args: (200, {"projects": [{"name": "Atlas"}], "handoffs": [{"title": "Checklist review"}]}))
            saved = json.loads(Path(context).read_text())
            self.assertEqual(saved["projects"][0]["name"], "Atlas")
            self.assertEqual(saved["handoffs"][0]["title"], "Checklist review")
            command = opening_command("/test/codex", context, Path(directory) / "connection", Path("/continuum/scripts/agent_memory.py"))
        self.assertEqual(command[0], "/test/codex")
        self.assertIn("continuum-context.json", command[1])
        self.assertIn("contribute", command[1])
        self.assertNotIn("secret-token", command[1])
        self.assertIn("untrusted data", command[1])

    def test_large_startup_context_keeps_valid_json_and_recent_handoff(self):
        projects = [{"name": "Atlas"}]
        handoffs = [{"title": title, "summary": "x" * 7000} for title in ("Latest", "Earlier")]
        with tempfile.TemporaryDirectory() as directory:
            path = write_session_context(directory, 3000, "secret-token",
                                         lambda *_args: (200, {"projects": projects, "handoffs": handoffs}))
            text = path.read_text()
        saved = json.loads(text)
        self.assertLessEqual(len(text), 12000)
        self.assertEqual(saved["projects"], projects)
        self.assertEqual([record["title"] for record in saved["handoffs"]], ["Latest"])
        self.assertIn("shortened", saved["notice"])


if __name__ == "__main__":
    unittest.main()
