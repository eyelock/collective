#!/usr/bin/env python3
"""Terminate TLS on loopback in front of an HTTP server.

Usage: tls-proxy.py <cert> <key> <upstream host:port> <port-file>

ynh refuses http:// addresses, so chapter 41 installs from the registry through
this. It picks a free port and writes it to <port-file>.
"""

import http.client
import ssl
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

CERT, KEY, UPSTREAM, PORT_FILE = sys.argv[1:5]

# Headers that describe one connection, not the request or response.
HOP = {"connection", "content-length", "host", "keep-alive", "transfer-encoding"}


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        self._forward()

    def do_POST(self):
        self._forward()

    def _body(self):
        if self.headers.get("Transfer-Encoding", "").lower() != "chunked":
            return self.rfile.read(int(self.headers.get("Content-Length") or 0))
        body = b""
        while size := int(self.rfile.readline().split(b";")[0], 16):
            body += self.rfile.read(size)
            self.rfile.readline()
        self.rfile.readline()
        return body

    def _forward(self):
        body = self._body()
        headers = {k: v for k, v in self.headers.items() if k.lower() not in HOP}
        upstream = http.client.HTTPConnection(UPSTREAM, timeout=30)
        try:
            upstream.request(self.command, self.path, body or None, headers)
            res = upstream.getresponse()
            payload = res.read()
            self.send_response(res.status)
            for name, value in res.getheaders():
                if name.lower() not in HOP | {"date", "server"}:
                    self.send_header(name, value)
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)
        finally:
            upstream.close()

    def log_message(self, *args):
        pass


context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
context.minimum_version = ssl.TLSVersion.TLSv1_2
context.load_cert_chain(CERT, KEY)
server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
server.socket = context.wrap_socket(server.socket, server_side=True)
with open(PORT_FILE, "w", encoding="utf-8") as f:
    f.write(str(server.server_address[1]))
server.serve_forever()
