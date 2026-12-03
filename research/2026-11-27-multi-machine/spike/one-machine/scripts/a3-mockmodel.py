#!/usr/bin/env python3
# A3. Runs ON the track A machine (python3 -I a3-mockmodel.py <port> <log>),
# listening on 127.0.0.1 only. A text-only stand-in for a vendor model API,
# after the event shapes of internal/server/mockmodel_integration_test.go:
# streaming Anthropic /v1/messages (Claude Code, OpenCode's anthropic
# provider) and streaming OpenAI /v1/responses (Codex). Every request gets
# the answer "mock answer"; a WebSocket upgrade gets 426 so Codex falls back
# to HTTP. Each request's method and path go to <log>.
import json
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PORT = int(sys.argv[1])
LOG = sys.argv[2]
ANSWER = "mock answer"


def sse(handler, events):
    handler.send_response(200)
    handler.send_header("Content-Type", "text/event-stream")
    handler.send_header("Cache-Control", "no-cache")
    handler.send_header("Connection", "close")
    handler.close_connection = True
    handler.end_headers()
    for ev in events:
        data = "event: %s\ndata: %s\n\n" % (ev["type"], json.dumps(ev))
        handler.wfile.write(data.encode())
        handler.wfile.flush()


class H(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        with open(LOG, "a") as f:
            f.write("%s %s\n" % (self.command, self.path))

    def do_GET(self):
        self.log_message("")
        if self.headers.get("Upgrade"):
            self.send_response(426)
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        body = b'{"data":[{"id":"mock-model","type":"model","display_name":"mock"}],"object":"list","models":[]}'
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(n) if n else b"{}"
        self.log_message("")
        try:
            req = json.loads(raw or b"{}")
        except ValueError:
            req = {}
        model = req.get("model", "mock-model")
        path = self.path.split("?")[0]
        if path.endswith("/messages/count_tokens"):
            body = b'{"input_tokens": 10}'
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        elif path.endswith("/messages"):
            sse(self, [
                {"type": "message_start", "message": {"id": "msg_mock", "type": "message", "role": "assistant",
                 "model": model, "content": [], "stop_reason": None, "stop_sequence": None,
                 "usage": {"input_tokens": 10, "output_tokens": 0}}},
                {"type": "content_block_start", "index": 0, "content_block": {"type": "text", "text": ""}},
                {"type": "content_block_delta", "index": 0, "delta": {"type": "text_delta", "text": ANSWER}},
                {"type": "content_block_stop", "index": 0},
                {"type": "message_delta", "delta": {"stop_reason": "end_turn", "stop_sequence": None},
                 "usage": {"output_tokens": 5}},
                {"type": "message_stop"},
            ])
        elif path.endswith("/responses"):
            item = {"id": "msg_mock", "type": "message", "role": "assistant", "status": "completed",
                    "content": [{"type": "output_text", "text": ANSWER, "annotations": []}]}
            sse(self, [
                {"type": "response.created", "response": {"id": "resp_mock", "object": "response", "model": model,
                 "status": "in_progress", "output": []}},
                {"type": "response.output_item.added", "output_index": 0, "item": {"id": "msg_mock", "type": "message",
                 "role": "assistant", "status": "in_progress", "content": []}},
                {"type": "response.output_text.delta", "output_index": 0, "item_id": "msg_mock", "content_index": 0,
                 "delta": ANSWER},
                {"type": "response.output_item.done", "output_index": 0, "item": item},
                {"type": "response.completed", "response": {"id": "resp_mock", "object": "response", "model": model,
                 "status": "completed", "output": [item],
                 "usage": {"input_tokens": 10, "output_tokens": 5, "total_tokens": 15}}},
            ])
        else:
            self.send_response(404)
            self.send_header("Content-Length", "0")
            self.end_headers()


ThreadingHTTPServer(("127.0.0.1", PORT), H).serve_forever()
