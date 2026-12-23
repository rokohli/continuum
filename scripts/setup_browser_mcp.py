#!/usr/bin/env python3
"""Configure Playwright MCP and Chrome DevTools MCP for Codex, Claude Code, and Cursor."""

import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile


BROWSER_MCP_SERVERS = {
    "playwright": {
        "command": "npx",
        "args": [
            "-y",
            "@playwright/mcp@latest",
            "--headless",
            "--isolated",
            "--viewport-size=1280x800",
            "--redact-url-params=access_token,code,token,secret",
        ],
    },
    "chrome-devtools": {
        "command": "npx",
        "args": [
            "-y",
            "chrome-devtools-mcp@latest",
            "--headless=true",
            "--isolated=true",
            "--redactNetworkHeaders=true",
            "--usageStatistics=false",
            "--fileNavigations=false",
            "--viewport=1280x800",
        ],
    },
}


def find_executable(name):
    found = shutil.which(name)
    if found:
        return found
    for directory in (
        Path.home() / ".local" / "bin",
        Path("/opt/homebrew/bin"),
        Path("/usr/local/bin"),
    ):
        candidate = directory / name
        if candidate.is_file() and os.access(candidate, os.X_OK):
            return str(candidate)
    return None


def atomic_write_text(path, content, mode=0o600):
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=f".{path.name}.", dir=path.parent)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as stream:
            stream.write(content)
        os.chmod(tmp_name, mode)
        Path(tmp_name).replace(path)
    except OSError:
        Path(tmp_name).unlink(missing_ok=True)
        raise


def update_json_mcp_file(path, servers=BROWSER_MCP_SERVERS, dry_run=False):
    path = Path(path)
    data = {}
    if path.is_file():
        loaded = json.loads(path.read_text(encoding="utf-8"))
        if isinstance(loaded, dict):
            data = loaded
    existing = data.get("mcpServers")
    if not isinstance(existing, dict):
        existing = {}
    changed = False
    for name, spec in servers.items():
        if existing.get(name) != spec:
            existing[name] = spec
            changed = True
    data["mcpServers"] = existing
    if changed and not dry_run:
        mode = path.stat().st_mode & 0o777 if path.exists() else 0o600
        atomic_write_text(path, json.dumps(data, indent=2) + "\n", mode=mode)
    return changed


def configure_codex(codex_bin, servers=BROWSER_MCP_SERVERS, runner=subprocess.run, dry_run=False):
    results = []
    for name, spec in servers.items():
        cmd = [codex_bin, "mcp", "add", name, "--", spec["command"], *spec["args"]]
        if dry_run:
            results.append(("dry-run", name, cmd))
            continue
        runner([codex_bin, "mcp", "remove", name], capture_output=True)
        runner(cmd, check=True, capture_output=True, text=True)
        results.append(("configured", name, cmd))
    return results


def configure_claude(claude_bin, servers=BROWSER_MCP_SERVERS, runner=subprocess.run, dry_run=False):
    results = []
    for name, spec in servers.items():
        cmd = [claude_bin, "mcp", "add", "-s", "user", name, "--", spec["command"], *spec["args"]]
        if dry_run:
            results.append(("dry-run", name, cmd))
            continue
        runner([claude_bin, "mcp", "remove", "-s", "user", name], capture_output=True)
        runner(cmd, check=True, capture_output=True, text=True)
        results.append(("configured", name, cmd))
    return results


def configure_cursor(cursor_path=None, servers=BROWSER_MCP_SERVERS, dry_run=False):
    target = Path(cursor_path) if cursor_path is not None else Path.home() / ".cursor" / "mcp.json"
    changed = update_json_mcp_file(target, servers=servers, dry_run=dry_run)
    status = "dry-run" if dry_run else ("configured" if changed else "unchanged")
    return [(status, name, str(target)) for name in servers]


def check_configs(codex_config=None, claude_config=None, cursor_config=None):
    import tomllib

    status = {}
    codex_path = Path(codex_config) if codex_config else Path.home() / ".codex" / "config.toml"
    if codex_path.is_file():
        codex_data = tomllib.loads(codex_path.read_text(encoding="utf-8"))
        codex_servers = codex_data.get("mcp_servers", {})
        status["codex"] = {k: k in codex_servers for k in BROWSER_MCP_SERVERS}
    else:
        status["codex"] = {k: False for k in BROWSER_MCP_SERVERS}

    claude_path = Path(claude_config) if claude_config else Path.home() / ".claude.json"
    if claude_path.is_file():
        claude_data = json.loads(claude_path.read_text(encoding="utf-8"))
        claude_servers = claude_data.get("mcpServers", {})
        status["claude-code"] = {k: k in claude_servers for k in BROWSER_MCP_SERVERS}
    else:
        status["claude-code"] = {k: False for k in BROWSER_MCP_SERVERS}

    cursor_path = Path(cursor_config) if cursor_config else Path.home() / ".cursor" / "mcp.json"
    if cursor_path.is_file():
        cursor_data = json.loads(cursor_path.read_text(encoding="utf-8"))
        cursor_servers = cursor_data.get("mcpServers", {})
        status["cursor"] = {k: k in cursor_servers for k in BROWSER_MCP_SERVERS}
    else:
        status["cursor"] = {k: False for k in BROWSER_MCP_SERVERS}

    return status


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", help="Check current machine-level browser MCP configuration.")
    parser.add_argument("--dry-run", action="store_true", help="Print actions without modifying configuration files.")
    parser.add_argument("--agent", choices=("all", "codex", "claude-code", "cursor"), default="all")
    args = parser.parse_args(argv)

    if args.check:
        report = check_configs()
        print(json.dumps(report, indent=2))
        missing = [
            f"{agent}:{srv}"
            for agent, srvs in report.items()
            for srv, ok in srvs.items()
            if not ok
        ]
        return 1 if missing else 0

    summary = {}
    if args.agent in ("all", "codex"):
        codex_bin = find_executable("codex")
        if codex_bin:
            summary["codex"] = [r[:2] for r in configure_codex(codex_bin, dry_run=args.dry_run)]
        else:
            summary["codex"] = [("skipped", "codex binary not found")]

    if args.agent in ("all", "claude-code"):
        claude_bin = find_executable("claude")
        if claude_bin:
            summary["claude-code"] = [r[:2] for r in configure_claude(claude_bin, dry_run=args.dry_run)]
        else:
            summary["claude-code"] = [("skipped", "claude binary not found")]

    if args.agent in ("all", "cursor"):
        summary["cursor"] = [r[:2] for r in configure_cursor(dry_run=args.dry_run)]

    print(json.dumps(summary, indent=2))
    return 0


if __name__ == "__main__":
    sys.exit(main())
