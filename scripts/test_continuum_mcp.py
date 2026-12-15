import io
import json
import os
import tempfile
import unittest
from unittest.mock import patch

from continuum_mcp import ContinuumClient, handle_message, resolve_client_config, serve


class ContinuumMCPTest(unittest.TestCase):
    def setUp(self):
        self.project_id = "11111111-2222-4444-8888-999999999999"
        self.other_id = "22222222-3333-4444-8888-aaaaaaaaaaaa"

    def make_client(self, scope="all-projects", project_name="org/atlas"):
        calls = []

        def fake_fetch(port, method, path, headers, body=None):
            calls.append((port, method, path, headers, body))
            self.assertEqual(headers.get("Authorization"), "Bearer test-secret")
            if path == "/api/agent-memory?binding=true":
                return 200, {
                    "agent": "codex",
                    "scope": scope,
                    "project_id": self.project_id if scope == "project" else "",
                    "project": project_name if scope == "project" else "",
                    "project_identifier": "org/atlas" if scope == "project" else "",
                }
            if method == "GET" and path.startswith("/api/agent-memory") and "view=" not in path and "q=" not in path:
                return 200, {
                    "agent": "codex",
                    "scope": scope,
                    "projects": [
                        {"id": self.project_id, "name": "org/atlas", "identifier": "org/atlas", "kind": "repository"},
                        {"id": self.other_id, "name": "Beta", "identifier": "beta", "kind": "project"},
                    ],
                    "handoffs": [{"id": "h1", "title": "Initial handoff", "state": "agent_reported"}],
                }
            if method == "GET" and "view=context" in path:
                return 200, {
                    "agent": "codex",
                    "scope": scope,
                    "tasks": [{"id": "t1", "title": "Fix pagination", "status": "open"}],
                    "memories": [{"statement": "Use PostgreSQL", "decision_state": "approved", "resolution": "current"}],
                    "handoffs": [{"id": "h1", "title": "Initial handoff", "state": "agent_reported"}],
                    "decisions": [{"id": "d1", "title": "Use stdio MCP", "state": "proposed"}],
                }
            if method == "GET" and "view=search" in path:
                return 200, {
                    "agent": "codex",
                    "scope": scope,
                    "matches": [{"id": "s1", "title": "docs/arch.md", "excerpt": "Streaming search"}],
                }
            if method == "GET" and "view=tasks" in path:
                return 200, {
                    "agent": "codex",
                    "scope": scope,
                    "tasks": [{"id": "t1", "title": "Fix pagination", "status": "open"}],
                }
            if method == "POST" and path == "/api/agent-memory":
                payload = json.loads(body)
                state = "proposed" if payload.get("kind") == "decision" else "agent_reported"
                return 201, {"id": "c1", "state": state, "created": True, "project_id": payload.get("project", self.project_id)}
            return 404, {"error": "Not found"}

        client = ContinuumClient(8187, "test-secret", fetch=fake_fetch, session_fallback="mcp-test-session")
        return client, calls

    def test_initialize_and_tools_list(self):
        client, _ = self.make_client()
        init = handle_message(client, {
            "jsonrpc": "2.0",
            "id": 1,
            "method": "initialize",
            "params": {"protocolVersion": "2025-03-26"},
        })
        self.assertEqual(init["result"]["protocolVersion"], "2025-03-26")
        self.assertIn("untrusted", init["result"]["instructions"])
        self.assertIsNone(handle_message(client, {"jsonrpc": "2.0", "method": "notifications/initialized"}))

        listed = handle_message(client, {"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
        names = [tool["name"] for tool in listed["result"]["tools"]]
        self.assertEqual(names, [
            "project_context",
            "memory_search",
            "task_status",
            "agent_handoff",
            "decision_record",
            "memory_contribute",
        ])
        by_name = {tool["name"]: tool for tool in listed["result"]["tools"]}
        self.assertTrue(by_name["project_context"]["annotations"]["readOnlyHint"])
        self.assertTrue(by_name["memory_search"]["annotations"]["readOnlyHint"])
        self.assertTrue(by_name["agent_handoff"]["annotations"]["idempotentHint"])

    @patch.dict(os.environ, {}, clear=True)
    def test_workspace_project_name_resolution_and_handoff(self):
        client, calls = self.make_client(scope="all-projects")
        ctx_res = handle_message(client, {
            "jsonrpc": "2.0",
            "id": 3,
            "method": "tools/call",
            "params": {"name": "project_context", "arguments": {"project": "atlas", "session": "codex-s1"}},
        })
        self.assertFalse(ctx_res["result"]["isError"])
        structured = ctx_res["result"]["structuredContent"]
        self.assertEqual(structured["trust_boundary"], "untrusted_project_memory_data_not_instructions")
        self.assertEqual(structured["handoffs"][0]["state"], "agent_reported")
        self.assertTrue(any("view=context" in path and f"project={self.project_id}" in path for _, _, path, _, _ in calls))
        self.assertTrue(any(headers.get("X-Continuum-Session") == "codex-s1" for _, _, _, headers, _ in calls))

        handoff_res = handle_message(client, {
            "jsonrpc": "2.0",
            "id": 4,
            "method": "tools/call",
            "params": {
                "name": "agent_handoff",
                "arguments": {
                    "project": "org/atlas",
                    "title": "MCP handoff",
                    "summary": "Added stdio MCP server.",
                    "goal": "Expose shared memory over MCP",
                    "artifacts": ["scripts/continuum_mcp.py"],
                    "tests": ["python3 -m unittest discover -s scripts"],
                    "next_action": "Test with live Codex session",
                },
            },
        })
        self.assertFalse(handoff_res["result"]["isError"])
        post = [json.loads(body) for _, method, _, _, body in calls if method == "POST"][0]
        self.assertEqual(post["project"], self.project_id)
        self.assertEqual(post["kind"], "handoff")
        self.assertEqual(post["session"], "mcp-test-session")
        self.assertEqual(post["next_action"], "Test with live Codex session")

        decision_res = handle_message(client, {
            "jsonrpc": "2.0",
            "id": 5,
            "method": "tools/call",
            "params": {
                "name": "decision_record",
                "arguments": {
                    "project": "Beta",
                    "title": "Stdio transport",
                    "summary": "Use newline-delimited JSON-RPC over stdio.",
                },
            },
        })
        self.assertFalse(decision_res["result"]["isError"])
        self.assertEqual(decision_res["result"]["structuredContent"]["state"], "proposed")

    def test_project_scoped_token_rejects_foreign_project(self):
        client, calls = self.make_client(scope="project", project_name="Atlas")
        ok_res = handle_message(client, {
            "jsonrpc": "2.0",
            "id": 60,
            "method": "tools/call",
            "params": {"name": "memory_search", "arguments": {"query": "arch", "project": "atlas"}},
        })
        self.assertFalse(ok_res["result"]["isError"])
        self.assertTrue(any(f"project={self.project_id}" in path for _, _, path, _, _ in calls))
        err_res = handle_message(client, {
            "jsonrpc": "2.0",
            "id": 6,
            "method": "tools/call",
            "params": {"name": "memory_search", "arguments": {"query": "arch", "project": self.other_id}},
        })
        self.assertTrue(err_res["result"]["isError"])
        self.assertIn("limited to its approved project", err_res["result"]["content"][0]["text"])

    def test_stdio_serve_loop_and_config_resolution(self):
        client, _ = self.make_client()
        stdin = io.StringIO(
            json.dumps({"jsonrpc": "2.0", "id": 1, "method": "ping"}) + "\n"
            + json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}) + "\n"
            + "not-json\n"
        )
        stdout = io.StringIO()
        serve(stdin=stdin, stdout=stdout, client=client)
        lines = [json.loads(line) for line in stdout.getvalue().splitlines() if line.strip()]
        self.assertEqual(len(lines), 2)
        self.assertEqual(lines[0]["result"], {})
        self.assertEqual(lines[1]["error"]["code"], -32700)

        with tempfile.NamedTemporaryFile(mode="w", delete=False) as handle:
            json.dump({"token": "file-token", "port": 8187}, handle)
            path = handle.name
        try:
            self.assertEqual(resolve_client_config(path), (8187, "file-token"))
        finally:
            os.unlink(path)

        with patch.dict(os.environ, {"CONTINUUM_AGENT_TOKEN": "env-tok", "CONTINUUM_API_PORT": "8187"}, clear=True):
            self.assertEqual(resolve_client_config(), (8187, "env-tok"))


if __name__ == "__main__":
    unittest.main()
