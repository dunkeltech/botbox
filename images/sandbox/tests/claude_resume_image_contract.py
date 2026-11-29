# SPDX-License-Identifier: AGPL-3.0-only

"""Check how the pinned `claude -p --output-format stream-json` reports an image Read, offline.

A bot that resumed after a host approval downloaded a photo and opened it with
Read. Claude Code writes that tool result as one stream-json record and copies
the base64 image twice (message content and tool_use_result), so the record was
larger than the engine's 1 MiB record cap and the turn failed with
engine.stream_format_invalid. The engine now drops those payload strings while
it reads a record (ADR-0004). This contract fails when a CLI update moves the
image data or stops resuming the session.

The engine fixture backend/internal/engine/testdata/claude_resume_image.jsonl.gz
is the gzipped stdout of `--print` (the resumed turn). Refresh it after a CLI
update.
"""

import base64
import http.server
import json
import struct
import subprocess
import sys
import tempfile
import threading
import zlib
from pathlib import Path

# The engine keeps at most this many bytes of one record (backend/internal/engine/stream.go).
RECORD_CAP = 1 << 20
PROMPT = "Save the photo from https://images.example.test/photo.png as ~/downloads/hero/photo.png."
STEPS = {
    # First turn: the egress proxy blocks the new host and the group pauses for approval.
    1: [
        [("thinking", "The photo host may be blocked."),
         ("tool_use", "Bash", {"command": "printf 'curl: (56) CONNECT tunnel failed, response 403\\n' >&2; exit 56",
                               "description": "Download the photo"})],
        [("text", "I could not download the photo because the host needs approval.")],
    ],
    # Resumed turn after the approval: the same steps as the screencast failure.
    2: [
        [("thinking", "Check the host again."),
         ("tool_use", "Bash", {"command": "test -s ~/incoming/photo.png && echo reachable",
                               "description": "Recheck whether the image host is now reachable"})],
        [("text", "The host is reachable now. Downloading."),
         ("tool_use", "Bash", {"command": "mkdir -p ~/downloads/hero && cp ~/incoming/photo.png ~/downloads/hero/ "
                                          "&& cd ~/downloads/hero && ls -l photo.png",
                               "description": "Download the photo into its own folder"})],
        [("tool_use", "Read", {"file_path": "{home}/downloads/hero/photo.png"})],
        [("text", "Saved the photo as ~/downloads/hero/photo.png.")],
    ],
}


def png(width, height):
    """A valid RGB PNG with stored (uncompressed) deflate blocks.

    The file is as large as a downloaded photo, but its pixels repeat, so the
    gzipped fixture stays small.
    """
    raw = (b"\x00" + bytes([0x6a, 0x8f, 0xb4]) * width) * height

    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))

    header = struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0)
    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", header) + chunk(b"IDAT", zlib.compress(raw, 0)) + chunk(b"IEND", b"")


def sse(name, **fields):
    return f"event: {name}\ndata: {json.dumps({'type': name, **fields})}\n\n"


def reply_blocks(body, home):
    """Pick the scripted reply from the prompts and steps already in the request."""
    messages = body.get("messages", [])
    prompts = [i for i, m in enumerate(messages) if m["role"] == "user" and not (
        isinstance(m["content"], list) and any(b.get("type") == "tool_result" for b in m["content"]))]
    turn = min(len(prompts), max(STEPS))
    step = sum(1 for m in messages[prompts[-1]:] if m["role"] == "assistant") if prompts else 0
    steps = STEPS[turn]
    blocks = steps[min(step, len(steps) - 1)]
    return [tuple(json.loads(json.dumps(part).replace("{home}", home)) if isinstance(part, dict) else part
                  for part in block) for block in blocks]


