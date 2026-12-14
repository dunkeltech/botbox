# SPDX-License-Identifier: AGPL-3.0-only

"""Verify pinned runner CLIs inside botbox/sandbox:dev accept chat image attachments offline."""

import base64
import http.server
import json
import os
import struct
import subprocess
import tempfile
import threading
import zlib
from pathlib import Path
from urllib.parse import urlsplit


def make_png(width=16, height=16):
    raw = (b"\x00" + bytes([0x24, 0x99, 0x62]) * width) * height

    def chunk(kind, data):
        return (
            struct.pack(">I", len(data))
            + kind
            + data
            + struct.pack(">I", zlib.crc32(kind + data))
        )

    header = struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0)
    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", header)
        + chunk(b"IDAT", zlib.compress(raw, 0))
        + chunk(b"IEND", b"")
    )


def claude_sse(model):
    events = [
        (
            "message_start",
            {
                "type": "message_start",
                "message": {
                    "id": "msg_img_01",
                    "type": "message",
                    "role": "assistant",
                    "model": model,
                    "content": [],
                    "stop_reason": None,
                    "stop_sequence": None,
                    "usage": {"input_tokens": 10, "output_tokens": 0},
                },
            },
        ),
        (
            "content_block_start",
            {
                "type": "content_block_start",
                "index": 0,
                "content_block": {"type": "text", "text": ""},
            },
        ),
        (
            "content_block_delta",
            {
                "type": "content_block_delta",
                "index": 0,
                "delta": {"type": "text_delta", "text": "claude saw image"},
            },
        ),
        ("content_block_stop", {"type": "content_block_stop", "index": 0}),
        (
            "message_delta",
            {
                "type": "message_delta",
                "delta": {"stop_reason": "end_turn", "stop_sequence": None},
                "usage": {"output_tokens": 3},
            },
        ),
        ("message_stop", {"type": "message_stop"}),
    ]
    return "".join(f"event: {name}\ndata: {json.dumps(data)}\n\n" for name, data in events).encode()


def codex_sse():
    def ev(kind, **fields):
        return f"event: {kind}\ndata: {json.dumps({'type': kind, **fields})}\n\n"

    item = {
        "type": "message",
        "id": "msg_codex_01",
        "role": "assistant",
        "status": "completed",
        "content": [{"type": "output_text", "text": "codex saw image", "annotations": []}],
    }
    return "".join(
        [
            ev("response.created", response={"id": "resp_img_01", "object": "response", "status": "in_progress"}),
            ev("response.output_item.added", output_index=0, item={**item, "content": []}),
            ev("response.output_item.done", output_index=0, item=item),
            ev("response.completed", response={"id": "resp_img_01", "status": "completed", "usage": {"input_tokens": 12, "output_tokens": 3, "total_tokens": 15}}),
        ]
    ).encode()


def pi_sse(model):
    common = {"id": "chatcmpl_img_01", "object": "chat.completion.chunk", "created": 1, "model": model}
    chunks = [
        {**common, "choices": [{"index": 0, "delta": {"role": "assistant", "content": "pi saw image"}, "finish_reason": None}]},
        {**common, "choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]},
        {**common, "choices": [], "usage": {"prompt_tokens": 10, "completion_tokens": 3, "total_tokens": 13}},
    ]
    return ("".join(f"data: {json.dumps(c)}\n\n" for c in chunks) + "data: [DONE]\n\n").encode()


def gemini_sse(text="agy saw image"):
    body = {
        "candidates": [
            {"content": {"role": "model", "parts": [{"text": text}]}, "index": 0, "finishReason": "STOP"}
        ],
        "usageMetadata": {"promptTokenCount": 10, "candidatesTokenCount": 3, "totalTokenCount": 13},
    }
    return f"data: {json.dumps(body)}\r\n\r\n".encode()


def make_handler(seen):
    class Handler(http.server.BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, *_args):
            pass

        def do_GET(self):
            if self.path == "/llm/openai/auth-mode":
                payload = b"api_key\n"
                self.send_response(200)
                self.send_header("Content-Type", "text/plain")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)
                return
            self.send_error(404)

        def do_POST(self):
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            path = urlsplit(self.path).path
            seen.append((path, body))
            if "count_tokens" in path:
                payload = json.dumps({"input_tokens": 10}).encode()
                self.respond(200, "application/json", payload)
            elif path == "/v1/messages":
                self.respond(200, "text/event-stream", claude_sse(body.get("model", "sonnet")))
            elif path == "/llm/openai/v1/responses":
                self.respond(200, "text/event-stream", codex_sse())
            elif path == "/llm/openrouter/v1/chat/completions":
                self.respond(200, "text/event-stream", pi_sse(body.get("model", "openrouter/auto")))
            elif ":streamGenerateContent" in path:
                self.respond(200, "text/event-stream", gemini_sse())
            else:
                self.send_error(404)

        def respond(self, code, ctype, payload):
            self.send_response(code)
            self.send_header("Content-Type", ctype)
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

    return Handler


