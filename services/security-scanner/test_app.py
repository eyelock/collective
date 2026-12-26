"""Tests for the /scan endpoint's handling of request names.

Run from the repository root:
    uv run --with 'PyJWT[crypto]' python -m unittest discover -s services/security-scanner

The token check and the skillspector CLI are stubbed; everything else is real.
"""

import errno
import http.client
import json
import os
import subprocess
import tempfile
import threading
import unittest
import urllib.error
import urllib.request
from http.server import ThreadingHTTPServer
from unittest import mock

import app


class ScanRequestTest(unittest.TestCase):
    def setUp(self):
        base = tempfile.TemporaryDirectory()
        self.addCleanup(base.cleanup)
        # base/tmp is where the service makes its scan directories.
        self.base = os.path.realpath(base.name)
        self.tmp = os.path.join(self.base, "tmp")
        os.mkdir(self.tmp)
        self.scanned = {}
        self.scan_dir = None

        for patcher in (
            mock.patch.object(tempfile, "tempdir", self.tmp),
            mock.patch.object(app, "verify_call_token", lambda _header: (True, "")),
            mock.patch.object(app.subprocess, "run", self._fake_cli),
            mock.patch.object(app.Handler, "log_message", lambda *_args: None),
        ):
            patcher.start()
            self.addCleanup(patcher.stop)

        server = ThreadingHTTPServer(("127.0.0.1", 0), app.Handler)
        server.handle_error = lambda *_args: None
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(thread.join)
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        self.address = server.server_address
        self.url = f"http://127.0.0.1:{self.address[1]}/scan"

    def _fake_cli(self, argv, **_kwargs):
        self.scan_dir = argv[2]
        for root, _dirs, names in os.walk(self.scan_dir):
            for name in names:
                path = os.path.join(root, name)
                with open(path, encoding="utf-8") as f:
                    self.scanned[os.path.relpath(path, self.scan_dir)] = f.read()
        return subprocess.CompletedProcess(argv, 0, stdout="{}", stderr="")

    def scan(self, files, skill_id="00000000-0000-0000-0000-000000000099"):
        body = json.dumps({"skill_id": skill_id, "files": files}).encode("utf-8")
        try:
            with urllib.request.urlopen(self.url, data=body, timeout=10) as resp:
                return resp.status
        except urllib.error.HTTPError as e:
            e.close()
            return e.code

    def assert_refused(self, name):
        self.assertEqual(self.scan({name: "x"}), 400)
        self.assertIsNone(self.scan_dir, "the CLI must not run")

    def test_nested_names_are_written_and_scanned(self):
        files = {"SKILL.md": "a", "refs/notes.md": "b", "refs/../top.md": "c"}
        self.assertEqual(self.scan(files), 200)
        self.assertEqual(self.scanned, {"SKILL.md": "a", "refs/notes.md": "b", "top.md": "c"})
        self.assertEqual(os.listdir(self.tmp), [], "the scan directory is removed")

    def test_name_starting_with_two_dots_is_accepted(self):
        self.assertEqual(self.scan({"..notes.md": "a"}), 200)
        self.assertEqual(self.scanned, {"..notes.md": "a"})

    def test_parent_segments_are_refused(self):
        for name in ("..", "../out.md", "a/../../out.md"):
            with self.subTest(name=name):
                self.assert_refused(name)
        self.assertEqual(os.listdir(self.base), ["tmp"])

    def test_absolute_name_is_refused(self):
        target = os.path.join(self.base, "out.md")
        self.assert_refused(target)
        self.assertFalse(os.path.exists(target))

    def test_name_for_the_scan_directory_itself_is_refused(self):
        for name in ("", ".", "a/.."):
            with self.subTest(name=name):
                self.assert_refused(name)

    def test_name_through_a_symbolic_link_is_refused(self):
        # A request cannot create links, so plant one in the new scan directory.
        outside = os.path.join(self.base, "outside")
        os.mkdir(outside)
        real_mkdtemp = tempfile.mkdtemp

        def mkdtemp_with_link(*args, **kwargs):
            path = real_mkdtemp(*args, **kwargs)
            os.symlink(outside, os.path.join(path, "link"))
            return path

        with mock.patch.object(app.tempfile, "mkdtemp", mkdtemp_with_link):
            self.assert_refused("link/out.md")
        self.assertEqual(os.listdir(outside), [])

    def test_linked_temp_root_is_accepted(self):
        linked = os.path.join(self.base, "linked-tmp")
        os.symlink(self.tmp, linked)
        with mock.patch.object(tempfile, "tempdir", linked):
            self.assertEqual(self.scan({"SKILL.md": "a"}), 200)
        self.assertEqual(self.scanned, {"SKILL.md": "a"})

    def test_skill_id_does_not_shape_the_scan_directory(self):
        for skill_id in ("a/b", "../../x", "x" * 300):
            with self.subTest(skill_id=skill_id[:10]):
                self.assertEqual(self.scan({"SKILL.md": "a"}, skill_id=skill_id), 200)
                self.assertEqual(os.path.dirname(self.scan_dir), self.tmp)
                self.assertRegex(os.path.basename(self.scan_dir), r"^scan-[a-z0-9_]+$")


    def post(self, body, length=None):
        """Sends body as is, with the given Content-Length; returns status and reason."""
        conn = http.client.HTTPConnection(*self.address, timeout=10)
        self.addCleanup(conn.close)
        conn.putrequest("POST", "/scan")
        conn.putheader("Content-Length", str(len(body)) if length is None else length)
        conn.endheaders(body)
        resp = conn.getresponse()
        return resp.status, json.loads(resp.read()).get("error")

    def assert_bad(self, body, reason, length=None):
        status, error = self.post(body, length)
        self.assertEqual(status, 400)
        self.assertIn(reason, error)
        self.assertIsNone(self.scan_dir, "the CLI must not run")
        self.assertEqual(os.listdir(self.tmp), [], "the scan directory is removed")

    def assert_bad_files(self, files, reason):
        self.assert_bad(json.dumps({"files": files}).encode("utf-8"), reason)

    def test_body_that_is_not_json_is_refused(self):
        for body in (b"{", b"\xff\xfe\x00", b"\x80", b"[" * 100_000):
            with self.subTest(body=body[:5]):
                self.assert_bad(body, "invalid JSON body")

    def test_body_that_is_not_an_object_is_refused(self):
        for body in (b"[]", b'["a"]', b'"a"', b"1", b"null"):
            with self.subTest(body=body):
                self.assert_bad(body, "body must be a JSON object")

    def test_files_that_are_not_an_object_are_refused(self):
        for files in ([], ["a"], "", "a", 0, 1, False):
            with self.subTest(files=files):
                self.assert_bad_files(files, "files must be an object")

    def test_missing_files_are_refused(self):
        for body in (b"", b"{}", b'{"files": null}', b'{"files": {}}'):
            with self.subTest(body=body):
                self.assert_bad(body, "no files provided")

    def test_content_that_is_not_text_is_refused(self):
        for content in (None, 1, True, ["x"], {"x": "y"}):
            with self.subTest(content=content):
                self.assert_bad_files({"a.md": content}, "file content must be text")

    def test_nul_in_a_name_is_refused(self):
        for name in ("a\0.md", "a\0/b.md"):
            with self.subTest(name=name):
                self.assert_bad_files({name: "x"}, "NUL")

    def test_text_that_is_not_valid_unicode_is_refused(self):
        for files in ({"a\ud800": "x"}, {"a.md": "\ud800"}):
            with self.subTest(files=files):
                self.assert_bad_files(files, "not valid Unicode")

    def test_name_used_as_file_and_folder_is_refused(self):
        for names in (("a", "a/b"), ("a/b", "a"), ("a", "a/b/c")):
            with self.subTest(names=names):
                self.assert_bad_files({name: "x" for name in names}, "both a file and a folder")

    def test_name_that_is_too_long_is_refused(self):
        for name in ("x" * 300, "x" * 300 + "/a"):
            with self.subTest(length=len(name)):
                self.assert_bad_files({name: "x"}, "too long")

    def test_bad_content_length_is_refused(self):
        for length in ("abc", "", "-1", "+2", "1.5", "1_0", "9" * 30, "9" * 5000):
            with self.subTest(length=length[:10]):
                self.assert_bad(b"", "invalid Content-Length", length=length)

    def test_failure_to_write_is_not_blamed_on_the_request(self):
        full = OSError(errno.ENOSPC, "no space left on device")
        with mock.patch.object(app.os, "makedirs", side_effect=full):
            with self.assertRaises((http.client.HTTPException, ConnectionError)):
                self.post(json.dumps({"files": {"a.md": "x"}}).encode("utf-8"))
        self.assertIsNone(self.scan_dir)


if __name__ == "__main__":
    unittest.main()
