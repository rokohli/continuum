#!/usr/bin/env python3
"""Launch a connected Continuum agent in macOS Terminal."""

import argparse
import base64
import hashlib
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
import os
from pathlib import Path
import plistlib
import secrets
import shlex
import shutil
import stat
import subprocess
import sys
import tempfile
import time

from agent_memory import (
    find_agent_executable,
    local_port,
    opening_command,
    register_mcp_server,
    request,
    write_persistent_connection,
    write_session_context,
)

AGENTS = {"codex": "codex", "claude-code": "claude", "cursor": "agent"}
LABEL = "org.continuum.agent-launcher"
PORT = 8319
SCRIPT = Path(__file__).resolve()
REPO_ROOT = SCRIPT.parent.parent
RUNNER_HOST = REPO_ROOT / "runner" / "host.mjs"
LOCAL_FILE_EXTS = {
    ".txt", ".log", ".csv", ".md", ".markdown", ".pdf", ".json",
    ".go", ".py", ".js", ".jsx", ".ts", ".tsx", ".rs", ".java",
    ".kt", ".swift", ".c", ".h", ".cpp", ".cs", ".rb", ".php", ".sql", ".sh",
}
MAX_FILE_BYTES = 8 << 20
MAX_TEXT_BYTES = 256 << 10
MAX_SCAN_BYTES = 128 << 20
MAX_ENTRIES = 10000


def _parse_cursor_stats(checkpoint):
    """Return (prefix, mtime_ns, size, has_size, count) matching Go FileCheckpointStats."""
    if not isinstance(checkpoint, str) or ":" not in checkpoint:
        return "", 0, 0, False, 0
    prefix, raw_count = checkpoint.rsplit(":", 1)
    try:
        count = int(raw_count)
    except ValueError:
        count = 0
    if not prefix.startswith("v2-"):
        return prefix, 0, 0, False, count
    parts = prefix.split(":")
    if len(parts) == 2:
        try:
            return parts[0], int(parts[1]), 0, False, count
        except ValueError:
            return prefix, 0, 0, False, count
    if len(parts) == 3:
        try:
            mtime_ns = int(parts[1])
            size = int(parts[2])
        except ValueError:
            return prefix, 0, 0, False, count
        if size < 0:
            return prefix, 0, 0, False, count
        return parts[0], mtime_ns, size, True, count
    return prefix, 0, 0, False, count


def pick_mac_folder(prompt="Choose a folder for Continuum"):
    if sys.platform != "darwin":
        raise RuntimeError("Native folder picker requires macOS.")
    script = f'POSIX path of (choose folder with prompt {json.dumps(prompt)})'
    proc = subprocess.run(
        ["/usr/bin/osascript", "-e", script],
        capture_output=True, text=True, timeout=115,
    )
    if proc.returncode != 0:
        if "-128" in (proc.stderr or ""):
            return None
        raise RuntimeError(proc.stderr.strip() or "Could not open the folder picker.")
    chosen = proc.stdout.strip().rstrip("/")
    return chosen or None


def _normalize_host_folders(folders):
    if not isinstance(folders, list) or not (1 <= len(folders) <= 32):
        raise ValueError("Choose 1 to 32 folders.")
    normalized = []
    for raw in folders:
        if not isinstance(raw, str) or not raw.strip():
            raise ValueError("Invalid folder path.")
        p = Path(raw.strip()).expanduser().resolve()
        if not p.is_dir():
            raise ValueError(f"Folder not found: {raw}")
        s = str(p).rstrip("/")
        if not s:
            raise ValueError("Choose a narrower folder.")
        if any(s == prev or s.startswith(prev + "/") or prev.startswith(s + "/") for prev in normalized):
            raise ValueError("Selected folders cannot overlap.")
        normalized.append(s)
    return normalized


def _iter_host_files(normalized):
    """Yield (path_str, full_path, ext, stat_result) for eligible regular files without reading bytes."""
    entries = 0
    for folder in normalized:
        for root, dirs, files in os.walk(folder, followlinks=False):
            dirs[:] = sorted(d for d in dirs if not d.startswith(".") and not Path(root, d).is_symlink())
            for name in sorted(files):
                if name.startswith("."):
                    continue
                entries += 1
                if entries > MAX_ENTRIES:
                    raise ValueError("The selected folders exceed 10,000 entries. Select a narrower folder.")
                full = Path(root, name)
                try:
                    st = os.lstat(full)
                except OSError:
                    yield None, full, "", None
                    continue
                if not stat.S_ISREG(st.st_mode):
                    continue
                ext = full.suffix.lower()
                if ext not in LOCAL_FILE_EXTS:
                    continue
                path_str = str(full)
                try:
                    path_str.encode("utf-8")
                except UnicodeEncodeError:
                    yield None, full, ext, None
                    continue
                yield path_str, full, ext, st


