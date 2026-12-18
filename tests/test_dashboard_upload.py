"""Exercise the dashboard worker with synthetic files and only mocked HTTP."""

import contextlib
import io
import json
import logging
import os
import sqlite3
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import Mock, patch

import requests
from ebooklib import epub

import dashboard_upload as worker


class DashboardUploadTests(unittest.TestCase):
    def setUp(self):
        tmp = TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.book = self.root / "my-book"
        self.book.mkdir()
        self.args = [str(self.book), "9"]
        self.metadata = self.book / "metadata.json"
        self.metadata.write_text('{"title":"The Lighthouse","status":"shared"}')
        book = epub.EpubBook()
        book.set_identifier("synthetic-id")
        book.set_title("Synthetic")
        book.set_language("en")
        chapter = epub.EpubHtml(title="Chapter", file_name="chapter.xhtml")
        chapter.content = "<p>Only synthetic words here.</p>"
        book.add_item(chapter)
        book.add_item(epub.EpubNcx())
        book.spine = [chapter]
        epub.write_epub(str(self.book / "story.epub"), book)
        (self.book / "01.mp3").write_bytes(b"audio")
        path = self.root / "catalog.sqlite"
        self.db = sqlite3.connect(path)
        self.addCleanup(self.db.close)
        for sql in sorted((Path(__file__).parents[1] / "internal/storage/migrations").glob("*.sql")):
            self.db.executescript(sql.read_text())
        self.db.executescript("""
            INSERT INTO sync_runs(account_id,run_id,observed_at,observation_day,status,payload_hash) VALUES (9,'s','2026-01-01','2026-01-01','complete','x');
            INSERT INTO run_languages VALUES (9,'s','en');
        """)
        settings = patch.dict(os.environ, {
            "APIKey": "Token synthetic", "LINGQ_ANALYTICS_DB": str(path),
            "LINGQ_MEDIA_ROOT": str(self.root), "PYTHON_DOTENV_DISABLED": "1",
            "status": "private", "postAddress": worker._LESSONS,
        }, clear=True)
        settings.start()
        self.addCleanup(settings.stop)
        with patch("dotenv.load_dotenv"):
            import upload_book
        endpoint = patch.object(upload_book, "postAddress", worker._LESSONS)
        endpoint.start()
        self.addCleanup(endpoint.stop)
        http = patch("requests.sessions.Session.request", side_effect=self.respond)
        self.transport = http.start()
        self.addCleanup(http.stop)
        self.profile = 9
        self.public = {"results": [], "next": None, "previous": None}
        self.lesson = {"id": 12, "collectionId": 10, "status": "private", "sharedById": 9}
        self.writes = []
        self.timeout = False

    def respond(self, method, url, **kwargs):
        self.assertFalse(kwargs["allow_redirects"])
        detail = worker._COLLECTIONS + "10/"
        if method.lower() != "get":
            self.writes.append(url)
        if url.endswith("/profiles/me/"):
            data = {"id": self.profile}
        elif url.endswith("/search/"):
            data = self.public
        elif url == worker._COLLECTIONS or url == detail:
            if url == worker._COLLECTIONS:
                self.assertEqual(kwargs["json"]["status"], "private")
                if self.timeout:
                    raise requests.Timeout("secret")
            data = {"id": 10, "status": "private", "sharedById": 9, "lessonsCount": 1}
        elif url == worker._LESSONS:
            self.assertEqual(kwargs["json"]["status"], "private")
            data = {"id": 12, "status": "private"}
        elif method.lower() == "get" and url == detail + "lessons/":
            data = {"results": [self.lesson], "count": 1, "next": None}
        else:
            data = {}
        return Mock(status_code=200, json=Mock(return_value=data))

    def test_verifies_private_and_rejects_title_and_renamed_epub(self):
        self.assertEqual(worker.run(self.args), ("private", 10))
        self.writes.clear()
        self.assertEqual(worker.run(self.args), ("duplicate", 0))
        self.metadata.write_text('{"title":"Different"}')
        self.assertEqual(worker.run(self.args), ("duplicate", 0))
        self.assertEqual(self.writes, [])
        self.assertEqual(self.db.execute("SELECT outcome FROM upload_attempts").fetchall(),
                         [("succeeded",)])

    def test_storybook_preserves_credit_and_one_private_lesson(self):
        book = self.book.rename(self.root / "storybookscanada-0006")
        link = "https://storybookscanada.ca/stories/en/0006/"
        title = "Rain & Sun"
        credit = f"{title} by Test Writer\nStorybooks Canada · {link}\nRead by A Reader"
        metadata = {"title": title, "author": "Test Writer", "description": credit,
                    "source": "Storybooks Canada", "sourceURL": link, "status": "shared"}
        args = [str(book), "9"]
        for override in ({"sourceURL": link.replace("0006", "0007")},
                         {"source_url": link + "?token=secret"}, {"description": ""}):
            (book / "metadata.json").write_text(json.dumps({**metadata, **override}))
            self.assertEqual(worker.run(args), ("invalid", 0))
        self.transport.assert_not_called()
        (book / "metadata.json").write_text(json.dumps(metadata))
        with patch.dict(os.environ, {"status": "shared"}):
            self.assertEqual(worker.run(args), ("invalid", 0))
        self.transport.assert_not_called()
        self.db.execute("""
            INSERT INTO discovery_history(candidate_id, retrieved_at, entry)
            VALUES ('story', '2026-01-01T00:00:00Z', ?)
        """, (json.dumps({"source": "storybookscanada", "source_url": link,
                          "work_id": "story", "edition_id": "story",
                          "metadata": {"title": title, "candidate": {"id": "story"}}}),))
        self.db.commit()

        self.public["results"] = [{"type": "collection", "title": title, "status": "shared", "id": 25}]
        self.assertEqual(worker.run(args), ("duplicate", 0))
        self.assertEqual(self.writes, [])
        checks = "SELECT source_url,title,result,public_course_id FROM graded_catalog_checks"
        self.assertEqual(self.db.execute(checks).fetchall(), [(link, title, "match", 25)])
        self.public["results"] = []
        self.assertEqual(worker.run(args), ("private", 10))
        self.assertEqual(self.db.execute(checks).fetchall(), [(link, title, "no_match", None)])
        course, lesson = [call.kwargs["json"] for call in self.transport.call_args_list
                          if call.kwargs["url"] in (worker._COLLECTIONS, worker._LESSONS)]
        self.assertEqual((course["title"], lesson["title"]), (title, title))
        self.assertEqual((course["description"], course["sourceURL"]), (credit, link))
        self.assertEqual(self.db.execute("""
            SELECT source,relative_path FROM upload_attempts JOIN upload_materials
            USING(account_id,attempt_id) WHERE outcome='succeeded' AND kind='epub'
        """).fetchall(), [("Storybooks Canada", "storybookscanada-0006/story.epub")])

    def test_wrong_account_or_existing_title_stops_without_writes(self):
        self.profile = 11
        self.assertEqual(worker.run(self.args), ("invalid", 0))
        self.profile = 9
        self.db.executescript("""
            INSERT INTO courses VALUES (9,22,'en','2026-01-01');
            INSERT INTO course_observations(account_id, run_id, course_id, title)
                VALUES (9,'s',22,'Lighthouse - Writer - English-e-reader');
        """)
        self.assertEqual(worker.run(self.args), ("duplicate", 0))
        self.assertEqual(self.writes, [])
        self.assertEqual(self.db.execute("SELECT count(*) FROM upload_attempts").fetchone(), (0,))

    def test_public_match_and_incomplete_never_create(self):
        self.public["results"] = [
            {"type": "collection", "title": "Lighthouse", "status": "shared", "id": 25}
        ]
        self.assertEqual(worker.run(self.args), ("duplicate", 0))
        self.public = {}
        self.assertEqual(worker.run(self.args), ("incomplete", 0))
        self.assertEqual(self.writes, [])

    def test_visibility_disagreement_is_uncertain(self):
        self.lesson["status"] = "shared"
        self.assertEqual(worker.run(self.args), ("uncertain", 10))
        self.assertEqual(self.db.execute("SELECT outcome FROM upload_attempts").fetchone(),
                         ("uncertain",))
        self.writes.clear()
        self.assertEqual(worker.run(self.args), ("duplicate", 0))
        self.assertEqual(self.writes, [])

    def test_matching_running_reservation_blocks_upload(self):
        self.db.executescript("""
            INSERT INTO upload_attempts
                (account_id, attempt_id, language, title, visibility, started_at, outcome)
            VALUES (9,'other','en','Lighthouse - Other','private','2026-02-01','running');
        """)
        self.assertEqual(worker.run(self.args), ("duplicate", 0))
        self.assertEqual(self.writes, [])

    def test_confirmation_checks_every_page_and_uses_only_fixed_urls(self):
        session = worker._DashboardUpload(9)
        session.attempt = Mock(course_id=10, lesson_ids=[12, 13])
        second = dict(self.lesson, id=13)
        pages = [
            {"id": 10, "status": "private", "sharedById": 9, "lessonsCount": 2},
            {"count": 2, "results": [self.lesson], "next": "https://wrong.invalid/"},
            {"count": 2, "results": [second], "next": None},
        ]
        self.transport.side_effect = [Mock(status_code=200, json=Mock(return_value=p))
                                      for p in pages]
        session.verify("Token synthetic")
        calls = [c.kwargs for c in self.transport.call_args_list]
        self.assertTrue(all(c["url"].startswith(worker._COLLECTIONS) for c in calls))
        self.assertEqual(calls[-1]["params"]["page"], 2)
        second["sharedById"] = 10
        self.transport.side_effect = [Mock(status_code=200, json=Mock(return_value=p))
                                      for p in pages]
        with self.assertRaises(ValueError):
            session.verify("Token synthetic")

    def test_timeout_does_not_retry_or_log(self):
        self.timeout = True
        output = io.StringIO()
        self.addCleanup(logging.disable, logging.root.manager.disable)
        with patch("sys.argv", ["dashboard_upload.py", *self.args]), \
                contextlib.redirect_stdout(output), contextlib.redirect_stderr(output):
            worker.main()
        self.assertEqual(json.loads(output.getvalue()), {"state": "uncertain", "course_id": 0})
        self.assertEqual(self.writes, [worker._COLLECTIONS])

    def test_bad_input_fails_locally(self):
        for key, value in [("status", "shared"), ("status", "external"),
                           ("postAddress", "https://wrong.invalid/"), ("LINGQ_ANALYTICS_DB", "")]:
            with patch.dict(os.environ, {key: value}):
                self.assertEqual(worker.run(self.args), ("invalid", 0))
        self.assertEqual(worker.run([str(self.root), "9"]), ("invalid", 0))
        (self.book / "cover.png").symlink_to(self.metadata)
        self.assertEqual(worker.run(self.args), ("invalid", 0))
        self.transport.assert_not_called()