def make_handler(home, seen):
    class Provider(http.server.BaseHTTPRequestHandler):
        def log_message(self, *_args):
            pass

        def do_POST(self):
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            if "count_tokens" in self.path:
                self.respond("application/json", json.dumps({"input_tokens": 10}).encode())
                return
            # Side requests without tools get a plain text answer.
            blocks = reply_blocks(body, home) if body.get("tools") else [("text", "ok")]
            seen.append([block[0] for block in blocks])
            rid = f"msg_fixture_{len(seen):02d}"
            usage = {"input_tokens": 10, "output_tokens": 0,
                     "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0}
            data = [sse("message_start", message={"id": rid, "type": "message", "role": "assistant",
                                                  "model": body.get("model"), "content": [], "stop_reason": None,
                                                  "stop_sequence": None, "usage": usage})]
            stop = "end_turn"
            for index, block in enumerate(blocks):
                if block[0] == "thinking":
                    data += [sse("content_block_start", index=index, content_block={"type": "thinking", "thinking": ""}),
                             sse("content_block_delta", index=index, delta={"type": "thinking_delta", "thinking": block[1]}),
                             sse("content_block_delta", index=index, delta={"type": "signature_delta", "signature": "c2ln"})]
                elif block[0] == "text":
                    data += [sse("content_block_start", index=index, content_block={"type": "text", "text": ""}),
                             sse("content_block_delta", index=index, delta={"type": "text_delta", "text": block[1]})]
                else:
                    stop = "tool_use"
                    tool_id = f"toolu_fixture_{len(seen):02d}_{index}"
                    data += [sse("content_block_start", index=index,
                                 content_block={"type": "tool_use", "id": tool_id, "name": block[1], "input": {}}),
                             sse("content_block_delta", index=index,
                                 delta={"type": "input_json_delta", "partial_json": json.dumps(block[2])})]
                data.append(sse("content_block_stop", index=index))
            data += [sse("message_delta", delta={"stop_reason": stop, "stop_sequence": None}, usage={"output_tokens": 3}),
                     sse("message_stop")]
            self.respond("text/event-stream", "".join(data).encode())

        def respond(self, content_type, payload):
            self.send_response(200)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

    return Provider


def claude(env, home, session=None):
    # Same arguments as a managed chat turn (backend/internal/agent/cli.go).
    args = ["claude", "-p", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json",
            "--dangerously-skip-permissions", "--disallowedTools", "WebFetch,WebSearch", "--model", "sonnet"]
    if session:
        args += ["--resume", session]
    proc = subprocess.run(args, input=json.dumps({"type": "user", "message": {"role": "user", "content": PROMPT}}) + "\n",
                          text=True, capture_output=True, env=env, cwd=home, timeout=60, check=False)
    assert proc.returncode == 0, (session, proc.stdout[-2000:], proc.stderr[-2000:])
    records = [json.loads(line) for line in proc.stdout.splitlines() if line.strip()]
    return proc.stdout, records


def run():
    seen = []
    with tempfile.TemporaryDirectory() as home, \
            http.server.ThreadingHTTPServer(("127.0.0.1", 0), make_handler(home, seen)) as server:
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            # No host login or provider secret is available to this test process.
            env = {"PATH": "/usr/local/bin:/usr/bin:/bin", "HOME": home, "TERM": "dumb", "LANG": "C.UTF-8",
                   "ANTHROPIC_BASE_URL": f"http://127.0.0.1:{server.server_port}",
                   "ANTHROPIC_API_KEY": "botbox-placeholder",
                   "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1", "DISABLE_TELEMETRY": "1"}
            _, first = claude(env, home)
            session = first[0]["session_id"]
            # The approved host now serves the photo. Claude Code sends images
            # up to about 500 KB unchanged and re-encodes larger ones, so this
            # 480 KB file stays as large as the 457 KB screencast photo.
            image = png(400, 400)
            Path(home, "incoming").mkdir()
            Path(home, "incoming", "photo.png").write_bytes(image)
            stdout, resumed = claude(env, home, session)
        finally:
            server.shutdown()
            thread.join(timeout=5)
    return stdout, first, resumed, base64.b64encode(image).decode(), seen


def check(first, resumed, encoded, seen):
    assert first[-1].get("type") == "result" and first[-1].get("subtype") == "success", first[-1]
    assert resumed[0].get("type") == "system" and resumed[0].get("session_id") == first[0]["session_id"], resumed[0]
    assert resumed[-1].get("type") == "result" and resumed[-1].get("subtype") == "success", resumed[-1]
    assert ["thinking", "tool_use"] in seen and ["text"] in seen, seen

    reads = [r for r in resumed if r.get("type") == "user" and r["message"]["content"][0].get("type") == "tool_result"
             and isinstance(r["message"]["content"][0].get("content"), list)]
    assert len(reads) == 1, [r.get("type") for r in resumed]
    record = reads[0]
    blocks = record["message"]["content"][0]["content"]
    images = [b for b in blocks if b.get("type") == "image"]
    assert images and images[0]["source"]["type"] == "base64", blocks
    assert images[0]["source"]["data"] == encoded, "CLI re-encoded the image"
    assert record["tool_use_result"]["file"]["base64"] == encoded, record.get("tool_use_result", {}).keys()
    size = len(json.dumps(record, separators=(",", ":")))
    assert size > RECORD_CAP, size
    return size


def main():
    stdout, first, resumed, encoded, seen = run()
    if sys.argv[1:2] == ["--print"]:
        sys.stdout.write(stdout)
        return
    size = check(first, resumed, encoded, seen)
    print(f"official Claude CLI: resumed image Read is one {size}-byte stream-json record "
          "with the image at message.content[].content[].source.data and tool_use_result.file.base64")


if __name__ == "__main__":
    main()