def snapshot_host_folders(folders):
    """Build a lightweight {path: (mtime_ns, size)} snapshot without reading or hashing files."""
    normalized = _normalize_host_folders(folders)
    snapshot = {}
    for path_str, _, ext, st in _iter_host_files(normalized):
        if path_str is None or st is None:
            continue
        if st.st_size > MAX_FILE_BYTES or (ext != ".pdf" and st.st_size > MAX_TEXT_BYTES):
            continue
        mtime_ns = getattr(st, "st_mtime_ns", int(st.st_mtime * 1_000_000_000))
        snapshot[path_str] = (mtime_ns, st.st_size)
    return normalized, snapshot


def scan_host_folders(folders, cursor=None):
    cursor = cursor if isinstance(cursor, dict) else {}
    normalized = _normalize_host_folders(folders)

    changed = []
    keep_paths = []
    scanned = 0
    skipped = 0
    for path_str, full, ext, st in _iter_host_files(normalized):
        if path_str is None or st is None:
            skipped += 1
            continue
        if st.st_size > MAX_FILE_BYTES or (ext != ".pdf" and st.st_size > MAX_TEXT_BYTES):
            skipped += 1
            continue
        mtime_ns = getattr(st, "st_mtime_ns", int(st.st_mtime * 1_000_000_000))
        prior = cursor.get(path_str, "")
        _, prev_mtime, prev_size, has_size, old_count = _parse_cursor_stats(prior)
        if has_size and old_count != 0 and st.st_size == prev_size and mtime_ns == prev_mtime:
            scanned += st.st_size
            if scanned > MAX_SCAN_BYTES:
                raise ValueError("Supported files exceed 128 MiB. Select a narrower folder.")
            keep_paths.append(path_str)
            if old_count < 0:
                skipped += 1
            continue
        scanned += st.st_size
        if scanned > MAX_SCAN_BYTES:
            raise ValueError("Supported files exceed 128 MiB. Select a narrower folder.")
        try:
            raw = full.read_bytes()
        except OSError:
            skipped += 1
            continue
        if ext != ".pdf":
            if b"\x00" in raw or not raw.strip():
                skipped += 1
                continue
            try:
                decoded = raw.decode("utf-8")
            except UnicodeDecodeError:
                skipped += 1
                continue
            if ext == ".json":
                try:
                    json.loads(decoded)
                except ValueError:
                    skipped += 1
                    continue
        keep_paths.append(path_str)
        digest_hex = hashlib.sha256(raw).hexdigest()
        checkpoint = f"v2-{digest_hex}:{mtime_ns}"
        if prior.startswith(checkpoint + ":"):
            continue
        changed.append({
            "path": path_str,
            "modifiedNanos": mtime_ns,
            "contentBase64": base64.b64encode(raw).decode("ascii"),
        })
    return {"folders": normalized, "files": changed, "keepPaths": keep_paths, "skipped": skipped}


def sync_watched_folders(folders, web_port, cookie, origin=None, batch_size=25, http_request=None):
    """Fetch current host-state cursor and push debounced folder changes to /api/connections/files/host-sync."""
    if not cookie:
        raise ValueError("Set CONTINUUM_SESSION_COOKIE to watch and sync host folders.")
    http_request = http_request or request
    origin = origin or f"http://localhost:{web_port}"
    headers = {"Cookie": f"continuum_session={cookie}", "Origin": origin}
    status, state = http_request(web_port, "GET", "/api/connections/files/host-state", headers)
    if status != 200 or not isinstance(state, dict):
        raise RuntimeError(f"Could not read host-state (HTTP {status}).")
    cursor = state.get("cursor") if isinstance(state.get("cursor"), dict) else {}
    scan = scan_host_folders(folders, cursor=cursor)
    files = scan["files"]
    batch_size = max(1, min(batch_size, 500))
    post_headers = dict(headers, **{"Content-Type": "application/json"})
    sent = 0
    for i in range(0, len(files) or 1, batch_size):
        chunk = files[i:i + batch_size]
        last = (i + batch_size) >= len(files)
        payload = {
            "folders": scan["folders"],
            "prune": last,
            "files": chunk,
        }
        if last:
            payload["keepPaths"] = scan["keepPaths"]
        status, reply = http_request(
            web_port, "POST", "/api/connections/files/host-sync", post_headers, json.dumps(payload)
        )
        if status != 200:
            raise RuntimeError(f"host-sync failed (HTTP {status}): {reply}")
        sent += len(chunk)
        if last:
            break
    return {"folders": scan["folders"], "uploaded": sent, "keepPaths": len(scan["keepPaths"]), "skipped": scan["skipped"]}


