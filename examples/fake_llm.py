#!/usr/bin/env python3
"""A tiny offline OpenAI-compatible planner for demos and judge runs.

It returns a valid JSON plan with no network and no API key. The plan is still
validated by Cartwright before any action reaches the engine.
"""
from http.server import BaseHTTPRequestHandler, HTTPServer
import json

PLAN = {"actions": [
    {"kind": "search", "args": {"query": "Oat milk"}, "rationale": "compare oat milk"},
    {"kind": "search", "args": {"query": "Bananas"}, "rationale": "compare bananas"},
    {"kind": "compare", "args": {"item_id": "item-01"}, "rationale": "choose best"},
    {"kind": "compare", "args": {"item_id": "item-02"}, "rationale": "choose best"},
    {"kind": "cart_read", "args": {}, "rationale": "verify basket"},
    {"kind": "halt", "args": {"reason": "checkout reached by policy"}, "rationale": "stop"},
]}


class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        if self.path not in ("/v1/chat/completions", "/chat/completions", "/v1/messages"):
            self.send_error(404)
            return
        length = int(self.headers.get("Content-Length", 0))
        self.rfile.read(length)
        if self.path.startswith("/v1/messages"):
            body = {
                "content": [{"type": "text", "text": json.dumps(PLAN)}],
                "usage": {"input_tokens": 120, "output_tokens": 80},
            }
        else:
            body = {
                "choices": [{"message": {"content": json.dumps(PLAN)}}],
                "usage": {"prompt_tokens": 120, "completion_tokens": 80},
            }
        raw = json.dumps(body).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def log_message(self, *_):
        pass


if __name__ == "__main__":
    HTTPServer(("127.0.0.1", 8095), Handler).serve_forever()