def main():
    png_bytes = make_png()
    b64 = base64.b64encode(png_bytes).decode()
    seen = []

    with tempfile.TemporaryDirectory() as home, http.server.ThreadingHTTPServer(
        ("127.0.0.1", 0), make_handler(seen)
    ) as server:
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            home_path = Path(home)
            att_dir = home_path / ".botbox" / "attachments"
            att_dir.mkdir(parents=True)
            img_path = att_dir / "att-contract.png"
            img_path.write_bytes(png_bytes)

            base_url = f"http://127.0.0.1:{server.server_port}"

            # 1. Claude multimodal stream-json stdin
            claude_env = {
                "PATH": "/usr/local/bin:/usr/bin:/bin",
                "HOME": home,
                "TERM": "dumb",
                "LANG": "C.UTF-8",
                "ANTHROPIC_BASE_URL": base_url,
                "ANTHROPIC_API_KEY": "botbox-placeholder",
                "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
                "DISABLE_TELEMETRY": "1",
            }
            claude_input = (
                json.dumps(
                    {
                        "type": "user",
                        "message": {
                            "role": "user",
                            "content": [
                                {"type": "text", "text": "Inspect the attached image."},
                                {
                                    "type": "image",
                                    "source": {"type": "base64", "media_type": "image/png", "data": b64},
                                },
                            ],
                        },
                    }
                )
                + "\n"
            )
            p = subprocess.run(
                [
                    "claude", "-p", "--verbose", "--input-format", "stream-json",
                    "--output-format", "stream-json", "--dangerously-skip-permissions",
                    "--disallowedTools", "WebFetch,WebSearch", "--model", "sonnet",
                ],
                input=claude_input,
                text=True,
                capture_output=True,
                env=claude_env,
                cwd=home,
                timeout=30,
                check=False,
            )
            assert p.returncode == 0, (p.stdout[-1000:], p.stderr[-1000:])
            claude_reqs = [json.dumps(b) for path, b in seen if path == "/v1/messages"]
            assert any('"type": "image"' in r and b64 in r for r in claude_reqs), claude_reqs

            # 2. Codex --image=<path> before '-'
            codex_home = home_path / ".codex"
            codex_home.mkdir()
            (codex_home / "config.toml").write_text("check_for_update_on_startup = false\n", encoding="utf-8")
            codex_env = {
                **os.environ,
                "HOME": home,
                "CODEX_HOME": str(codex_home),
                "HTTP_PROXY": base_url,
                "NO_PROXY": "127.0.0.1",
                "OPENAI_API_KEY": "botbox-placeholder",
                "OPENAI_BASE_URL": base_url + "/llm/openai/v1",
            }
            p = subprocess.run(
                [
                    "/usr/local/bin/codex", "exec", "--json",
                    "--dangerously-bypass-approvals-and-sandbox", "--skip-git-repo-check",
                    f"--image={img_path}", "-", "--model", "gpt-6.1-sol",
                ],
                input="Describe this attached image.",
                text=True,
                capture_output=True,
                env=codex_env,
                cwd=home,
                timeout=30,
                check=False,
            )
            assert p.returncode == 0, (p.stdout[-1000:], p.stderr[-1000:])
            codex_reqs = [json.dumps(b) for path, b in seen if path == "/llm/openai/v1/responses"]
            assert any("input_image" in r and b64 in r for r in codex_reqs), codex_reqs

            # 3. Pi @<path>
            pi_dir = home_path / "pi-agent"
            pi_dir.mkdir()
            (pi_dir / "models.json").write_text(
                json.dumps({"providers": {"openrouter": {"baseUrl": base_url + "/llm/openrouter/v1"}}}),
                encoding="utf-8",
            )
            pi_env = dict(os.environ, PI_CODING_AGENT_DIR=str(pi_dir), PI_TELEMETRY="0")
            p = subprocess.run(
                [
                    "pi", "--mode", "json", "--offline", "--no-approve", "--no-extensions",
                    "--extension", "builtin:mcp", "--no-skills", "--no-prompt-templates",
                    "--provider", "openrouter", "--api-key", "botbox-placeholder",
                    "--session-dir", str(pi_dir / "sessions"), "--model", "openrouter/openrouter/auto",
                    f"@{img_path}",
                ],
                input="Describe this attached image.",
                text=True,
                capture_output=True,
                env=pi_env,
                cwd=home,
                timeout=30,
                check=False,
            )
            assert p.returncode == 0, (p.stdout[-1000:], p.stderr[-1000:])
            pi_reqs = [json.dumps(b) for path, b in seen if path == "/llm/openrouter/v1/chat/completions"]
            assert any("image_url" in r and b64 in r for r in pi_reqs), pi_reqs

            # 4. agy headless stream-json + agy acp initialize/prompt
            agy_env = {
                "HOME": home,
                "PATH": os.environ["PATH"],
                "GEMINI_API_KEY": "fixture-only",
                "GOOGLE_GEMINI_BASE_URL": base_url + "/llm/google",
            }
            p = subprocess.run(
                [
                    "agy", "--input-format", "stream-json", "--output-format", "stream-json",
                    "--dangerously-skip-permissions", "--settings", '{"modelProvider":"gemini"}',
                    "--model", "gemini-3.8-flash",
                ],
                input=json.dumps(
                    {
                        "event": "user",
                        "message": {"role": "user", "content": f"Inspect {img_path}"},
                    }
                )
                + "\n",
                text=True,
                capture_output=True,
                env=agy_env,
                cwd=home,
                timeout=30,
                check=False,
            )
            assert p.returncode == 0, (p.stdout[-1000:], p.stderr[-1000:])
            agy_reqs = [json.dumps(b) for path, b in seen if ":streamGenerateContent" in path]
            assert any("att-contract.png" in r for r in agy_reqs), agy_reqs

            # Check agy acp initialize + session/prompt
            cfg_dir = home_path / ".gemini" / "antigravity-cli"
            cfg_dir.mkdir(parents=True, exist_ok=True)
            (cfg_dir / "settings.json").write_text('{"modelProvider":"gemini"}', encoding="utf-8")
            seen_before_acp = len(seen)
            proc = subprocess.Popen(
                ["agy", "acp", "--sandbox", "--disable-telemetry", "--include-default-customizations=false"],
                cwd=home,
                env=agy_env,
                text=True,
                stdin=subprocess.PIPE,
                stdout=subprocess.PIPE,
                stderr=subprocess.DEVNULL,
            )
            try:
                def acp_req(rid, method, params):
                    proc.stdin.write(json.dumps({"jsonrpc": "2.0", "id": rid, "method": method, "params": params}) + "\n")
                    proc.stdin.flush()
                    for line in proc.stdout:
                        ev = json.loads(line)
                        if ev.get("id") == rid and "method" not in ev:
                            assert "error" not in ev, ev
                            return ev["result"]
                    raise AssertionError("ACP closed")

                init = acp_req(1, "initialize", {"protocolVersion": 1, "clientCapabilities": {}})
                prompt_caps = init.get("agentCapabilities", {}).get("promptCapabilities", {})
                assert "image" in prompt_caps, init
                sess = acp_req(2, "session/new", {"cwd": home, "mcpServers": []})
                prompt_blocks = [{"type": "text", "text": "Inspect this image"}]
                if prompt_caps.get("image"):
                    prompt_blocks.append({"type": "image", "mimeType": "image/png", "data": b64})
                res = acp_req(3, "session/prompt", {"sessionId": sess["sessionId"], "prompt": prompt_blocks})
                assert res.get("stopReason") == "end_turn", res
                if prompt_caps.get("image"):
                    acp_reqs = [json.dumps(b) for path, b in seen[seen_before_acp:] if ":streamGenerateContent" in path]
                    assert any("inlineData" in r and b64 in r for r in acp_reqs), acp_reqs
            finally:
                proc.terminate()
                proc.wait(timeout=5)
        finally:
            server.shutdown()
            thread.join(timeout=5)

    print("Passed offline sandbox image contracts for claude, codex, pi, agy, and agy-acp.")


if __name__ == "__main__":
    main()
