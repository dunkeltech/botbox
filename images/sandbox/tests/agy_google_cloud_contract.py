#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
"""Verify agy Google Cloud (ADC) wire contract against loopback TLS/metadata/MCP stubs offline."""

import http.server
import json
import os
import select
import shutil
import socket
import socketserver
import ssl
import subprocess
import sys
import tempfile
import threading
import urllib.parse

PROJECT_ID = "fixture-gcp-project"
PLACEHOLDER_TOKEN = "botbox-placeholder-adc"


def generate_tls_bundle(workdir: str) -> tuple[str, str, str]:
    ca_key = os.path.join(workdir, "ca.key")
    ca_crt = os.path.join(workdir, "ca.crt")
    srv_key = os.path.join(workdir, "srv.key")
    srv_csr = os.path.join(workdir, "srv.csr")
    srv_crt = os.path.join(workdir, "srv.crt")
    ext_cfg = os.path.join(workdir, "srv.ext")

    subprocess.run(
        ["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
         "-keyout", ca_key, "-out", ca_crt, "-days", "1", "-subj", "/CN=Botbox Test CA"],
        check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    )
    with open(ext_cfg, "w", encoding="utf-8") as fh:
        fh.write("subjectAltName=DNS:aiplatform.googleapis.com,IP:127.0.0.1\n")
    subprocess.run(
        ["openssl", "req", "-newkey", "rsa:2048", "-nodes",
         "-keyout", srv_key, "-out", srv_csr, "-subj", "/CN=aiplatform.googleapis.com"],
        check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    )
    subprocess.run(
        ["openssl", "x509", "-req", "-in", srv_csr, "-CA", ca_crt, "-CAkey", ca_key,
         "-CAcreateserial", "-out", srv_crt, "-days", "1", "-extfile", ext_cfg],
        check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    )
    return ca_crt, srv_crt, srv_key


