#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-or-later
"""A stand-in model server for tests that need a model to exist but never chat with it.

It answers the model-listing and model-detail calls of an Ollama-style server with one model,
so Syntaxis can add it as a provider and a session can be created. Listens on 0.0.0.0:11999.
"""
import http.server
import json


class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def _send(self, body):
        data = json.dumps(body).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if self.path.startswith("/api/tags"):
            self._send({"models": [{"name": "test-model:7b", "digest": "d1", "size": 1,
                                    "details": {"family": "x", "parameter_size": "7B"}}]})
        else:
            self._send({})

    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length", 0)))
        self._send({"details": {"family": "x"}, "model_info": {"x.context_length": 8192},
                    "capabilities": ["completion", "tools"]})


http.server.HTTPServer(("0.0.0.0", 11999), Handler).serve_forever()
