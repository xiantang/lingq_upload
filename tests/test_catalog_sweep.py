"""Offline coverage for scheduled public catalog checks."""

import fcntl
import io
import json
import os
import sqlite3
import unittest
from contextlib import redirect_stderr, redirect_stdout
from datetime import datetime, timedelta, timezone
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import Mock, patch

import requests

import catalog_sweep as sweep


KEY = "Token synthetic-sweep-secret"
READER = "https://english-e-reader.net/book/harbor"
STORY = "https://storybookscanada.ca/stories/en/0001/"
OTHER = "https://storybookscanada.ca/stories/en/0002/"


def page(*items, following=None):
    return Mock(status_code=200, json=Mock(return_value={
        "results": list(items), "next": following, "previous": None,
    }))


def course(status="shared"):
    return {"type": "collection", "status": status, "id": 23, "title": "Harbor"}


class SweepTests(unittest.TestCase):
    def setUp(self):
        tmp = TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.path = Path(tmp.name) / "private #catalog.sqlite"
        self.lock = Path(str(self.path) + ".catalog-lock")
        self.db = sqlite3.connect(self.path)
        self.addCleanup(self.db.close)
        migrations = Path(__file__).resolve().parents[1] / "internal/storage/migrations"
        for script in sorted(migrations.glob("*.sql")):
            self.db.executescript(script.read_text())
        self.now = datetime.now(timezone.utc)
        env = patch.dict(os.environ, {"APIKey": KEY}, clear=True)
        env.start()
        self.addCleanup(env.stop)
        guard = patch("requests.sessions.Session.request", side_effect=AssertionError("Live HTTP"))
        guard.start()
        self.addCleanup(guard.stop)
        get = patch("lingq_catalog.requests.get")
        self.get = get.start()
        self.addCleanup(get.stop)
        clock = patch("catalog_sweep.time")
        self.clock = clock.start()
        self.addCleanup(clock.stop)
        self.clock.time.return_value = 1800000000.25
        self.clock.monotonic.return_value = 10
        self.clock.sleep.side_effect = self.advance

    def advance(self, seconds):
        self.clock.monotonic.return_value += seconds
        self.clock.time.return_value += seconds

    def discover(self, url, title="Harbor", day=1):
        entry = {
            "source": "englishereader" if url == READER else "storybookscanada",
            "source_url": url, "work_id": url, "edition_id": url,
            "metadata": {"title": title, "candidate": {"id": url}},
        }
        self.db.execute("""
            INSERT INTO discovery_history(candidate_id, retrieved_at, entry) VALUES (?, ?, ?)
        """, (url, f"2026-01-{day:02d}T00:00:00Z", json.dumps(entry)))
        self.db.commit()

    def previous(self, url, age, result):
        stamp = (self.now - timedelta(hours=age)).strftime("%Y-%m-%dT%H:%M:%S.%fZ")
        self.db.execute("""
            INSERT INTO graded_catalog_checks(source_url,title,checked_at,result,public_course_id)
            VALUES (?, 'Harbor', ?, ?, ?)
        """, (url, stamp, result, 78 if result == "match" else None))
        self.db.commit()
        return stamp

    def rows(self):
        return self.db.execute("""
            SELECT source_url, title, result, public_course_id, public_lesson_id
            FROM graded_catalog_checks ORDER BY source_url, title
        """).fetchall()

    def tick(self, status=0):
        capture = io.StringIO()
        with redirect_stdout(capture), redirect_stderr(capture):
            self.assertEqual(sweep.main(["--db", str(self.path)]), status)
        message = capture.getvalue().strip()
        for private in (KEY, "Harbor", str(self.path), READER, STORY, "private-payload"):
            self.assertNotIn(private, message)
        return message

    def test_identical_titles_share_one_lookup_but_keep_separate_badges(self):
        self.discover(READER)
        self.discover(STORY)
        self.discover(OTHER, "Forest")
        lesson = {"type": "content", "id": 45, "collectionId": 23,
                  "status": "shared", "title": "Harbor"}
        self.get.side_effect = [page(), page(lesson), page(), page()]
        self.assertEqual(self.tick(), "Catalog check match=2 no_match=1 incomplete=0 requests=4")
        self.assertEqual(self.rows(), [
            (READER, "Harbor", "match", 23, 45), (STORY, "Harbor", "match", 23, 45),
            (OTHER, "Forest", "no_match", None, None),
        ])
        self.assertEqual(self.get.call_count, 4)
        self.assertEqual(self.clock.sleep.call_count, 3)
        for request in self.get.call_args_list:
            self.assertEqual(request.args, ("https://www.lingq.com/api/v3/en/search/",))
            self.assertFalse(request.kwargs["allow_redirects"])
        self.discover(READER, day=2)
        self.tick()
        self.assertEqual(self.get.call_count, 4)

    def test_due_order_and_exact_refresh_boundaries(self):
        for url in (READER, STORY, OTHER):
            self.discover(url)
        old = self.previous(READER, 24, "match")
        partial = self.previous(STORY, 3, "incomplete")
        self.previous(OTHER, 2, "no_match")
        earlier = self.now - timedelta(microseconds=1)
        self.assertEqual(sweep.due_books(self.path, earlier), [])
        self.discover(OTHER, "The Harbor", day=2)
        self.assertEqual(sweep.due_books(self.path, self.now), [
            (OTHER, "The Harbor", None), (READER, "Harbor", old), (STORY, "Harbor", partial),
        ])

    def test_manual_and_rediscovery_changes_during_lookup_win(self):
        self.discover(READER)
        self.discover(STORY)

        def changed(*args, **kwargs):
            self.previous(READER, 0, "no_match")
            self.discover(STORY, "The Harbor", day=2)
            return page(course())

        self.get.side_effect = changed
        self.tick()
        self.assertEqual(self.rows(), [(READER, "Harbor", "no_match", None, None)])
        self.assertEqual(sweep.due_books(self.path, self.now), [(STORY, "The Harbor", None)])

    def test_incomplete_is_recorded_without_erasing_a_match(self):
        self.discover(READER)
        self.discover(STORY)
        self.previous(STORY, 26, "match")
        self.get.return_value = page(course("pending"))
        self.assertIn("incomplete=1", self.tick())
        self.get.assert_called_once()
        self.assertEqual(self.rows(), [
            (READER, "Harbor", "incomplete", None, None),
            (STORY, "Harbor", "match", 78, None),
        ])

    def test_held_match_does_not_starve_later_checks(self):
        self.discover(READER)
        self.discover(STORY)
        self.previous(READER, 48, "match")
        self.previous(STORY, 26, "no_match")
        self.get.side_effect = [page(course("pending")), page(course())]
        with patch.object(sweep, "_BATCH", 1):
            self.tick()
            self.tick()
        self.assertEqual(self.rows(), [
            (READER, "Harbor", "match", 78, None),
            (STORY, "Harbor", "match", 23, None),
        ])
        self.get.side_effect = [page(course())]
        self.advance(3 * 3600)
        self.tick()
        self.assertEqual(self.rows()[0][3], 23)

    def test_retry_after_pauses_whole_batch_across_ticks(self):
        self.discover(READER)
        self.discover(STORY, "Forest")
        self.get.return_value = Mock(status_code=429, headers={"Retry-After": "7200"},
                                     text="private-payload")
        self.assertIn("batch paused", self.tick(1))
        self.assertEqual(self.rows(), [(READER, "Harbor", "incomplete", None, None)])
        self.assertEqual(json.loads(self.lock.read_text())["resume"], 1800007201)
        self.advance(7199)
        self.assertIn("cooling down", self.tick())
        self.get.assert_called_once()
        self.advance(2)
        self.get.return_value = page()
        self.tick()
        self.assertEqual(self.rows()[-1], (STORY, "Forest", "no_match", None, None))
        self.assertEqual(self.get.call_count, 3)

    def test_transport_failure_keeps_previous_result_and_stops_requests(self):
        self.discover(READER)
        self.discover(STORY, "Harbor")
        self.previous(READER, 27, "no_match")
        self.previous(STORY, 26, "match")
        original = self.rows()
        self.get.side_effect = requests.Timeout(KEY + " private-payload")
        self.assertIn("batch paused", self.tick(1))
        self.assertEqual(json.loads(self.lock.read_text())["resume"], 1800001801)
        self.assertIn("cooling down", self.tick())
        self.get.assert_called_once()
        self.assertEqual(self.rows(), original)

    def test_lock_and_missing_credentials_skip_all_http(self):
        self.discover(READER)
        with self.lock.open("w") as held:
            fcntl.flock(held.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
            self.assertIn("already running", self.tick())
        del os.environ["APIKey"]
        self.assertIn("failed", self.tick(1))
        self.get.assert_not_called()
        self.assertEqual(self.rows(), [])

    def test_request_and_time_budgets_stop_before_page_two_without_recording(self):
        self.discover(READER)
        self.get.return_value = page(dict(course(), title="Another"), following="?page=2")
        for limit in ("_MAX_REQUESTS", "_RUN_SECONDS"):
            self.get.reset_mock()
            with self.subTest(limit=limit), patch.object(sweep, limit, 1):
                self.assertIn("requests=1", self.tick())
                self.get.assert_called_once()
                self.assertEqual(self.rows(), [])
                self.assertEqual(sweep.due_books(self.path, self.now), [(READER, "Harbor", None)])
