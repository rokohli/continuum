#!/usr/bin/env python3
"""Draft and run a private, owner-reviewed evaluation against a loopback API."""

import argparse
from datetime import datetime
import getpass
import http.cookiejar
import json
import math
import os
from pathlib import Path
import re
import sys
import time
from urllib.error import HTTPError, URLError
from urllib.parse import urlsplit
from urllib.request import (
    HTTPCookieProcessor, HTTPRedirectHandler, ProxyHandler, Request, build_opener,
)
from uuid import UUID


STATUSES = {"supported", "partial", "conflicting", "unsupported", "no_sources", "ambiguous"}
SUPPORTED = {"supported", "partial", "conflicting"}
ABSTAINED = {"unsupported", "no_sources", "ambiguous"}


def uuid(value):
    return str(UUID(value))


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


class LocalAPI:
    def __init__(self, base, origin):
        url = urlsplit(base)
        if (url.scheme != "http" or url.hostname not in {"127.0.0.1", "::1", "localhost"}
                or url.username or url.password or url.query or url.fragment
                or url.path not in {"", "/"}):
            raise ValueError("The API must be a loopback HTTP origin")
        self.base = base.rstrip("/") + "/api/"
        self.origin = origin
        self.opener = build_opener(ProxyHandler({}), NoRedirect(), HTTPCookieProcessor(http.cookiejar.CookieJar()))
        self.session = os.environ.get("CONTINUUM_EVAL_SESSION", "")
        if self.session and not re.fullmatch(r"[A-Za-z0-9_-]{43}", self.session):
            raise ValueError("Invalid local session token")
        if not self.session:
            self.request("auth/login", {"email": input("Continuum email: "), "password": getpass.getpass()})

    def request(self, path, data=None):
        headers = {"Origin": self.origin, "Content-Type": "application/json"}
        if self.session:
            headers["Cookie"] = f"continuum_session={self.session}"
        payload = None if data is None else json.dumps(data).encode()
        request = Request(self.base + path, headers=headers, data=payload)
        with self.opener.open(request, timeout=45) as response:
            return json.load(response)


def private_path(name, suffix):
    if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}", name):
        raise ValueError("Use a short name containing letters, digits, underscores, or hyphens")
    root = Path.cwd() / ".continuum" / "evals"
    if root.is_symlink() or root.parent.is_symlink():
        raise ValueError("The private evaluation directory cannot be a symlink")
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    if root.stat().st_mode & 0o077:
        raise ValueError("Set .continuum/evals permissions to 0700")
    return root / f"{name}.{suffix}.json"


def write_private(path, data):
    flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW
    with os.fdopen(os.open(path, flags, 0o600), "w") as out:
        json.dump(data, out, ensure_ascii=False, indent=2)
        out.write("\n")


def draft(api, args):
    scope = {"conversations": [uuid(i) for i in args.conversation or []]}
    if len(scope["conversations"]) > 20:
        raise ValueError("Select up to 20 conversations")
    sources = {}
    if args.project:
        scope["entity"] = uuid(args.project)
        project = api.request("projects/" + scope["entity"])
        for event in project["events"]:
            sources.setdefault(event["source"], (event["title"], event["statement"] or event["body"]))
    for conversation_id in scope["conversations"]:
        conversation = api.request("import-conversations/" + conversation_id)
        for item in conversation["messages"]:
            if (item.get("metadata") or {}).get("Role", "").lower() in {"user", "summary"}:
                sources[item["id"]] = (conversation["title"], item["body"])
    cases = []
    for source_id, (title, passage) in sources.items():
        lines = [line.strip() for line in passage.splitlines() if line.strip()]
        if not lines:
            continue
        statement = next((line for line in lines if re.search(
            r"\b(decid(?:ed|e)|chose|agree[ds]?|reject(?:ed)?|shipped|because|block\w*)\b", line, re.I
        )), lines[0])
        quote = re.split(r"(?<=[.!?])\s+", statement, maxsplit=1)[0][:500]
        topic = title.strip()[:160] or "this topic"
        if re.search(r"\b(decided|chose|agreed|rejected)\b", quote, re.I):
            question = f"What decision was recorded about {topic}?"
        elif re.search(r"\b(shipped|block\w*)\b", quote, re.I):
            question = f"What progress or blockers were recorded for {topic}?"
        else:
            question = f"What do the records say about {topic}?"
        duplicate = any(c["question"] == question and c["expected_answer"] == quote for c in cases)
        if not duplicate:
            cases.append({"question": question, "expected_status": "supported", "expected_answer": quote,
                          "source_ids": [source_id], "reviewed": False})
        if len(cases) >= 20:
            break
    if not cases:
        raise ValueError("The selected scope has no eligible indexed passages")
    return {"scope": scope, "cases": cases}


