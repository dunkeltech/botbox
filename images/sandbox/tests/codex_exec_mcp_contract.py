# SPDX-License-Identifier: AGPL-3.0-only

"""Check how the pinned `codex exec --json` reports MCP tool calls, offline.

The engine opens a request_secret card from the mcp_tool_call item in this
stream (ADR-0004, ADR-0016). Codex runs MCP tools inside its `exec` code-mode
tool, and an earlier parser ignored these items, so a Codex bot's secret
request never reached the chat. This contract fails when a CLI update changes
the items the parser reads.

The engine fixtures backend/internal/engine/testdata/codex_mcp_*.jsonl are the
stdout of `--print exec`, `--print exec-error`, `--print exec-skip` and
`--print exec gpt-5.1-codex` (a model without code mode, so the call is a
plain function call). Refresh them after a CLI update.
"""

import http.server
import json
import os
import subprocess
import sys
import tempfile
import threading
from pathlib import Path

ARGS = {"kind": "cli_egress", "adapter_id": "gitea_api", "target_origin": "https://gitea.example.org",
        "env_placeholder_name": "GITEA_TOKEN", "reason": "Verify Gitea API access with gt api user."}
CALL = f"await tools.mcp__botbox_desktop__request_secret({json.dumps(ARGS)})"
SCRIPTS = {
    # Rex's shape: run a check, then request the token in the same script.
    "exec": f'const r=await tools.exec_command({{cmd:"echo checking"}});text(r);text({CALL});\n',
    "exec-error": f"text({CALL});\n",
    # Names request_secret but never runs it, so no card may appear.
    "exec-skip": ('text(ALL_TOOLS.filter(x=>/request_secret/.test(x.name)).map(x=>x.name));'
                  'const r=await tools.exec_command({cmd:"true"});'
                  f"if(r.exit_code===4)text({CALL});\n"),
}
REPLY = "Please submit the token in the secure prompt."
SUBMITTED = "Secret request submitted to chat. Waiting for human input."
USAGE = {"input_tokens": 8, "output_tokens": 3, "total_tokens": 11}


def serve_mcp(fail):
    """Minimal stdio MCP server with the agent's request_secret replies."""
    tools = [{"name": "request_secret", "description": "Request a missing credential securely in chat.",
              "inputSchema": {"type": "object", "properties": {key: {"type": "string"} for key in ARGS},
                              "required": ["kind", "adapter_id", "reason"]}}]
    for line in sys.stdin:
        msg = json.loads(line)
        if "id" not in msg:
            continue
        reply = {"jsonrpc": "2.0", "id": msg["id"], "result": {}}
        if msg.get("method") == "initialize":
            reply["result"] = {"protocolVersion": msg["params"].get("protocolVersion", "2025-06-18"),
                               "capabilities": {"tools": {}}, "serverInfo": {"name": "botbox-desktop", "version": "1"}}
        elif msg.get("method") == "tools/list":
            reply["result"] = {"tools": tools}
        elif msg.get("method") == "tools/call" and fail:
            # Same JSON-RPC rejection the agent sends for an unknown adapter.
            reply = {"jsonrpc": "2.0", "id": msg["id"],
                     "error": {"code": -32602, "message": "unsupported HTTPS credential adapter"}}
        elif msg.get("method") == "tools/call":
            reply["result"] = {"content": [{"type": "text", "text": SUBMITTED}]}
        sys.stdout.write(json.dumps(reply) + "\n")
        sys.stdout.flush()


def event(kind, **fields):
    return f"event: {kind}\ndata: {json.dumps({'type': kind, **fields})}\n\n"


def make_handler(scenario, auth_mode, seen):
    class Fake(http.server.BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, *_args):
            pass

        def do_GET(self):
            payload = (auth_mode + "\n").encode() if self.path == "/llm/openai/auth-mode" else b""
            self.send_response(200 if payload else 404)
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

        def do_POST(self):
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            if self.path != "/llm/openai/v1/responses" or self.headers.get("Authorization") != "Bearer botbox-placeholder":
                self.send_error(403)
                return
            specs = list(body.get("tools", []))
            for item in body["input"]:
                if item.get("type") == "additional_tools":
                    specs.extend(item["tools"])
            tools = [(spec["name"], tool) for spec in specs if spec.get("type") == "namespace" for tool in spec["tools"]]
            tools += [(None, spec) for spec in specs if spec.get("type") != "namespace"]
            code_mode = next(((ns, t) for ns, t in tools if t.get("type") == "custom" and t.get("name") == "exec"), None)
            direct = next(((ns, t) for ns, t in tools
                           if t.get("type") == "function" and str(t.get("name")).endswith("request_secret")), None)
            rid = f"resp_{len(seen)}"
            data = [event("response.created", response={"id": rid, "object": "response", "status": "in_progress"})]
            answered = any(item.get("type") in ("function_call_output", "custom_tool_call_output") for item in body["input"])
            call = None
            if not answered and code_mode:
                namespace = code_mode[0]
                call = {"type": "custom_tool_call", "id": "ctc_1", "call_id": "call_exec_1", "name": "exec",
                        "input": SCRIPTS[scenario]}
                seen.append("exec")
            elif not answered and direct and scenario != "exec-skip":
                # Without code mode the same MCP call is a plain function call.
                namespace = direct[0]
                call = {"type": "function_call", "id": "fc_1", "call_id": "call_direct_1", "name": direct[1]["name"],
                        "arguments": json.dumps(ARGS)}
                seen.append("direct")
            elif not answered and scenario != "exec-skip":
                self.send_error(422, "neither exec nor request_secret was advertised")
                return
            if call:
                if namespace:
                    call["namespace"] = namespace
                data += [event("response.output_item.added", output_index=0, item=call),
                         event("response.output_item.done", output_index=0, item=call)]
            else:
                item = {"type": "message", "id": f"msg_{rid}", "role": "assistant", "status": "completed",
                        "content": [{"type": "output_text", "text": REPLY, "annotations": []}]}
                data += [event("response.output_item.added", output_index=0, item={**item, "content": []}),
                         event("response.output_item.done", output_index=0, item=item)]
            data.append(event("response.completed", response={"id": rid, "status": "completed", "usage": USAGE}))
            payload = "".join(data).encode()
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

    return Fake


