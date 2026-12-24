"""Tests for the /scan endpoint's handling of request names.

Run from the repository root:
    uv run --with 'PyJWT[crypto]' python -m unittest discover -s services/security-scanner

The token check and the skillspector CLI are stubbed; everything else is real.
"""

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
        self.url = f"http://127.0.0.1:{server.server_address[1]}/scan"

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


if __name__ == "__main__":
    unittest.main()