def watch_host_folders(folders, on_change, interval=1.0, debounce=0.5, stop_event=None, max_cycles=None, sleep_fn=time.sleep, clock_fn=time.monotonic):
    """Watch approved folders via lightweight stat snapshots and invoke on_change after changes settle."""
    if interval <= 0 or debounce < 0:
        raise ValueError("interval must be > 0 and debounce must be >= 0.")
    normalized, last_snapshot = snapshot_host_folders(folders)
    pending_snapshot = None
    last_change_at = 0.0
    cycles = 0
    while True:
        if stop_event is not None and stop_event.is_set():
            return cycles
        if max_cycles is not None and cycles >= max_cycles:
            return cycles
        sleep_fn(interval)
        cycles += 1
        _, current = snapshot_host_folders(normalized)
        now = clock_fn()
        if current != last_snapshot:
            if current != pending_snapshot:
                pending_snapshot = current
                last_change_at = now
            if (now - last_change_at) >= debounce:
                on_change(normalized)
                last_snapshot = pending_snapshot
                pending_snapshot = None
        else:
            pending_snapshot = None


def run_runner_cli(args):
    node_bin = find_agent_executable("node")
    if not node_bin:
        raise RuntimeError("Node.js was not found on PATH.")
    env = dict(os.environ)
    env["PATH"] = f"{Path.home() / '.local' / 'bin'}:/opt/homebrew/bin:/usr/local/bin:{env.get('PATH', '')}"
    proc = subprocess.run([node_bin, str(RUNNER_HOST), *args], cwd=REPO_ROOT, capture_output=True, text=True, env=env, timeout=20)
    if proc.returncode != 0:
        raise RuntimeError(proc.stderr.strip() or proc.stdout.strip() or "Runner update failed.")
    return json.loads(proc.stdout.strip() or "{}")


def install(web_port):
    if sys.platform != "darwin":
        sys.exit("The local agent setup helper requires macOS.")
    launch_agents = Path.home() / "Library" / "LaunchAgents"
    launch_agents.mkdir(exist_ok=True)
    plist = launch_agents / (LABEL + ".plist")
    command = [sys.executable, str(SCRIPT), "serve", str(web_port)]
    for agent, binary in AGENTS.items():
        executable = find_agent_executable(binary)
        if executable:
            command.extend(["--" + agent, executable])
    if len(command) == 4:
        sys.exit("Install Codex or Claude Code before installing the helper.")
    service = f"gui/{os.getuid()}"
    loaded = subprocess.run(
        ["/bin/launchctl", "print", f"{service}/{LABEL}"], capture_output=True
    ).returncode == 0
    if loaded:
        subprocess.run(["/bin/launchctl", "bootout", f"{service}/{LABEL}"], check=True)
    with tempfile.NamedTemporaryFile(dir=launch_agents, delete=False) as output:
        plistlib.dump({"Label": LABEL, "ProgramArguments": command, "RunAtLoad": True}, output)
        Path(output.name).replace(plist)
    subprocess.run(["/bin/launchctl", "bootstrap", service, str(plist)], check=True)
    print("Continuum local MCP setup helper installed for this Mac user.")


def configure_mcp(agent, executable, token, web_port, directory=None, runner=subprocess.run):
    connection_path = write_persistent_connection(agent, web_port, token, directory=directory)
    register_mcp_server(agent, executable, connection_path, runner=runner)
    return connection_path


