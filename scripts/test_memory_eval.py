import json
import os
from pathlib import Path
import tempfile
import unittest

import memory_eval


class StubAPI:
    def __init__(self, responses):
        self.responses = list(responses)
        self.calls = []

    def request(self, path, data=None):
        self.calls.append((path, data))
        return self.responses.pop(0)


class MemoryEvalTests(unittest.TestCase):
    def test_reviewed_cases_validates_dates_and_run_computes_summary(self):
        project_id = "11111111-1111-1111-1111-111111111111"
        source_a = "22222222-2222-2222-2222-222222222222"
        source_b = "33333333-3333-3333-3333-333333333333"
        with tempfile.TemporaryDirectory() as tmp:
            labels = Path(tmp) / "suite.labels.json"
            labels.write_text(json.dumps({
                "scope": {"entity": project_id},
                "cases": [
                    {
                        "question": "Which ledger mode did we choose?",
                        "expected_status": "supported",
                        "expected_answer": "SQLite WAL mode.",
                        "source_ids": [source_a],
                        "from": "2025-03-01T00:00:00Z",
                        "to": "2025-04-01T00:00:00Z",
                        "reviewed": True,
                    },
                    {
                        "question": "What is our secret PIN?",
                        "expected_status": "no_sources",
                        "expected_answer": "No recorded evidence.",
                        "source_ids": [],
                        "reviewed": True,
                    },
                ],
            }))
            os.chmod(labels, 0o600)
            scope, cases = memory_eval.reviewed_cases(labels)

        self.assertEqual(scope, {"entity": project_id, "conversations": []})
        self.assertEqual(cases[0]["from"], "2025-03-01T00:00:00Z")

        api = StubAPI([
            {
                "status": "supported",
                "results": [{"id": source_a}, {"id": source_b}],
                "citations": [
                    {"id": source_a, "projects": [project_id]},
                    {"id": source_b, "projects": ["44444444-4444-4444-4444-444444444444"]},
                ],
            },
            {
                "status": "no_sources",
                "results": [],
                "citations": [],
            },
        ])
        report = memory_eval.run(api, scope, cases)
        self.assertEqual(api.calls[0][1]["from"], "2025-03-01T00:00:00Z")
        self.assertEqual(api.calls[0][1]["to"], "2025-04-01T00:00:00Z")
        self.assertNotIn("from", api.calls[1][1])
        self.assertEqual(report["summary"]["cases"], 2)
        self.assertEqual(report["summary"]["retrieval_recall_at_k"], 1.0)
        self.assertEqual(report["summary"]["citation_precision"], 0.5)
        self.assertEqual(report["summary"]["status_accuracy"], 1.0)
        self.assertEqual(report["summary"]["abstention_rate"], 1.0)
        self.assertEqual(report["summary"]["leakage_count"], 1)

    def test_reviewed_cases_rejects_bad_timestamp(self):
        with tempfile.TemporaryDirectory() as tmp:
            labels = Path(tmp) / "bad.labels.json"
            labels.write_text(json.dumps({
                "scope": {"entity": "11111111-1111-1111-1111-111111111111"},
                "cases": [{
                    "question": "Check date validation",
                    "expected_status": "no_sources",
                    "expected_answer": "None",
                    "source_ids": [],
                    "from": "not-a-date",
                    "reviewed": True,
                }],
            }))
            os.chmod(labels, 0o600)
            with self.assertRaises(ValueError):
                memory_eval.reviewed_cases(labels)

    def test_run_requires_citation_project_associations_for_scoped_eval(self):
        api = StubAPI([{
            "status": "supported",
            "results": [{"id": "22222222-2222-2222-2222-222222222222"}],
            "citations": [{"id": "22222222-2222-2222-2222-222222222222"}],
        }])
        with self.assertRaisesRegex(ValueError, "project associations"):
            memory_eval.run(
                api,
                {"entity": "11111111-1111-1111-1111-111111111111", "conversations": []},
                [{"question": "Which ledger mode?", "expected_status": "supported",
                  "expected_answer": "SQLite WAL mode.", "source_ids": ["22222222-2222-2222-2222-222222222222"],
                  "reviewed": True}],
            )


if __name__ == "__main__":
    unittest.main()
