#!/usr/bin/env python3
"""Stand in for the Slack Web API on loopback, for the e2e chapters.

Usage: fake-slack-server.py <port-file> <message-log>

It picks a free port and writes it to <port-file>, answers auth.test, and
appends the body of every chat.postMessage to <message-log>, one per line.
"""

import json
import os
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        if self.path.endswith("/chat.postMessage"):
            with open(sys.argv[2], "a") as log:
                log.write(json.dumps(json.loads(body)) + "\n")
            self._answer({"ok": True, "ts": "1.000001"})
        elif self.path.endswith("/auth.test"):
            self._answer({"ok": True, "url": "https://e2e.slack.invalid/", "team": "e2e", "team_id": "TE2E"})
        else:
            self._answer({"ok": False, "error": "unknown_method"})

    def _answer(self, payload):
        data = json.dumps(payload).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *args):
        pass


server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
with open(sys.argv[1] + ".tmp", "w") as port_file:
    port_file.write(str(server.server_address[1]))
os.replace(sys.argv[1] + ".tmp", sys.argv[1])
server.serve_forever()