def open_terminal(executable, token, web_port):
    directory = Path(tempfile.mkdtemp(prefix="continuum-terminal-"))
    try:
        (directory / "connection").write_text(json.dumps({"token": token, "port": web_port}))
        (directory / "connection").chmod(0o600)
        command = directory / "Connect Continuum.command"
        command.write_text("#!/bin/sh\nexec " + shlex.join([
            sys.executable, str(SCRIPT), "run", str(directory), executable
        ]) + "\n")
        command.chmod(0o700)
        subprocess.run(["/usr/bin/open", "-a", "Terminal", str(command)], check=True, timeout=5)
    except (OSError, subprocess.SubprocessError):
        shutil.rmtree(directory)
        raise


def run(directory, executable):
    connection = directory / "connection"
    context = directory / "continuum-context.json"
    command = [executable]
    try:
        saved = json.loads(connection.read_text())
        context = write_session_context(directory, saved["port"], saved["token"])
        command = opening_command(executable, context, connection, SCRIPT.with_name("agent_memory.py"))
        print("Connected to all Continuum projects. Continuum memory is loaded for this session.", flush=True)
    except (OSError, ValueError, KeyError, TypeError):
        print("Continuum memory could not be loaded. The agent can run the context command.", flush=True)
    try:
        return subprocess.call(command, cwd=SCRIPT.parent.parent,
                               env=dict(os.environ, CONTINUUM_CONNECTION_FILE=str(connection)))
    finally:
        (directory / "Connect Continuum.command").unlink(missing_ok=True)
        context.unlink(missing_ok=True)
        connection.unlink(missing_ok=True)
        directory.rmdir()


def launcher_server(web_port, executables, launcher=None, port=PORT):
    origins = {f"http://{host}:{web_port}" for host in ("localhost", "127.0.0.1")}
    pending = {}

    class Handler(BaseHTTPRequestHandler):
        def setup(self):
            super().setup()
            self.connection.settimeout(5)

        def log_message(self, *args):
            pass

        def allowed(self):
            return (self.headers.get("Origin") in origins
                    and self.headers.get("Host") == f"127.0.0.1:{self.server.server_port}"
                    and self.path in ("/prepare", "/launch", "/pick-folder", "/scan-folders", "/pick-repo", "/remove-repo"))

        def reply(self, status, data=None):
            self.send_response(status)
            if self.allowed():
                self.send_header("Access-Control-Allow-Origin", self.headers["Origin"])
                self.send_header("Vary", "Origin")
                self.send_header("Access-Control-Allow-Methods", "POST")
                self.send_header("Access-Control-Allow-Headers", "content-type")
                self.send_header("Access-Control-Allow-Private-Network", "true")
            if data is not None:
                body = json.dumps(data).encode()
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
            else:
                self.send_header("Content-Length", "0")
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            if data is not None:
                self.wfile.write(body)

        def do_OPTIONS(self):
            self.reply(204 if self.allowed() else 403)

        def do_POST(self):
            if not self.allowed() or self.headers.get_content_type() != "application/json":
                length = min(max(int(self.headers.get("Content-Length", "0") or 0), 0), 4096)
                if length:
                    self.rfile.read(length)
                self.reply(403)
                return
            try:
                max_len = (1 << 20) if self.path == "/scan-folders" else 1024
                length = int(self.headers.get("Content-Length", "0"))
                if not 0 < length <= max_len:
                    raise ValueError
                payload = json.loads(self.rfile.read(length))
                if not isinstance(payload, dict):
                    raise ValueError
            except (ValueError, UnicodeError):
                self.reply(400, {"error": "Invalid launcher request"})
                return

            if self.path == "/pick-folder":
                self.connection.settimeout(120)
                try:
                    chosen = pick_mac_folder("Choose a folder for Continuum to index")
                    if not chosen:
                        self.reply(200, {"cancelled": True})
                    else:
                        self.reply(200, {"path": chosen, "name": Path(chosen).name})
                except (OSError, RuntimeError, subprocess.SubprocessError) as exc:
                    self.reply(502, {"error": str(exc)})
                return

            if self.path == "/scan-folders":
                self.connection.settimeout(60)
                try:
                    result = scan_host_folders(payload.get("folders"), payload.get("cursor"))
                    self.reply(200, result)
                except ValueError as exc:
                    self.reply(400, {"error": str(exc)})
                except (OSError, subprocess.SubprocessError) as exc:
                    self.reply(502, {"error": str(exc)})
                return

            if self.path == "/pick-repo":
                self.connection.settimeout(120)
                try:
                    chosen = pick_mac_folder("Choose a local Git repository for the coding runner")
                    if not chosen:
                        self.reply(200, {"cancelled": True})
                        return
                    added = run_runner_cli(["add-repo", chosen])
                    self.reply(200, added)
                except (OSError, RuntimeError, ValueError, subprocess.SubprocessError) as exc:
                    self.reply(400, {"error": str(exc)})
                return

            if self.path == "/remove-repo":
                repo = payload.get("repository")
                if not isinstance(repo, str) or not repo.strip():
                    self.reply(400, {"error": "Provide a repository name"})
                    return
                try:
                    removed = run_runner_cli(["remove-repo", repo.strip()])
                    self.reply(200, removed)
                except (OSError, RuntimeError, ValueError, subprocess.SubprocessError) as exc:
                    self.reply(400, {"error": str(exc)})
                return

            now = time.monotonic()
            for key, connection in list(pending.items()):
                if now >= connection[2]:
                    del pending[key]
            if self.path == "/prepare":
                agent = payload.get("agent")
                if not isinstance(agent, str) or agent not in AGENTS:
                    self.reply(400, {"error": "Unknown agent"})
                    return
                if agent != "cursor" and not executables.get(agent):
                    self.reply(409, {"error": f"The {AGENTS[agent]} CLI was unavailable when the launcher was installed."})
                    return
                if len(pending) >= 16:
                    self.reply(429, {"error": "Too many connection requests. Try again in a minute."})
                    return
                token = secrets.token_urlsafe(32)
                token_hash = hashlib.sha256(token.encode()).hexdigest()
                pending[token_hash] = (agent, token, now + 60)
                self.reply(200, {"tokenHash": token_hash})
                return

            key = payload.get("tokenHash")
            approval = pending.pop(key, None) if isinstance(key, str) else None
            if approval is None:
                self.reply(409, {"error": "Connection request expired. Try connecting again."})
                return
            agent, token, _ = approval
            try:
                status, context = request(web_port, "GET", "/api/agent-memory?binding=true", {"Authorization": "Bearer " + token})
                if status != 200 or context.get("scope") != "all-projects" or context.get("agent") != agent:
                    self.reply(403, {"error": "Continuum did not approve this workspace connection"})
                    return
                if launcher is not None:
                    launcher(executables.get(agent), token, web_port)
                    self.reply(200, {"launched": True})
                    return
                connection_path = configure_mcp(agent, executables.get(agent), token, web_port)
            except (OSError, ValueError, subprocess.SubprocessError):
                self.reply(502, {"error": f"Could not configure {AGENTS[agent]} MCP access"})
                return
            self.reply(200, {"launched": True, "configured": True, "method": "mcp", "connectionFile": str(connection_path)})

    return HTTPServer(("127.0.0.1", port), Handler)


