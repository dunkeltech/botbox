# SPDX-License-Identifier: AGPL-3.0-only

# Runs the pinned Pi against a loopback OpenAI-compatible fixture with the
# managed custom-provider configuration that the agent writes (ADR-0059).

import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from threading import Thread
from urllib.parse import urlsplit

PROVIDER = "openai-compatible"
CHAT_ROUTE = "/llm/openai-compatible/chat/completions"
TOOL = "mcp__botbox_desktop__fixture_desktop"
PNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/mXkAAAAASUVORK5CYII="
REQUESTS = []
TOOL_CALLS = []


class Fixture(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_GET(self):
        self.send_error(405)

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        path = urlsplit(self.path).path
        if path == "/mcp":
            self.mcp(request)
        elif path == CHAT_ROUTE:
            self.chat_completions(request)
        else:
            self.send_error(404)

    def mcp(self, request):
        method = request["method"]
        if method.startswith("notifications/"):
            self.send_response(202)
            self.end_headers()
            return
        if method == "initialize":
            result = {
                "protocolVersion": "2025-03-26",
                "capabilities": {"tools": {}},
                "serverInfo": {"name": "desktop-fixture", "version": "1"},
            }
        elif method == "tools/list":
            result = {"tools": [{
                "name": "fixture_desktop",
                "description": "Returns the test desktop status.",
                "inputSchema": {"type": "object", "properties": {}},
            }]}
        elif method == "tools/call":
            TOOL_CALLS.append(request["params"]["name"])
            result = {"content": [
                {"type": "text", "text": "desktop fixture"},
                {"type": "image", "mimeType": "image/png", "data": PNG},
            ]}
        else:
            result = {}
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps({
            "jsonrpc": "2.0", "id": request["id"], "result": result,
        }).encode())

    def chat_completions(self, request):
        REQUESTS.append((self.headers.get("Authorization"), request))
        step = len(REQUESTS)
        if not any(m.get("role") == "tool" for m in request["messages"]) and request.get("tools"):
            delta = {"role": "assistant", "tool_calls": [{
                "index": 0, "id": f"call_desktop_{step}", "type": "function",
                "function": {"name": TOOL, "arguments": "{}"},
            }]}
            reason = "tool_calls"
        else:
            delta = {"role": "assistant", "content": f"fixture reply {step}"}
            reason = "stop"
        common = {
            "id": f"chatcmpl-{step}", "object": "chat.completion.chunk",
            "created": 1, "model": request["model"],
        }
        chunks = [
            {**common, "choices": [{"index": 0, "delta": delta, "finish_reason": None}]},
            {**common, "choices": [{"index": 0, "delta": {}, "finish_reason": reason}]},
            {**common, "choices": [], "usage": {
                "prompt_tokens": 10, "completion_tokens": 3, "total_tokens": 13,
            }},
        ]
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        for chunk in chunks:
            self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode())
        self.wfile.write(b"data: [DONE]\n\n")


def write_config(directory, endpoint, model, image_input):
    # Keep this in sync with writePiConfig in backend/internal/agent/pi.go.
    (directory / "models.json").write_text(json.dumps({"providers": {
        PROVIDER: {
            "baseUrl": endpoint + "/llm/openai-compatible",
            "api": "openai-completions",
            "apiKey": "botbox-placeholder",
            "compat": {
                "supportsStore": False,
                "supportsDeveloperRole": False,
                "supportsReasoningEffort": False,
                "supportsUsageInStreaming": True,
                "maxTokensField": "max_tokens",
            },
            "models": [{
                "id": model,
                "name": model,
                "contextWindow": 32768,
                "maxTokens": 8192,
                "input": ["text", "image"] if image_input else ["text"],
            }],
        },
    }}))
    (directory / "mcp.json").write_text(json.dumps({"mcpServers": {
        "botbox-desktop": {"url": endpoint + "/mcp", "exposure": "direct"},
    }}))


def run_pi(directory, prompt, model, session=None):
    env = dict(os.environ, PI_CODING_AGENT_DIR=str(directory), PI_TELEMETRY="0")
    args = [
        "pi", "--mode", "json", "--offline", "--no-approve", "--no-extensions",
        "--extension", "builtin:mcp", "--no-skills", "--no-prompt-templates",
        "--provider", PROVIDER, "--api-key", "botbox-placeholder",
        "--session-dir", str(directory / "sessions"), "--model", f"{PROVIDER}/{model}",
    ]
    if session:
        args += ["--session-id", session]
    result = subprocess.run(
        args, cwd=directory, env=env, input=prompt, capture_output=True,
        text=True, check=False, timeout=30,
    )
    assert result.returncode == 0, (result.stderr, result.stdout)
    events = [json.loads(line) for line in result.stdout.splitlines()]
    assert events[0]["type"] == "session", (events, result.stderr)
    assert events[-1]["type"] == "agent_settled", (events, result.stderr)
    assert not events[-1]["aborted"], events
    return events


def scenario(endpoint, tmp, model, image_input):
    REQUESTS.clear()
    TOOL_CALLS.clear()
    directory = Path(tmp) / f"case-{len(os.listdir(tmp))}"
    directory.mkdir()
    write_config(directory, endpoint, model, image_input)
    first = run_pi(directory, "first fixture prompt", model)
    assert TOOL_CALLS == ["fixture_desktop"], (first, REQUESTS)
    assert any(e.get("toolName") == TOOL for e in first), first
    session = first[0]["id"]
    second = run_pi(directory, "second fixture prompt", model, session)
    assert second[0]["id"] == session, second
    for auth, request in REQUESTS:
        # The saved model ID must reach the proxy unchanged, also with "/" and ":".
        assert request["model"] == model, (request["model"], model)
        assert auth == "Bearer botbox-placeholder", auth
        assert request["stream"], request
        assert request["stream_options"]["include_usage"], request
        assert "store" not in request, request
        assert "reasoning_effort" not in request, request
        roles = {m["role"] for m in request["messages"]}
        assert "developer" not in roles, roles
    assert TOOL in json.dumps(REQUESTS[0][1]["tools"]), TOOL
    tool_result = json.dumps(REQUESTS[1][1]["messages"])
    assert "desktop fixture" in tool_result, tool_result
    # Text-only models must not receive screenshots they cannot read.
    assert (PNG in tool_result or "image_url" in tool_result) == image_input, tool_result
    resumed = json.dumps(REQUESTS[-1][1]["messages"])
    assert "first fixture prompt" in resumed and "second fixture prompt" in resumed, resumed
    return REQUESTS[0][1]


with ThreadingHTTPServer(("127.0.0.1", 0), Fixture) as server, tempfile.TemporaryDirectory() as tmp:
    thread = Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        endpoint = f"http://127.0.0.1:{server.server_port}"
        first = scenario(endpoint, tmp, "thinkingmachines/inkling-2-mini", image_input=True)
        assert first.get("max_tokens") is not None, first
        assert "max_completion_tokens" not in first, first
        scenario(endpoint, tmp, "qwen2.5-coder:7b", image_input=False)
        scenario(endpoint, tmp, "llama-3.3-70b", image_input=False)
    finally:
        server.shutdown()
        thread.join()
print("pi openai-compatible contract ok", file=sys.stderr)
