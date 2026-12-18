"""Exercise the Python upload recorder and the read-only Go dashboard together."""

import json
import os
import shutil
import socket
import subprocess
import unittest
from contextlib import closing
from http.client import HTTPConnection
from pathlib import Path
from select import select
from tempfile import TemporaryDirectory
from unittest.mock import Mock, patch

from upload_history import post_create, upload_attempt


ROOT = Path(__file__).resolve().parents[1]


@unittest.skipUnless(shutil.which("go") and shutil.which("sqlite3"), "requires Go and sqlite3")
class HistoryDashboardTest(unittest.TestCase):
    @patch("requests.sessions.Session.request")
    def record_attempts(self, db, request):
        def response(status, remote_id=None):
            return Mock(status_code=status, json=Mock(return_value={
                "id": remote_id, "status": "private",
            }))

        request.side_effect = [
            response(200, 1), response(403),  # profile, rejected course
            response(200, 1), response(201, 42), response(201, 7),
        ]
        with patch.dict(os.environ, {"LINGQ_ANALYTICS_DB": str(db)}, clear=True):
            with self.assertRaisesRegex(RuntimeError, "failed"):
                with upload_attempt("synthetic", "Rejected", "Books") as attempt:
                    post_create("https://example.invalid/courses", attempt=attempt, course=True)
            with upload_attempt("synthetic", "Example", "Books", "Lee") as attempt:
                post_create("https://example.invalid/courses", attempt=attempt, course=True)
                post_create("https://example.invalid/lessons", attempt=attempt)

    def get_json(self, port, path):
        with closing(HTTPConnection("127.0.0.1", port, timeout=5)) as conn:
            conn.request("GET", path)
            response = conn.getresponse()
            self.assertEqual(response.status, 200)
            return json.load(response)

    def test_dashboard_reads_attempts_from_python(self):
        with TemporaryDirectory() as temp:
            root = Path(temp)
            db = root / "analytics.sqlite"
            keys = ("PATH", "HOME", "GOFLAGS", "GOCACHE")
            env = {key: os.environ[key] for key in keys if key in os.environ}
            env.update(GOPROXY="off", GOTOOLCHAIN="local")
            subprocess.run(
                ["go", "build", "-o", root, "./cmd/analytics", "./cmd/dashboard"],
                cwd=ROOT, env=env, check=True, timeout=120,
            )
            # The import command initializes the database with the production migrations.
            catalog = root / "catalog.json"
            catalog.write_text(json.dumps({
                "AccountID": 1, "CatalogLanguage": "en", "RunID": "snapshot",
                "Status": "complete", "ObservedAt": "2026-01-01T00:00:00Z",
                "Courses": [{"ID": 42, "Title": "Example", "Language": "en"}],
                "Lessons": [{"ID": 7, "CourseID": 42, "Title": "Intro"}],
            }))
            subprocess.run(
                [root / "analytics", "import", "-db", db, "-file", catalog],
                cwd=root, env=env, check=True, timeout=10,
            )
            self.record_attempts(db)

            with socket.socket() as sock:
                sock.bind(("127.0.0.1", 0))
                port = sock.getsockname()[1]
            with subprocess.Popen(
                [root / "dashboard", "-db", db, "-port", str(port)],
                cwd=root, env=env, stderr=subprocess.PIPE, text=True,
            ) as server:
                try:
                    self.assertTrue(select([server.stderr], [], [], 10)[0], "startup timed out")
                    self.assertIn(f"http://127.0.0.1:{port}", server.stderr.readline())
                    history = self.get_json(port, "/api/uploads")
                    detail = self.get_json(port, "/api/courses/42")
                finally:
                    server.kill()

        self.assertEqual(history["total"], 2)
        attempts = {row["outcome"]: row for row in history["uploads"]}
        self.assertIsNone(attempts["failed"]["course_id"])
        self.assertEqual(attempts["failed"]["error_code"], "rejected")
        success = attempts["succeeded"]
        self.assertEqual(success["course_id"], 42)
        self.assertEqual(success["lesson_ids"], [7])
        self.assertTrue(success["attempt_id"])
        self.assertTrue(success["finished_at"])
        self.assertEqual(detail["upload_history"], [success])
        self.assertEqual(detail["course"]["author"], "Lee")
        self.assertEqual(detail["course"]["source"], "Books")
        self.assertEqual(detail["course"]["uploaded_at"], success["finished_at"])