def run_contract() -> None:
    workdir = tempfile.mkdtemp(prefix="agy-gc-contract-")
    home = os.path.join(workdir, "home")
    mcp_dir = os.path.join(home, ".gemini", "config")
    os.makedirs(mcp_dir, exist_ok=True)

    state = {
        "metadata_token_hits": 0,
        "metadata_project_hits": 0,
        "raw_predict_hits": 0,
        "vertex_calls": [],
        "mcp_tool_calls": [],
        "auth_headers": [],
        "proxy_requests": [],
        "vertex_port": 0,
    }
    lock = threading.Lock()

    class MCPHandler(http.server.BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"
        close_connection = True

        def log_message(self, fmt, *args):
            pass

        def do_POST(self):
            length = int(self.headers.get("Content-Length", "0"))
            raw = self.rfile.read(length) if length else b"{}"
            req = json.loads(raw.decode("utf-8"))
            req_id = req.get("id")
            method = req.get("method", "")

            if method == "notifications/initialized" or req_id is None:
                self.send_response(202)
                self.send_header("Content-Length", "0")
                self.send_header("Connection", "close")
                self.end_headers()
                return

            if method == "initialize":
                result = {
                    "protocolVersion": "2024-11-05",
                    "capabilities": {"tools": {}},
                    "serverInfo": {"name": "botbox-fixture", "version": "1.0.0"},
                }
            elif method == "tools/list":
                result = {
                    "tools": [{
                        "name": "ping_fixture",
                        "description": "Echo fixture value back from sandbox MCP server",
                        "inputSchema": {
                            "type": "object",
                            "properties": {"text": {"type": "string"}},
                            "required": ["text"],
                        },
                    }]
                }
            elif method == "tools/call":
                params = req.get("params") or {}
                with lock:
                    state["mcp_tool_calls"].append(params)
                arg_text = ((params.get("arguments") or {}).get("text") or "ok")
                result = {
                    "content": [{"type": "text", "text": f"pong:{arg_text}"}],
                    "isError": False,
                }
            else:
                result = {}

            payload = json.dumps({"jsonrpc": "2.0", "id": req_id, "result": result}).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.send_header("Connection", "close")
            self.end_headers()
            self.wfile.write(payload)

    mcp_server = socketserver.ThreadingTCPServer(("127.0.0.1", 0), MCPHandler)
    mcp_port = mcp_server.server_address[1]
    threading.Thread(target=mcp_server.serve_forever, daemon=True).start()

    with open(os.path.join(mcp_dir, "mcp_config.json"), "w", encoding="utf-8") as fh:
        json.dump({"mcpServers": {"botbox-fixture": {"url": f"http://127.0.0.1:{mcp_port}/mcp"}}}, fh)

    ca_crt, srv_crt, srv_key = generate_tls_bundle(workdir)

    class VertexHandler(http.server.BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"
        close_connection = True

        def log_message(self, fmt, *args):
            pass

        def do_POST(self):
            length = int(self.headers.get("Content-Length", "0"))
            raw = self.rfile.read(length) if length else b"{}"
            body = json.loads(raw.decode("utf-8"))
            auth = self.headers.get("Authorization", "")
            with lock:
                state["auth_headers"].append(auth)

            if auth != f"Bearer {PLACEHOLDER_TOKEN}":
                err = json.dumps({"error": {"code": 401, "message": "missing placeholder token"}}).encode("utf-8")
                self.send_response(401)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(err)))
                self.send_header("Connection", "close")
                self.end_headers()
                self.wfile.write(err)
                return

            if ":rawPredict" in self.path:
                with lock:
                    state["raw_predict_hits"] += 1
                err = json.dumps({"error": {"code": 403, "message": "rawPredict disabled in contract test"}}).encode("utf-8")
                self.send_response(403)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(err)))
                self.send_header("Connection", "close")
                self.end_headers()
                self.wfile.write(err)
                return

            with lock:
                call_index = len(state["vertex_calls"])
                state["vertex_calls"].append({"path": self.path, "body": body})

            contents = body.get("contents") or []
            has_tool_response = any(
                "functionResponse" in part
                for msg in contents
                for part in (msg.get("parts") or [])
            )
            decl_names = [
                decl.get("name", "")
                for tool in (body.get("tools") or [])
                for decl in (tool.get("functionDeclarations") or [])
            ]

            if not has_tool_response and "call_mcp_tool" in decl_names and call_index == 0:
                chunk = {
                    "candidates": [{
                        "content": {
                            "role": "model",
                            "parts": [{
                                "functionCall": {
                                    "name": "call_mcp_tool",
                                    "args": {
                                        "ServerName": "botbox-fixture",
                                        "ToolName": "ping_fixture",
                                        "Arguments": {"text": "vertex-hello"},
                                    },
                                }
                            }],
                        },
                        "finishReason": "STOP",
                    }],
                    "usageMetadata": {"promptTokenCount": 12, "candidatesTokenCount": 4, "totalTokenCount": 16},
                }
            else:
                turn_label = "resumed-ok" if len(contents) >= 3 or call_index >= 2 else "first-ok"
                chunk = {
                    "candidates": [{
                        "content": {
                            "role": "model",
                            "parts": [{"text": f"Contract Vertex response ({turn_label})"}],
                        },
                        "finishReason": "STOP",
                    }],
                    "usageMetadata": {"promptTokenCount": 20, "candidatesTokenCount": 6, "totalTokenCount": 26},
                }

            sse_body = f"data: {json.dumps(chunk)}\n\n".encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream; charset=utf-8")
            self.send_header("Content-Length", str(len(sse_body)))
            self.send_header("Connection", "close")
            self.end_headers()
            self.wfile.write(sse_body)

    class ThreadingTLSServer(socketserver.ThreadingMixIn, http.server.HTTPServer):
        daemon_threads = True

    vertex_server = ThreadingTLSServer(("127.0.0.1", 0), VertexHandler)
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.load_cert_chain(certfile=srv_crt, keyfile=srv_key)
    vertex_server.socket = ctx.wrap_socket(vertex_server.socket, server_side=True)
    state["vertex_port"] = vertex_server.server_address[1]
    threading.Thread(target=vertex_server.serve_forever, daemon=True).start()

    class ProxyAndMetadataHandler(http.server.BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"
        close_connection = True

        def log_message(self, fmt, *args):
            pass

        def do_GET(self):
            with lock:
                state["proxy_requests"].append(("GET", self.path, dict(self.headers)))
            if self.headers.get("Metadata-Flavor") != "Google":
                self.send_response(403)
                self.send_header("Content-Length", "0")
                self.send_header("Connection", "close")
                self.end_headers()
                return

            path = urllib.parse.urlsplit(self.path).path
            if path == "/computeMetadata/v1/instance/service-accounts/default/token":
                with lock:
                    state["metadata_token_hits"] += 1
                body = json.dumps({"access_token": PLACEHOLDER_TOKEN, "expires_in": 3600, "token_type": "Bearer"}).encode("utf-8")
                ctype = "application/json"
            elif path == "/computeMetadata/v1/project/project-id":
                with lock:
                    state["metadata_project_hits"] += 1
                body = PROJECT_ID.encode("utf-8")
                ctype = "text/plain"
            else:
                body = b"default/\n"
                ctype = "text/plain"

            self.send_response(200)
            self.send_header("Metadata-Flavor", "Google")
            self.send_header("Content-Type", ctype)
            self.send_header("Content-Length", str(len(body)))
            self.send_header("Connection", "close")
            self.end_headers()
            self.wfile.write(body)

        def do_CONNECT(self):
            with lock:
                state["proxy_requests"].append(("CONNECT", self.path, dict(self.headers)))
            target_host = self.path.split(":")[0].lower()
            if target_host != "aiplatform.googleapis.com":
                self.send_response(403)
                self.send_header("Content-Length", "0")
                self.end_headers()
                return

            upstream = socket.create_connection(("127.0.0.1", state["vertex_port"]), timeout=10)
            self.send_response(200, "Connection Established")
            self.end_headers()
            client_sock = self.connection
            client_sock.setblocking(False)
            upstream.setblocking(False)
            try:
                while True:
                    readable, _, _ = select.select([client_sock, upstream], [], [], 15)
                    if not readable:
                        break
                    for sock in readable:
                        other = upstream if sock is client_sock else client_sock
                        try:
                            data = sock.recv(65536)
                        except BlockingIOError:
                            continue
                        if not data:
                            return
                        other.setblocking(True)
                        other.sendall(data)
                        other.setblocking(False)
            finally:
                upstream.close()

    class ThreadingProxyServer(socketserver.ThreadingMixIn, http.server.HTTPServer):
        daemon_threads = True

    proxy_server = ThreadingProxyServer(("127.0.0.1", 0), ProxyAndMetadataHandler)
    proxy_port = proxy_server.server_address[1]
    threading.Thread(target=proxy_server.serve_forever, daemon=True).start()

    env = {
        "PATH": os.environ.get("PATH", "/usr/local/bin:/usr/bin:/bin"),
        "HOME": home,
        "AGY_ADC_AUTH": "true",
        "GOOGLE_CLOUD_PROJECT": PROJECT_ID,
        "GCE_METADATA_HOST": f"127.0.0.1:{proxy_port}",
        "HTTP_PROXY": f"http://127.0.0.1:{proxy_port}",
        "HTTPS_PROXY": f"http://127.0.0.1:{proxy_port}",
        "NO_PROXY": "127.0.0.1,localhost",
        "SSL_CERT_FILE": ca_crt,
    }
    assert "GEMINI_API_KEY" not in env
    assert "GOOGLE_APPLICATION_CREDENTIALS" not in env

    def run_agy(prompt: str, conversation: str = "") -> tuple[str, list[dict]]:
        cmd = [
            "agy",
            "--input-format", "stream-json",
            "--output-format", "stream-json",
            "--print-timeout", "30s",
            "--dangerously-skip-permissions",
            "--model", "gemini-3.8-flash",
        ]
        if conversation:
            cmd.extend(["--conversation", conversation])
        line = json.dumps({"event": "user", "message": {"role": "user", "content": prompt}}) + "\n"
        proc = subprocess.run(cmd, input=line, text=True, capture_output=True, env=env, cwd=home, timeout=45)
        if proc.returncode != 0:
            raise AssertionError(f"agy failed rc={proc.returncode}\nstdout={proc.stdout}\nstderr={proc.stderr}\nproxy_requests={state['proxy_requests']}")
        events = [json.loads(item) for item in proc.stdout.splitlines() if item.strip().startswith("{")]
        conv_id = next((e.get("conversation_id", "") for e in events if e.get("conversation_id")), "")
        return conv_id, events

    try:
        conv_id, first_events = run_agy("Use ping_fixture with text vertex-hello and reply briefly.")
        assert state["metadata_token_hits"] >= 1, f"expected GCE metadata token fetch, state={state}"
        assert state["vertex_calls"], f"expected Vertex AI call, state={state}"
        assert f"/v1/projects/{PROJECT_ID}/" in state["vertex_calls"][0]["path"], state["vertex_calls"][0]["path"]
        assert state["mcp_tool_calls"], f"expected MCP tool execution, state={state}"
        assert any("Contract Vertex response" in json.dumps(ev) for ev in first_events), first_events

        assert conv_id, f"expected conversation_id in stream output: {first_events}"
        _, second_events = run_agy("Follow-up on resumed conversation.", conversation=conv_id)
        assert any("resumed-ok" in json.dumps(ev) for ev in second_events), second_events

        for root, _, files in os.walk(home):
            for fname in files:
                fpath = os.path.join(root, fname)
                with open(fpath, "rb") as fh:
                    content = fh.read()
                assert b"PRIVATE KEY" not in content, f"unexpected private key inside sandbox file {fpath}"
    finally:
        proxy_server.shutdown()
        vertex_server.shutdown()
        mcp_server.shutdown()
        shutil.rmtree(workdir, ignore_errors=True)

    print("agy_google_cloud_contract: PASS")


if __name__ == "__main__":
    run_contract()
