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

    @patch("requests.sessions.Session.request")
    def interrupt_reader_upload(self, db, request):
        reader = db.parent / "reader"
        reader.mkdir()
        (reader / "reader.json").write_text(json.dumps({
            "title": "Interrupted", "detail": "Private description", "level": "Beginner 1",
        }))
        for name in ("first.mp3", "second.mp3"):
            (reader / name).write_bytes(b"synthetic audio")

        def reply(**body):
            return Mock(status_code=200, json=Mock(return_value=body))

        # The course is private at creation and at the first audio import.
        # It becomes shared just before the second import.
        request.side_effect = [
            reply(id=1), reply(id=43, status="private"), reply(id=43, status="private"),
            reply(id=8, status="private"), reply(id=43, status="shared", note="Private response"),
        ]
        settings = {"APIKey": "Token synthetic", "LINGQ_ANALYTICS_DB": str(db)}
        with patch.dict(os.environ, settings, clear=True), patch("dotenv.load_dotenv"):
            import upload_eligradedreaders

            with patch("lingq_catalog.require_no_public_duplicate", return_value=None), \
                    self.assertRaisesRegex(ValueError, "verified as private"), patch("builtins.print"):
                upload_eligradedreaders.upload(reader)

        calls = [call.kwargs for call in request.call_args_list]
        self.assertEqual([c["method"].lower() for c in calls], ["get", "post", "get", "post", "get"])
        self.assertEqual(calls[1]["json"]["status"], "private")
        for index in (2, 4):
            self.assertEqual(calls[index]["url"], "https://www.lingq.com/api/v3/en/collections/43/")
        fields = dict(calls[3]["data"].fields)
        self.assertEqual(fields["collection"], "43")
        self.assertEqual(fields["status"], "private")
        self.assertEqual(fields["isHidden"], "true")
        self.assertEqual(fields["audio"][0], "first.mp3")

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
                "Courses": [
                    {"ID": 42, "Title": "Example", "Language": "en"},
                    {"ID": 43, "Title": "Interrupted", "Language": "en"},
                ],
                "Lessons": [{"ID": 7, "CourseID": 42, "Title": "Intro"}],
            }))
            subprocess.run(
                [root / "analytics", "import", "-db", db, "-file", catalog],
                cwd=root, env=env, check=True, timeout=10,
            )
            self.record_attempts(db)
            self.interrupt_reader_upload(db)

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
                    interrupted = self.get_json(port, "/api/courses/43")
                    filtered = self.get_json(port, "/api/uploads?outcome=uncertain")
                finally:
                    server.kill()

        self.assertEqual(history["total"], 3)
        attempts = {row["outcome"]: row for row in history["uploads"]}
        partial = attempts["uncertain"]
        self.assertEqual(partial["course_id"], 43)
        self.assertEqual(partial["lesson_ids"], [8])
        self.assertEqual(partial["error_code"], "validation")
        self.assertTrue(partial["finished_at"])
        self.assertEqual(filtered["uploads"], [partial])
        self.assertEqual(interrupted["upload_history"], [partial])
        self.assertIsNone(interrupted["course"]["uploaded_at"])
        responses = json.dumps([history, interrupted, filtered])
        for private in ("Token synthetic", "Private description", "Private response",
                        "first.mp3", "second.mp3", str(root)):
            self.assertNotIn(private, responses)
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
