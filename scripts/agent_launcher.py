#!/usr/bin/env python3
"""Launch a connected Continuum agent in macOS Terminal."""

import argparse
import hashlib
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
import os
from pathlib import Path
import plistlib
import secrets
import shlex
import shutil
import subprocess
import sys
import tempfile
import time

from agent_memory import local_port, opening_command, request, write_session_context

AGENTS = {"codex": "codex", "claude-code": "claude"}
LABEL = "org.continuum.agent-launcher"
PORT = 8319
SCRIPT = Path(__file__).resolve()


def install(web_port):
    if sys.platform != "darwin":
        sys.exit("The Terminal launcher requires macOS.")
    launch_agents = Path.home() / "Library" / "LaunchAgents"
    launch_agents.mkdir(exist_ok=True)
    plist = launch_agents / (LABEL + ".plist")
    command = [sys.executable, str(SCRIPT), "serve", str(web_port)]
    for agent, binary in AGENTS.items():
        executable = shutil.which(binary)
        if executable:
            command.extend(["--" + agent, executable])
    if len(command) == 4:
        sys.exit("Install Codex or Claude Code before installing the launcher.")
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
    print("Continuum launcher installed for this Mac user.")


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


def launcher_server(web_port, executables, launcher=open_terminal, port=PORT):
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
                    and self.path in ("/prepare", "/launch"))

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
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            if data is not None:
                self.wfile.write(body)

        def do_OPTIONS(self):
            self.reply(204 if self.allowed() else 403)

        def do_POST(self):
            if not self.allowed() or self.headers.get_content_type() != "application/json":
                self.reply(403)
                return
            try:
                length = int(self.headers.get("Content-Length", "0"))
                if not 0 < length <= 1024:
                    raise ValueError
                payload = json.loads(self.rfile.read(length))
                if not isinstance(payload, dict):
                    raise ValueError
            except (ValueError, UnicodeError):
                self.reply(400, {"error": "Invalid launcher request"})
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
                if not executables.get(agent):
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
                launcher(executables[agent], token, web_port)
            except (OSError, ValueError, subprocess.SubprocessError):
                self.reply(502, {"error": "Could not open the connected agent in Terminal"})
                return
            self.reply(200, {"launched": True})

    return HTTPServer(("127.0.0.1", port), Handler)


def serve(web_port, executables, launcher=open_terminal):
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
    args = parser.parse_args()
    if args.command == "install":
        install(local_port("CONTINUUM_WEB_PORT", "3000"))
    elif args.command == "serve":
        serve(args.web_port, {"codex": args.codex, "claude-code": args.claude_code})
    else:
        sys.exit(run(args.directory, args.executable))


if __name__ == "__main__":
    main()
