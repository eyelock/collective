"""security-scanner — thin HTTP wrapper around the SkillSpector CLI (ADR-0145).

The gateway calls this over plain internal HTTP (no Docker, no MCP); this
process is the only thing that shells out, and it shells out to a binary
baked into its own image, not a sibling container.

Auth (ADR-0031 item 3): the gateway's River worker runs with no partner JWT in
context, so it mints a short-lived call-token (RS256, same shape as
notifier->gateway internal dispatch) and sends it as `Authorization: Bearer
<token>`. /scan verifies the signature against the gateway's published JWKS
(GET {gateway}/v1/.well-known/jwks.json, cached) plus audience + exp.
No independent secret to provision — trust rides the collective's existing
signing key. /health stays unauthenticated (liveness probe only, same as
every Go service's own /health).

Cross-channel JWKS (ADR-0163): on the three-layer box this scanner is shared
infra serving BOTH channel gateways, so GATEWAY_URLS takes a comma-separated
list and verification tries each gateway's JWKS in turn. The channels share a
signing key today, but this must stay correct if they ever rotate
independently. GATEWAY_URL (single) remains as the one-stack/dev spelling.

POST /scan  {"skill_id": str, "files": {"<relative path>": "<content>", ...}}
            -> the parsed `skillspector scan --no-llm --format json` verdict.
            A malformed request is a 400 with the reason in "error".
            (skill_id identifies the caller's skill; the scan does not use it.)
GET  /health -> 200 once the skillspector CLI is importable.
"""

import errno
import json
import os
import shutil
import subprocess
import tempfile
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import jwt

PORT = int(os.environ.get("SECURITY_SCANNER_PORT", "7700"))
SKILLSPECTOR_BIN = os.environ.get("SKILLSPECTOR_BIN", "skillspector")
SCAN_TIMEOUT_SECS = int(os.environ.get("SCAN_TIMEOUT_SECS", "120"))
# GATEWAY_URLS (comma-separated, shared-infra deployments) wins over
# GATEWAY_URL (single, one-stack/dev) — see the cross-channel note above.
GATEWAY_URLS = [
    u.strip().rstrip("/")
    for u in (os.environ.get("GATEWAY_URLS") or os.environ.get("GATEWAY_URL", "")).split(",")
    if u.strip()
]
SECURITY_SCAN_AUDIENCE = "collective:internal/security-scan"  # must match services/gateway/skill_security.go's securityScannerAudience

# Lazily constructed on first use so the process can start (and /health can
# pass) before any gateway is reachable — matches every other service's
# tolerant-of-boot-order stance in this stack. PyJWKClient caches fetched keys
# internally, so this is one fetch per key rotation, not per request.
_jwks_clients = None


def _get_jwks_clients():
    global _jwks_clients
    if _jwks_clients is None:
        if not GATEWAY_URLS:
            raise RuntimeError("neither GATEWAY_URLS nor GATEWAY_URL is set — cannot verify call-tokens")
        _jwks_clients = [jwt.PyJWKClient(u + "/v1/.well-known/jwks.json") for u in GATEWAY_URLS]
    return _jwks_clients


def verify_call_token(auth_header):
    """Returns (ok, error_message). ok=False on any missing/invalid/expired token.

    Tries each configured gateway's JWKS in turn: the minting gateway's JWKS
    holds the token's kid and verifies it; a gateway with a different key
    rejects (kid miss or bad signature) and we move on. A token no configured
    gateway can verify fails with the last error.
    """
    if not auth_header or not auth_header.startswith("Bearer "):
        return False, "missing bearer token"
    token = auth_header[len("Bearer "):]
    last_err = "no gateway JWKS configured"
    try:
        clients = _get_jwks_clients()
    except Exception as e:  # noqa: BLE001
        return False, str(e)
    for client in clients:
        try:
            signing_key = client.get_signing_key_from_jwt(token)
            jwt.decode(token, signing_key.key, algorithms=["RS256"], audience=SECURITY_SCAN_AUDIENCE)
            return True, ""
        except Exception as e:  # noqa: BLE001 - any verification failure is a flat 401, detail logged not leaked
            last_err = str(e)
    return False, last_err


class BadRequest(Exception):
    """The request cannot be scanned; the message is the reason for the caller."""


