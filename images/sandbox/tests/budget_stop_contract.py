# SPDX-License-Identifier: AGPL-3.0-only

"""Check how the pinned Claude and Codex CLIs react to a budget stop, offline.

At a budget stop the LLM proxy answers 429 budget_exceeded. The worker then
ends the turn as budget_exceeded (ADR-0048). The decision depends on this CLI
behaviour, which this contract pins:

- Claude Code retries the 429 for minutes and writes only system/api_retry
  records meanwhile. It prints no assistant text until it gives up, so the
  worker can stop it before Claude's misleading rate-limit text reaches the chat.
- Codex exits non-zero after the 429 without a reply item.

The engine fixtures backend/internal/engine/testdata/budget_stop_{claude,codex}.jsonl
are the stdout of `--print claude` and `--print codex`. Refresh them after a CLI update.

Usage: budget_stop_contract.py claude
       budget_stop_contract.py codex <codex version>
       budget_stop_contract.py --print claude|codex
"""

import json
import os
import subprocess
import sys
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

# The proxy's fixed body for llmproxy.ErrBudgetExceeded.
BUDGET_BODY = json.dumps({"error": {"code": "budget_exceeded", "message": "budget exhausted"}}).encode()
# Claude's first retries come after about 0.6 s, 1.2 s and 2.1 s.
CLAUDE_WINDOW_SECONDS = 6
CLAUDE_MIN_REQUESTS = 3


def serve(auth_mode, hits):
    class Fake(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, *_args):
            pass

        def do_GET(self):
            payload = (auth_mode + "\n").encode() if self.path == "/llm/openai/auth-mode" else b""
            self.send_response(200 if payload or self.path == "/llm/openai/ready" else 404)
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

        def do_POST(self):
            self.rfile.read(int(self.headers.get("Content-Length") or 0))
            hits.append(self.path)
            self.send_response(429)
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Content-Length", str(len(BUDGET_BODY)))
            self.end_headers()
            self.wfile.write(BUDGET_BODY)

    server = ThreadingHTTPServer(("127.0.0.1", 0), Fake)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    return server


def base_env(home, proxy):
    # Same proxy variables as a managed chat turn (backend/internal/agent/cli.go).
    return {"PATH": "/usr/local/bin:/usr/bin:/bin", "HOME": home, "TERM": "dumb", "LANG": "C.UTF-8",
            "HTTP_PROXY": proxy, "http_proxy": proxy, "NO_PROXY": "127.0.0.1", "no_proxy": "127.0.0.1",
            "ANTHROPIC_BASE_URL": proxy + "/llm/anthropic", "OPENAI_BASE_URL": proxy + "/llm/openai/v1",
            "OPENAI_API_KEY": "botbox-placeholder", "DISABLE_TELEMETRY": "1"}


def run_claude(auth_mode):
    hits = []
    server = serve(auth_mode, hits)
    try:
        with tempfile.TemporaryDirectory() as home:
            env = base_env(home, f"http://127.0.0.1:{server.server_port}")
            env["CLAUDE_CODE_OAUTH_TOKEN" if auth_mode == "oauth" else "ANTHROPIC_API_KEY"] = "botbox-placeholder"
            proc = subprocess.Popen(
                ["claude", "-p", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json",
                 "--dangerously-skip-permissions", "--disallowedTools", "WebFetch,WebSearch", "--model", "sonnet"],
                stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True, env=env, cwd=home)
            proc.stdin.write(json.dumps({"type": "user", "message": {"role": "user", "content": "Start the task."}}) + "\n")
            proc.stdin.close()
            lines = []
            reader = threading.Thread(target=lambda: lines.extend(proc.stdout), daemon=True)
            reader.start()
            deadline = time.monotonic() + CLAUDE_WINDOW_SECONDS
            while proc.poll() is None and time.monotonic() < deadline:
                time.sleep(0.1)
            exited = proc.poll()
            # The worker kills the process group the same way at a budget stop.
            proc.kill()
            proc.wait()
            reader.join(timeout=5)
    finally:
        server.shutdown()
        server.server_close()
    return exited, "".join(lines), hits


def run_codex(auth_mode):
    hits = []
    server = serve(auth_mode, hits)
    try:
        with tempfile.TemporaryDirectory() as home:
            config = Path(home) / ".codex"
            config.mkdir()
            (config / "config.toml").write_text("check_for_update_on_startup = false\n", encoding="utf-8")
            env = {**base_env(home, f"http://127.0.0.1:{server.server_port}"), "CODEX_HOME": str(config)}
            proc = subprocess.run(
                ["/usr/local/bin/codex", "exec", "--json", "--dangerously-bypass-approvals-and-sandbox",
                 "--skip-git-repo-check", "-"],
                input="Start the task.", capture_output=True, text=True, env=env, cwd=home, timeout=30, check=False)
    finally:
        server.shutdown()
        server.server_close()
    return proc.returncode, proc.stdout, hits


def records(stdout):
    return [json.loads(line) for line in stdout.splitlines() if line.strip()]


def check_claude(auth_mode):
    exited, stdout, hits = run_claude(auth_mode)
    assert exited is None, (auth_mode, "Claude gave up on the 429 before the worker could stop it", stdout[-2000:])
    assert len(hits) >= CLAUDE_MIN_REQUESTS, (auth_mode, "Claude no longer retries the 429", hits)
    out = records(stdout)
    retries = [r for r in out if r.get("type") == "system" and r.get("subtype") == "api_retry"]
    assert retries and all(r.get("error_status") == 429 for r in retries), (auth_mode, stdout[-2000:])
    # Claude's final text says "not your usage limit". It must not appear
    # before the worker stops the CLI.
    assert not [r for r in out if r.get("type") in ("assistant", "result")], (auth_mode, stdout[-2000:])


def check_codex(auth_mode):
    code, stdout, hits = run_codex(auth_mode)
    assert code != 0, (auth_mode, "Codex treated the budget stop as success", stdout[-2000:])
    assert hits and all(path == "/llm/openai/v1/responses" for path in hits), (auth_mode, hits)
    out = records(stdout)
    assert any(r.get("type") == "turn.failed" for r in out), (auth_mode, stdout[-2000:])
    assert not [r for r in out if r.get("type") == "item.completed"], (auth_mode, stdout[-2000:])


def main():
    if sys.argv[1:2] == ["--print"]:
        run = run_claude if sys.argv[2] == "claude" else run_codex
        sys.stdout.write(run("oauth")[1])
        return
    if sys.argv[1:2] == ["codex"]:
        actual = subprocess.check_output(["/usr/local/bin/codex", "--version"], text=True).strip()
        assert actual == f"codex-cli {sys.argv[2]}", actual
        check = check_codex
    else:
        check = check_claude
    for auth_mode in ("oauth", "api_key"):
        check(auth_mode)
    print(f"official {sys.argv[1]} CLI: budget stop behaviour verified offline")


if __name__ == "__main__":
    main()