def run(scenario, auth_mode="oauth", model="gpt-6.1-sol"):
    seen = []
    with tempfile.TemporaryDirectory() as home, \
            http.server.ThreadingHTTPServer(("127.0.0.1", 0), make_handler(scenario, auth_mode, seen)) as server:
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            config = Path(home) / ".codex"
            config.mkdir()
            mcp_args = json.dumps([os.path.abspath(__file__), "--mcp"] + (["--fail"] if scenario == "exec-error" else []))
            (config / "config.toml").write_text(
                "check_for_update_on_startup = false\n"
                f'[mcp_servers.botbox_desktop]\ncommand = "python3"\nargs = {mcp_args}\n', encoding="utf-8")
            proxy = f"http://127.0.0.1:{server.server_port}"
            env = {**os.environ, "HOME": home, "CODEX_HOME": str(config), "HTTP_PROXY": proxy, "NO_PROXY": "127.0.0.1",
                   "OPENAI_API_KEY": "botbox-placeholder", "OPENAI_BASE_URL": proxy + "/llm/openai/v1"}
            # Same arguments as a managed chat turn (backend/internal/agent/cli.go).
            proc = subprocess.run(
                ["/usr/local/bin/codex", "exec", "--json", "--dangerously-bypass-approvals-and-sandbox",
                 "--skip-git-repo-check", "-", "--model", model],
                input="Request the Gitea token.", capture_output=True, text=True, env=env, cwd=home, timeout=60, check=False)
        finally:
            server.shutdown()
            thread.join(timeout=5)
    assert proc.returncode == 0, (scenario, auth_mode, proc.stdout[-2000:], proc.stderr[-2000:])
    return proc.stdout, seen


def mcp_items(stdout):
    records = [json.loads(line) for line in stdout.splitlines() if line.strip()]
    return [r for r in records if r.get("type", "").startswith("item.") and r.get("item", {}).get("type") == "mcp_tool_call"]


def check_call(stdout, scenario):
    items = mcp_items(stdout)
    assert [r["type"] for r in items] == ["item.started", "item.completed"], (scenario, stdout)
    started, completed = items[0]["item"], items[1]["item"]
    for item in (started, completed):
        assert item["id"] == started["id"] and item["server"] == "botbox_desktop" and item["tool"] == "request_secret", item
        assert item["arguments"] == ARGS, item
    assert REPLY in stdout, stdout
    return completed


def main():
    if sys.argv[1:2] == ["--mcp"]:
        serve_mcp("--fail" in sys.argv)
        return
    if sys.argv[2:3] == ["--print"]:
        sys.stdout.write(run(sys.argv[3], model=sys.argv[4] if len(sys.argv) > 4 else "gpt-6.1-sol")[0])
        return
    actual = subprocess.check_output(["/usr/local/bin/codex", "--version"], text=True).strip()
    assert actual == f"codex-cli {sys.argv[1]}", actual

    paths = set()
    for auth_mode in ("oauth", "api_key"):
        stdout, seen = run("exec", auth_mode)
        paths.update(seen)
        completed = check_call(stdout, "exec")
        assert completed["status"] == "completed" and completed["error"] is None, completed
        assert completed["result"]["content"] == [{"type": "text", "text": SUBMITTED}], completed

    stdout, _ = run("exec-error")
    completed = check_call(stdout, "exec-error")
    assert completed["status"] == "failed" and "unsupported HTTPS credential adapter" in completed["error"]["message"], completed

    stdout, _ = run("exec-skip")
    assert mcp_items(stdout) == [], stdout
    assert REPLY in stdout, stdout
    print(f"Codex exec --json reports MCP calls as mcp_tool_call items (tool path: {', '.join(sorted(paths))}).")


if __name__ == "__main__":
    main()