def write_bundle(root, files):
    """Writes the request's files below root, which must be a resolved path."""
    for rel_path, content in files.items():
        if not isinstance(content, str):
            raise BadRequest(f"file content must be text: {rel_path}")
        if "\0" in rel_path:
            raise BadRequest("file name contains a NUL character")
        try:
            # The bundle is untrusted input: every file must resolve to a
            # location below the scan directory.
            dest = os.path.realpath(os.path.join(root, rel_path))
            if not dest.startswith(root + os.sep):
                raise BadRequest(f"invalid path in bundle: {rel_path}")
            os.makedirs(os.path.dirname(dest), exist_ok=True)
            with open(dest, "w", encoding="utf-8") as f:
                f.write(content)
        except UnicodeEncodeError:
            raise BadRequest(f"file name or content is not valid Unicode: {rel_path}") from None
        except (FileExistsError, IsADirectoryError, NotADirectoryError):
            raise BadRequest(f"name is used as both a file and a folder: {rel_path}") from None
        except OSError as e:
            if e.errno != errno.ENAMETOOLONG:
                raise  # the service's fault, not the request's
            raise BadRequest(f"file name is too long: {rel_path}") from None


def run_scan(files):
    if files is not None and not isinstance(files, dict):
        return {"error": "files must be an object of name to content"}, 400
    if not files:
        return {"error": "no files provided"}, 400

    tmpdir = tempfile.mkdtemp(prefix="scan-")
    try:
        try:
            write_bundle(os.path.realpath(tmpdir), files)
        except BadRequest as e:
            return {"error": str(e)}, 400

        try:
            proc = subprocess.run(
                [SKILLSPECTOR_BIN, "scan", tmpdir, "--no-llm", "--format", "json"],
                capture_output=True,
                text=True,
                timeout=SCAN_TIMEOUT_SECS,
            )
        except subprocess.TimeoutExpired:
            return {"error": "scan timed out"}, 504
        except FileNotFoundError:
            return {"error": "skillspector CLI not found in image"}, 500

        # skillspector's documented exit codes: 0 (score<=50), 1 (score>50), 2 (error).
        # Both 0 and 1 are a completed scan; only 2 is an actual tool failure.
        if proc.returncode == 2:
            return {"error": "skillspector scan failed", "stderr": proc.stderr[-4000:]}, 500

        try:
            verdict = json.loads(proc.stdout)
        except json.JSONDecodeError:
            return {"error": "could not parse skillspector output", "stdout": proc.stdout[-4000:]}, 500

        return verdict, 200
    finally:
        shutil.rmtree(tmpdir, ignore_errors=True)


class Handler(BaseHTTPRequestHandler):
    def _write_json(self, status, payload):
        body = json.dumps(payload).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _read_body(self):
        header = self.headers.get("Content-Length", "0").strip()
        # int() alone takes "-1", and reading -1 bytes waits for the caller to hang up.
        if not (header.isascii() and header.isdigit()):
            raise BadRequest("invalid Content-Length header")
        try:
            length = int(header)
            raw = self.rfile.read(length) if length else b""
        except (ValueError, OverflowError, MemoryError):
            raise BadRequest("invalid Content-Length header") from None
        try:
            body = json.loads(raw or b"{}")
        except (ValueError, RecursionError):  # ValueError covers bad UTF-8 too
            raise BadRequest("invalid JSON body") from None
        if not isinstance(body, dict):
            raise BadRequest("body must be a JSON object")
        return body

    def do_GET(self):
        if self.path == "/health":
            self._write_json(200, {"status": "ok"})
            return
        self._write_json(404, {"error": "not found"})

    def do_POST(self):
        if self.path != "/scan":
            self._write_json(404, {"error": "not found"})
            return
        ok, err = verify_call_token(self.headers.get("Authorization"))
        if not ok:
            self._write_json(401, {"error": "unauthorized: " + err})
            return
        try:
            body = self._read_body()
        except BadRequest as e:
            self._write_json(400, {"error": str(e)})
            return
        result, status = run_scan(body.get("files"))
        self._write_json(status, result)

    def log_message(self, fmt, *args):
        # Plain stdout line, picked up by the container's json-file log driver
        # the same as every other service (docker-compose.yml x-logging).
        print(f"{self.address_string()} - {fmt % args}")


if __name__ == "__main__":
    server = ThreadingHTTPServer(("0.0.0.0", PORT), Handler)
    print(f"security-scanner listening on :{PORT}")
    server.serve_forever()
