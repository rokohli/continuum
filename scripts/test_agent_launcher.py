import hashlib
import http.client
import json
from pathlib import Path
import tempfile
from threading import Thread
import unittest
from unittest.mock import Mock, patch

from agent_launcher import configure_mcp, launcher_server, scan_host_folders, snapshot_host_folders, sync_watched_folders, watch_host_folders
from agent_memory import register_mcp_server
from agent_memory import opening_command, register_mcp_server, write_persistent_connection, write_session_context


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

    def test_persistent_mcp_configuration_writes_private_connection_and_registers_cli(self):
        calls = []

        def fake_run(cmd, **kwargs):
            calls.append((cmd, kwargs))

        with tempfile.TemporaryDirectory() as directory:
            conn_path = configure_mcp("codex", "/opt/homebrew/bin/codex", "secret-token", 3000, directory=directory, runner=fake_run)
            saved = json.loads(conn_path.read_text())
            self.assertEqual(saved["token"], "secret-token")
            self.assertEqual(saved["port"], 3000)
            self.assertEqual(saved["agent"], "codex")
            self.assertEqual(saved["scope"], "all-projects")
            self.assertEqual(conn_path.stat().st_mode & 0o777, 0o600)
            self.assertEqual(calls[0][0], ["/opt/homebrew/bin/codex", "mcp", "remove", "continuum"])
            self.assertEqual(calls[1][0][:4], ["/opt/homebrew/bin/codex", "mcp", "add", "continuum"])
            self.assertIn("--connection", calls[1][0])
            self.assertIn(str(conn_path), calls[1][0])

            calls.clear()
            claude_conn = write_persistent_connection("claude-code", 3000, "claude-token", directory=directory)
            register_mcp_server("claude-code", "/usr/local/bin/claude", claude_conn, runner=fake_run)
            self.assertEqual(calls[0][0], ["/usr/local/bin/claude", "mcp", "remove", "-s", "user", "continuum"])
            self.assertEqual(calls[1][0][:7], ["/usr/local/bin/claude", "mcp", "add", "-s", "user", "continuum", "--"])

    def test_default_launcher_server_configures_mcp_without_terminal(self):
        with tempfile.TemporaryDirectory() as directory:
            with patch("agent_launcher.request", return_value=(200, {"agent": "claude-code", "scope": "all-projects"})):
                with patch("agent_launcher.configure_mcp", return_value=Path(directory) / "claude-code.json") as mock_mcp:
                    with launcher_server(3000, {"claude-code": "/test/claude"}, port=0) as server:
                        worker = Thread(target=server.serve_forever)
                        worker.start()
                        try:
                            conn = http.client.HTTPConnection("127.0.0.1", server.server_port, timeout=5)
                            conn.request("POST", "/prepare", json.dumps({"agent": "claude-code"}), {
                                "Origin": "http://localhost:3000", "Content-Type": "application/json",
                            })
                            prep = json.loads(conn.getresponse().read())
                            conn.request("POST", "/launch", json.dumps(prep), {
                                "Origin": "http://localhost:3000", "Content-Type": "application/json",
                            })
                            res = json.loads(conn.getresponse().read())
                            conn.close()
                            self.assertTrue(res["configured"])
                            self.assertEqual(res["method"], "mcp")
                            self.assertTrue(res["connectionFile"].endswith("claude-code.json"))
                            mock_mcp.assert_called_once()
                        finally:
                            server.shutdown()
                            worker.join()

    def test_scan_host_folders_skips_hidden_symlinks_and_unchanged_checkpoints(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory).resolve()
            notes = root / "notes"
            notes.mkdir()
            (notes / ".hidden.md").write_text("hidden")
            (notes / "skip.bin").write_bytes(b"\x00\x01")
            doc = notes / "roadmap.md"
            doc.write_text("# Roadmap\nUse Mac folders.")
            secret = root / "secret"
            secret.mkdir()
            (secret / "key.txt").write_text("secret")
            (notes / "link").symlink_to(secret)

            first = scan_host_folders([str(notes)])
            self.assertEqual(first["folders"], [str(notes)])
            self.assertEqual(first["keepPaths"], [str(doc)])
            self.assertEqual(len(first["files"]), 1)
            self.assertEqual(first["files"][0]["path"], str(doc))

            st = doc.stat()
            digest_hex = hashlib.sha256(doc.read_bytes()).hexdigest()
            cursor = {str(doc): f"v2-{digest_hex}:{st.st_mtime_ns}:1"}
            second = scan_host_folders([str(notes)], cursor=cursor)
            self.assertEqual(second["files"], [])
            self.assertEqual(second["keepPaths"], [str(doc)])

            with self.assertRaises(ValueError):
                scan_host_folders([str(notes), str(notes / "sub")])

    def test_scan_host_folders_fast_stat_binary_oversized_and_keep_paths(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory).resolve()
            notes = root / "notes"
            notes.mkdir()
            good = notes / "guide.md"
            good.write_text("# Guide\nHello world.")
            binary_txt = notes / "binary.txt"
            binary_txt.write_bytes(b"hello\x00world")
            empty_md = notes / "empty.md"
            empty_md.write_text("   \n\t  ")
            bad_json = notes / "broken.json"
            bad_json.write_text("{not valid json")
            oversized_txt = notes / "huge.txt"
            oversized_txt.write_text("x" * ((256 << 10) + 10))
            outside = root / "outside.md"
            outside.write_text("secret")
            (notes / "sym.md").symlink_to(outside)

            first = scan_host_folders([str(notes)])
            self.assertEqual(first["keepPaths"], [str(good)])
            self.assertEqual([f["path"] for f in first["files"]], [str(good)])
            self.assertEqual(first["skipped"], 4)

            st = good.stat()
            digest_hex = hashlib.sha256(good.read_bytes()).hexdigest()
            cursor = {str(good): f"v2-{digest_hex}:{st.st_mtime_ns}:{st.st_size}:1"}
            orig_read_bytes = Path.read_bytes
            reads = []

            def tracking_read_bytes(self):
                reads.append(self)
                return orig_read_bytes(self)

            with patch.object(Path, "read_bytes", tracking_read_bytes):
                second = scan_host_folders([str(notes)], cursor=cursor)
            self.assertNotIn(good, reads)
            self.assertEqual(second["files"], [])
            self.assertEqual(second["keepPaths"], [str(good)])

            good.unlink()
            after_delete = scan_host_folders([str(notes)], cursor=cursor)
            self.assertEqual(after_delete["keepPaths"], [])
            self.assertEqual(after_delete["files"], [])

            with self.assertRaises(ValueError):
                scan_host_folders(["/"])

    def test_watch_host_folders_debounces_and_syncs_changes(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory).resolve()
            notes = root / "notes"
            notes.mkdir()
            doc = notes / "plan.md"
            doc.write_text("# Plan\nv1")
            (notes / ".hidden.md").write_text("ignore")
            secret = root / "secret.md"
            secret.write_text("secret")
            (notes / "link.md").symlink_to(secret)

            # Lightweight snapshot never reads file bytes.
            with patch.object(Path, "read_bytes", side_effect=AssertionError("snapshot must not read bytes")):
                norm, snap = snapshot_host_folders([str(notes)])
            self.assertEqual(norm, [str(notes)])
            self.assertEqual(list(snap.keys()), [str(doc)])

            now = [0.0]
            events = []

            def fake_sleep(dt):
                now[0] += dt
                # Burst edits across cycles 1 and 2; cycle 3 is quiet past debounce.
                if now[0] == 1.0:
                    doc.write_text("# Plan\nv2 updated")
                elif now[0] == 2.0:
                    (notes / "renamed.md").write_text("# Renamed")
                    doc.unlink()

            watch_host_folders(
                [str(notes)],
                on_change=lambda folders: events.append((now[0], folders)),
                interval=1.0,
                debounce=1.5,
                max_cycles=5,
                sleep_fn=fake_sleep,
                clock_fn=lambda: now[0],
            )
            self.assertEqual(len(events), 1)
            self.assertEqual(events[0], (4.0, [str(notes)]))

            # sync_watched_folders sends host-state cursor and prune + keepPaths.
            calls = []

            def fake_http(port, method, path, headers, body=None):
                calls.append((port, method, path, headers.get("Origin"), json.loads(body) if body else None))
                if method == "GET":
                    return 200, {"hostSync": True, "cursor": {}}
                return 200, {"connected": True, "indexed": 1, "skipped": 0}

            summary = sync_watched_folders([str(notes)], 3022, "c" * 43, http_request=fake_http)
            self.assertEqual(summary["uploaded"], 1)
            self.assertEqual(summary["keepPaths"], 1)
            self.assertEqual(calls[0][2], "/api/connections/files/host-state")
            self.assertEqual(calls[1][2], "/api/connections/files/host-sync")
            self.assertEqual(calls[1][3], "http://localhost:3022")
            self.assertTrue(calls[1][4]["prune"])
            self.assertEqual(calls[1][4]["keepPaths"], [str(notes / "renamed.md")])

    def test_cursor_mcp_registration_preserves_existing_servers_and_launches(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            cursor_mcp = root / "mcp.json"
            cursor_mcp.write_text(json.dumps({"mcpServers": {"omnigent": {"command": "uv"}}}))
            conn_file = root / "cursor.json"
            calls = []
            register_mcp_server(
                "cursor",
                "/test/agent",
                conn_file,
                runner=lambda cmd, **kwargs: calls.append(cmd),
                cursor_mcp_path=cursor_mcp,
            )
            saved = json.loads(cursor_mcp.read_text())
            self.assertIn("omnigent", saved["mcpServers"])
            self.assertEqual(
                saved["mcpServers"]["continuum"]["args"][-2:],
                ["--connection", str(conn_file)],
            )
            self.assertEqual(calls, [["/test/agent", "mcp", "enable", "continuum"]])

            with patch("agent_launcher.request", return_value=(200, {"agent": "cursor", "scope": "all-projects"})):
                with patch("agent_launcher.configure_mcp", return_value=conn_file) as mock_mcp:
                    with launcher_server(3000, {}, port=0) as server:
                        worker = Thread(target=server.serve_forever)
                        worker.start()
                        try:
                            conn = http.client.HTTPConnection("127.0.0.1", server.server_port, timeout=5)
                            conn.request("POST", "/prepare", json.dumps({"agent": "cursor"}), {
                                "Origin": "http://localhost:3000", "Content-Type": "application/json",
                            })
                            prep = json.loads(conn.getresponse().read())
                            conn.request("POST", "/launch", json.dumps(prep), {
                                "Origin": "http://localhost:3000", "Content-Type": "application/json",
                            })
                            res = json.loads(conn.getresponse().read())
                            conn.close()
                            self.assertTrue(res["configured"])
                            self.assertTrue(res["connectionFile"].endswith("cursor.json"))
                            mock_mcp.assert_called_once()
                        finally:
                            server.shutdown()
                            worker.join()


if __name__ == "__main__":
    unittest.main()