def serve(web_port, executables, launcher=None):
    with launcher_server(web_port, executables, launcher) as server:
        server.serve_forever()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("install")
    server = commands.add_parser("serve")
    server.add_argument("web_port", type=int)
    for agent in AGENTS:
        server.add_argument("--" + agent)
    runner = commands.add_parser("run")
    runner.add_argument("directory", type=Path)
    runner.add_argument("executable")
    watcher = commands.add_parser("watch")
    watcher.add_argument("--folder", action="append", required=True, dest="folders")
    watcher.add_argument("--web-port", type=int, default=local_port("CONTINUUM_WEB_PORT", "3000"))
    watcher.add_argument("--origin", default=None)
    watcher.add_argument("--interval", type=float, default=1.0)
    watcher.add_argument("--debounce", type=float, default=0.5)
    watcher.add_argument("--once", action="store_true")
    args = parser.parse_args()
    if args.command == "install":
        install(local_port("CONTINUUM_WEB_PORT", "3000"))
    elif args.command == "serve":
        serve(args.web_port, {"codex": args.codex, "claude-code": args.claude_code, "cursor": args.cursor})
    elif args.command == "watch":
        cookie = os.environ.get("CONTINUUM_SESSION_COOKIE", "")
        if args.once:
            summary = sync_watched_folders(args.folders, args.web_port, cookie, origin=args.origin)
            print(json.dumps(summary))
            return
        sync_watched_folders(args.folders, args.web_port, cookie, origin=args.origin)
        watch_host_folders(
            args.folders,
            lambda folders: print(json.dumps(sync_watched_folders(folders, args.web_port, cookie, origin=args.origin)), flush=True),
            interval=args.interval,
            debounce=args.debounce,
        )
    else:
        sys.exit(run(args.directory, args.executable))


if __name__ == "__main__":
    main()