def reviewed_cases(path):
    if path.is_symlink() or path.stat().st_mode & 0o077:
        raise ValueError("Use a regular private labels file with permissions 0600")
    labels = json.loads(path.read_text())
    scope = labels["scope"]
    conversations = list(dict.fromkeys(uuid(i) for i in scope.get("conversations", [])))
    entity = uuid(scope["entity"]) if scope.get("entity") else None
    if bool(conversations) == bool(entity) or len(conversations) > 20:
        raise ValueError("Select one project or up to 20 conversations")
    cases = labels["cases"]
    if not 1 <= len(cases) <= 100:
        raise ValueError("Review between 1 and 100 cases")
    for index, case in enumerate(cases, 1):
        status, ids = case["expected_status"], case["source_ids"]
        if (case.get("reviewed") is not True or not 0 < len(case["question"].strip().encode()) <= 1000
                or not case["expected_answer"].strip() or status not in STATUSES
                or (status in SUPPORTED and not ids)):
            raise ValueError(f"Case {index} needs reviewed labels, including expected sources for supported claims")
        case["source_ids"] = sorted({uuid(i) for i in ids})
        for bound in ("from", "to"):
            raw = case.get(bound)
            if raw not in (None, ""):
                datetime.fromisoformat(raw.replace("Z", "+00:00"))
    return {"entity": entity or "", "conversations": conversations}, cases


def percentile(values, fraction):
    if not values:
        return 0.0
    ordered = sorted(values)
    index = min(len(ordered) - 1, max(0, math.ceil(len(ordered) * fraction) - 1))
    return round(ordered[index], 2)


def run(api, scope, cases):
    results = []
    positive_labels = 0
    recalled_labels = 0
    cited_total = 0
    cited_relevant = 0
    status_matches = 0
    negative_cases = 0
    abstained = 0
    leakage_count = 0
    latencies = []
    expected_entity = scope.get("entity") or ""
    for case in cases:
        payload = scope | {
            "question": case["question"], "cloudConsent": False, "diagnostics": True,
        }
        for bound in ("from", "to"):
            if case.get(bound):
                payload[bound] = case[bound]
        started = time.monotonic()
        response = api.request("memory/search", payload)
        latency_ms = round((time.monotonic() - started) * 1000, 2)
        latencies.append(latency_ms)
        retrieved = {source["id"] for source in response.pop("results")}
        citations = response["citations"]
        cited = {source["id"] for source in citations}
        labeled = set(case["source_ids"])
        if labeled:
            positive_labels += len(labeled)
            recalled_labels += len(labeled & retrieved)
        else:
            negative_cases += 1
            if not citations and response["status"] in ABSTAINED:
                abstained += 1
        cited_total += len(citations)
        cited_relevant += sum(1 for source in citations if source["id"] in labeled)
        status_match = response["status"] == case["expected_status"]
        if status_match:
            status_matches += 1
        case_entity = case.get("expected_project") or expected_entity
        if case_entity:
            if any("projects" not in source for source in citations):
                raise ValueError("Search diagnostics did not return citation project associations")
            if any(source["projects"] and case_entity not in source["projects"] for source in citations):
                leakage_count += 1
        results.append({
            "labels": case, "answer": response, "latency_ms": latency_ms,
            "checks": {"status_matches": status_match,
                       "missing_labeled_retrieval": sorted(labeled - retrieved),
                       "missing_labeled_citations": sorted(labeled - cited),
                       "additional_citations": sorted(cited - labeled)},
            "review": {"answer_correct": None, "citations_support_claims": None, "incorrect_conclusions": ""},
        })
    summary = {
        "cases": len(cases),
        "positive_cases": len(cases) - negative_cases,
        "negative_cases": negative_cases,
        "retrieval_recall_at_k": round(recalled_labels / positive_labels, 4) if positive_labels else None,
        "citation_precision": round(cited_relevant / cited_total, 4) if cited_total else None,
        "status_accuracy": round(status_matches / len(cases), 4) if cases else 0.0,
        "abstention_rate": round(abstained / negative_cases, 4) if negative_cases else None,
        "leakage_count": leakage_count,
        "latency_p50_ms": percentile(latencies, 0.50),
        "latency_p95_ms": percentile(latencies, 0.95),
    }
    return {"scope": scope, "summary": summary, "cases": results}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--api", default="http://127.0.0.1:8187")
    parser.add_argument("--origin", default="http://localhost:3000")
    commands = parser.add_subparsers(dest="command", required=True)
    generate = commands.add_parser("draft")
    generate.add_argument("name")
    selection = generate.add_mutually_exclusive_group(required=True)
    selection.add_argument("--conversation", action="append")
    selection.add_argument("--project")
    evaluate = commands.add_parser("run")
    evaluate.add_argument("name")
    evaluate.add_argument("--report", required=True)
    args = parser.parse_args()
    try:
        labels = private_path(args.name, "labels")
        if args.command == "draft":
            destination = labels
            result = draft(LocalAPI(args.api, args.origin), args)
        else:
            scope, cases = reviewed_cases(labels)
            destination = private_path(args.report, "report")
            if destination.exists():
                raise ValueError("A report with that name already exists")
            result = run(LocalAPI(args.api, args.origin), scope, cases)
        write_private(destination, result)
        print(f"Saved {len(result['cases'])} cases to {destination}")
    except HTTPError as error:
        sys.exit(f"Local API returned HTTP {error.code}")
    except (URLError, OSError, ValueError, TypeError, KeyError) as error:
        if type(error) is ValueError:
            sys.exit(str(error))
        sys.exit(f"Evaluation failed ({type(error).__name__})")


if __name__ == "__main__":
    main()
