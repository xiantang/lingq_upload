"""Run uploader entry points against a disposable analytics DB and mocked transport."""

import json
import os
import sqlite3
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import Mock, patch
from uuid import UUID

import requests


SETTINGS = {
    "APIKey": "Token synthetic",
    "postAddress": "https://example.invalid/v3/lessons/",
    "PATH": os.defpath,
}
MIGRATIONS = Path(__file__).resolve().parents[1] / "internal" / "storage" / "migrations"
PROFILE = "https://www.lingq.com/api/v2/profiles/me/"

with patch.dict(os.environ, SETTINGS, clear=True), patch("dotenv.load_dotenv"):
    with patch("requests.sessions.Session.request", side_effect=AssertionError("HTTP on import")):
        import generate_timestamp
        import update_lesson
        import upload_book
        import upload_eligradedreaders
        import upload_podcast
        import upload_podcast_cmd
        import youtube_playlist_upload


def response(code=200, **json_body):
    result = Mock(status_code=code)
    result.json.return_value = json_body
    return result


class UploadHistoryTests(unittest.TestCase):
    def setUp(self):
        temp = TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.directory = Path(temp.name)
        path = self.directory / "history #1.sqlite"
        self.db = sqlite3.connect(path)
        self.addCleanup(self.db.close)
        self.db.row_factory = sqlite3.Row
        for migration in sorted(MIGRATIONS.glob("*.sql")):
            self.db.executescript(migration.read_text())

        env = patch.dict(os.environ, dict(SETTINGS, LINGQ_ANALYTICS_DB=str(path)), clear=True)
        env.start()
        self.addCleanup(env.stop)
        transport = patch("requests.sessions.Session.request")
        self.request = transport.start()
        self.addCleanup(transport.stop)
        catalog = patch("lingq_catalog.require_no_public_duplicate", return_value=None)
        catalog.start()
        self.addCleanup(catalog.stop)
        decoder = patch.object(upload_podcast.AudioSegment, "from_mp3")
        self.audio = decoder.start().return_value
        self.audio.__len__.return_value = 1
        self.addCleanup(decoder.stop)
        self.profile = response(id=11)
        self.private = response(id=42, status="private")

    def rows(self):
        return [dict(row) for row in self.db.execute("SELECT * FROM upload_attempts ORDER BY rowid")]

    def new_podcast(self):
        with patch("sys.argv", ["podcast", "-p", "episode.mp3", "-t", "Sample"]):
            upload_podcast_cmd.main()

    def book(self):
        (self.directory / "metadata.json").write_text(
            '{"title":"Test","author":"Author","source":"Local publisher"}'
        )
        (self.directory / "test.epub").touch()
        (self.directory / "test.mp3").write_bytes(b"audio")
        chapter = Mock(content="<p>Chapter</p>")
        chapter.get_name.return_value = "test.xhtml"
        book = Mock()
        book.get_items_of_type.return_value = [chapter]
        return book

    def run_book(self, book):
        with patch.object(upload_book.epub, "read_epub", return_value=book):
            with patch("sys.argv", ["book", str(self.directory)]):
                upload_book.main()

    def test_book_commits_each_confirmed_id_before_next_request(self):
        book = self.book()
        replies = iter([
            self.profile, self.private, self.private, response(id=73), self.private, response(),
            response(), response(), response(),
        ])
        snapshots = []

        def capture(**request):
            snapshots.append(self.rows())  # Read through a second SQLite connection.
            return next(replies)

        self.request.side_effect = capture
        self.run_book(book)

        self.assertEqual(snapshots[0], [])
        self.assertIsNone(snapshots[1][0]["course_id"])
        self.assertEqual(snapshots[2][0]["course_id"], 42)
        self.assertEqual(json.loads(snapshots[4][0]["lesson_ids"]), [73])
        self.assertTrue(all(s[0]["outcome"] == "running" for s in snapshots[1:]))
        row, = self.rows()
        self.assertEqual(row["account_id"], 11)
        self.assertEqual(UUID(row["attempt_id"]).version, 4)
        self.assertEqual(row["visibility"], "private")
        self.assertEqual(row["language"], "en")
        self.assertEqual(row["title"], "Test")
        self.assertEqual(row["author"], "Author")
        self.assertEqual(row["source"], "Local publisher")
        self.assertEqual(row["outcome"], "succeeded")
        self.assertIsNone(row["error_code"])
        self.assertTrue(row["started_at"].endswith("Z"))
        self.assertTrue(row["finished_at"].endswith("Z"))
        first = self.request.call_args_list[0].kwargs
        self.assertEqual(first["url"], PROFILE)
        self.assertEqual(first["method"].lower(), "get")
        self.assertEqual(first["headers"], {"Authorization": SETTINGS["APIKey"]})
        self.assertFalse(first["allow_redirects"])
        self.assertEqual(first["timeout"], 30)
        calls = [c.kwargs for c in self.request.call_args_list]
        self.assertEqual(calls[1]["json"]["sourceURL"], "")
        self.assertEqual([c["json"]["ids"] for c in calls[6:8]], [[73], [73]])
        self.assertTrue(calls[-1]["url"].endswith("/lessons/73/genaudio/"))
        for call in calls:
            self.assertFalse(call["allow_redirects"])
            self.assertIn("timeout", call)

    def test_book_source_needs_explicit_evidence_and_never_saves_a_url_or_path(self):
        for metadata, expected in [
            ({"title": "Example"}, None),
            ({"title": "Example - English-e-reader"}, "English-e-reader"),
            ({"source": "English-e-reader"}, "English-e-reader"),
            ({"sourceURL": "https://english-e-reader.net/book/example"}, "English-e-reader"),
            ({"source": "https://english-e-reader.net.other.invalid/private"}, None),
            ({"source": "private/local/file"}, None),
            ({"source": "Invalid\r\nlabel"}, None),
            ({"title": "Example - English-e-reader", "source": "Other"}, "Other"),
        ]:
            with self.subTest(metadata=metadata):
                self.assertEqual(upload_book.book_source(metadata), expected)

    def test_book_preflight_explains_invalid_input_before_profile_or_course(self):
        for problem, message in [
            ("missing", "No valid chapters"),
            ("tiny", "No valid chapters"),
            ("empty", "Chapter 1 contains no readable"),
            ("audio", "Empty media file"),
            ("mismatch", "Chapter count (1) must match MP3 count (2)"),
        ]:
            with self.subTest(problem=problem):
                book = self.book()
                if problem == "missing":
                    book.get_items_of_type.return_value = []
                elif problem == "tiny":
                    doc = book.get_items_of_type.return_value[0]
                    doc.get_name.return_value = "split_000.xhtml"
                    doc.get_content.return_value = "<p>Title</p>"
                elif problem == "empty":
                    book.get_items_of_type.return_value[0].content = "<p> </p>"
                elif problem == "audio":
                    (self.directory / "test.mp3").write_bytes(b"")
                else:
                    (self.directory / "other.mp3").write_bytes(b"audio")
                with self.assertLogs(upload_book.logger, level="ERROR") as logged:
                    with self.assertRaises(SystemExit):
                        self.run_book(book)
                self.assertIn(message, " ".join(logged.output))
                self.request.assert_not_called()
                self.assertEqual(self.rows(), [])

    def test_empty_episode_is_rejected_before_creating_a_course(self):
        self.audio.__len__.return_value = 0
        with self.assertRaisesRegex(ValueError, "contains no audio"):
            self.new_podcast()
        self.request.assert_not_called()
        self.assertEqual(self.rows(), [])

    def test_failed_book_steps_never_report_success_with_recording_disabled(self):
        del os.environ["LINGQ_ANALYTICS_DB"]
        book = self.book()
        (self.directory / "cover.jpg").write_bytes(b"image")
        # A private detail read precedes each cover, lesson and audio write.
        success = [self.private, self.private, response(), self.private, response(id=73),
                   self.private, response(), response(), response(), response()]
        for idx, status in zip((0, 2, 4, 6, 7, 8, 9), (403, 500, 302, 400, 206, 503, 207)):
            with self.subTest(step=idx):
                self.request.reset_mock()
                self.request.side_effect = success[:idx] + [response(
                    status, id=99, message=SETTINGS["APIKey"]
                )]
                with self.assertLogs(level="INFO") as logged:
                    with self.assertRaisesRegex(RuntimeError, f"HTTP {status}") as error:
                        self.run_book(book)
                output = " ".join(logged.output) + str(error.exception)
                self.assertNotIn("Book upload completed successfully", output)
                self.assertNotIn(SETTINGS["APIKey"], output)
                self.assertEqual(self.request.call_count, idx + 1)
                self.assertEqual(self.rows(), [])

    def test_metadata_failure_preserves_only_confirmed_ids(self):
        self.request.side_effect = [
            self.profile, self.private, self.private, response(id=73), self.private,
            response(), response(206),
        ]
        with self.assertLogs(upload_book.logger, level="ERROR"):
            with self.assertRaisesRegex(RuntimeError, "uncertain"):
                self.run_book(self.book())
        row, = self.rows()
        self.assertEqual(row["outcome"], "uncertain")
        self.assertEqual(row["error_code"], "invalid_response")
        self.assertEqual(json.loads(row["lesson_ids"]), [73])

    def test_standalone_followups_stop_on_incomplete_course_lists(self):
        for partial in [
            response(results=[]), response(results=[{"id": True}]),
            response(results=[{"id": 73}], count=2),
            response(results=[{"id": 73}], next="more"),
        ]:
            for action, args in [
                (update_lesson.update_metadata, (42, [], 1)),
                (generate_timestamp.generate_timestamp_for_course, (42,)),
            ]:
                self.request.reset_mock()
                self.request.return_value = partial
                with self.assertRaises(ValueError):
                    action(*args)
                self.request.assert_called_once()
                self.assertEqual(self.request.call_args.kwargs["method"].lower(), "get")

    def test_no_auth_or_create_on_bad_configuration(self):
        with patch.dict(os.environ, {"status": "shared"}):
            with self.assertRaisesRegex(ValueError, "Shared uploads"):
                self.new_podcast()
        path = self.directory / "absent.sqlite"
        os.environ["LINGQ_ANALYTICS_DB"] = str(path)
        with self.assertRaisesRegex(RuntimeError, "analytics init"):
            self.new_podcast()
        self.assertFalse(path.exists())
        path.touch()
        with self.assertRaisesRegex(RuntimeError, "analytics init"):
            self.new_podcast()
        self.request.assert_not_called()

    def test_profile_must_be_verified_before_any_write(self):
        for result in (
            response(302, id=11), response(403), response(id=True), response(id=0),
            response(id="11"), response(), requests.Timeout(SETTINGS["APIKey"]),
        ):
            with self.subTest(result=result):
                self.request.reset_mock()
                self.request.side_effect = [result]
                with self.assertRaisesRegex(RuntimeError, "verify") as error:
                    self.new_podcast()
                self.assertNotIn(SETTINGS["APIKey"], str(error.exception))
                self.request.assert_called_once()
                self.assertEqual(self.rows(), [])

    def test_first_create_failures_are_sanitized_and_never_retried(self):
        cases = [
            (response(400, message=SETTINGS["APIKey"]), "failed", "rejected"),
            (response(503), "uncertain", "remote"),
            (response(302, id=42), "uncertain", "remote"),
            (response(id=True), "uncertain", "invalid_response"),
            (response(message=SETTINGS["APIKey"]), "uncertain", "invalid_response"),
            (requests.Timeout(SETTINGS["APIKey"]), "uncertain", "transport"),
        ]
        for result, outcome, code in cases:
            with self.subTest(code=code):
                self.request.reset_mock()
                self.request.side_effect = [self.profile, result]
                with self.assertRaisesRegex(RuntimeError, outcome) as error:
                    self.new_podcast()
                self.assertEqual(self.request.call_count, 2)
                self.assertFalse(self.request.call_args.kwargs["allow_redirects"])
                row = self.rows()[-1]
                self.assertIsNone(row["course_id"])
                self.assertEqual(row["lesson_ids"], "[]")
                self.assertEqual(row["outcome"], outcome)
                self.assertEqual(row["error_code"], code)
                self.assertIsNotNone(row["finished_at"])
                self.assertNotIn(SETTINGS["APIKey"], str(row) + str(error.exception))

    def test_podcast_chunks_keep_partial_ids_after_interruption(self):
        self.request.side_effect = [
            self.profile, self.private, self.private, response(id=73), self.private,
            KeyboardInterrupt(),
        ]
        self.audio.__len__.return_value = 600001
        with self.assertRaises(KeyboardInterrupt), patch("builtins.print"):
            self.new_podcast()
        row, = self.rows()
        self.assertEqual(row["course_id"], 42)
        self.assertEqual(json.loads(row["lesson_ids"]), [73])
        self.assertEqual(row["source"], "Podcast")
        self.assertIsNone(row["author"])
        self.assertEqual(row["outcome"], "uncertain")
        self.assertEqual(row["error_code"], "interrupted")

    def test_private_target_check_still_blocks_imports(self):
        self.request.side_effect = [self.profile, response(id=42)]
        with patch("sys.argv", ["script", "--collection-id", "42", "episode.mp3"]):
            with self.assertRaisesRegex(ValueError, "target collection.*private"):
                upload_podcast.main()
        self.assertTrue(all(
            c.kwargs["method"].lower() == "get" for c in self.request.call_args_list
        ))
        row, = self.rows()
        self.assertIsNone(row["course_id"])
        self.assertEqual(row["error_code"], "validation")

    def test_existing_course_keeps_one_attempt_per_input_including_late_errors(self):
        for name in ("1_video", "2_video"):
            (self.directory / f"{name}.mp3").write_bytes(b"audio")
            (self.directory / f"{name}.en.srt").write_bytes(b"subtitle")
        self.request.side_effect = [
            self.profile, self.private, response(id=72), response(),
            self.profile, self.private, response(id=73), response(500),
        ]
        with patch("sys.argv", ["script", "--collection-id", "42", str(self.directory)]):
            with self.assertRaisesRegex(RuntimeError, "uncertain"):
                youtube_playlist_upload.main()
        first, second = self.rows()
        self.assertNotEqual(first["attempt_id"], second["attempt_id"])
        self.assertEqual(first["course_id"], second["course_id"])
        self.assertEqual(first["course_id"], 42)
        self.assertEqual(first["source"], "YouTube")
        self.assertEqual(first["title"], "1 video")
        self.assertEqual(first["outcome"], "succeeded")
        self.assertEqual(json.loads(first["lesson_ids"]), [72])
        self.assertEqual(second["outcome"], "uncertain")
        self.assertEqual(json.loads(second["lesson_ids"]), [73])
        self.assertEqual(second["error_code"], "remote")

    def test_eli_keeps_acknowledged_course_when_import_is_rejected(self):
        (self.directory / f"{self.directory.name}.json").write_text(
            '{"title":"Sample","detail":"Private","level":"Beginner 1"}'
        )
        (self.directory / "sample.mp3").write_bytes(b"audio")
        self.request.side_effect = [self.profile, self.private, self.private, response(403)]
        with self.assertRaisesRegex(RuntimeError, "uncertain"):
            upload_eligradedreaders.upload(self.directory)
        row, = self.rows()
        self.assertEqual(row["course_id"], 42)
        self.assertEqual(row["source"], "ELI")
        self.assertEqual(row["error_code"], "rejected")
        self.assertEqual(row["lesson_ids"], "[]")

    def test_disabled_history_needs_no_profile_or_database_but_requires_an_id(self):
        del os.environ["LINGQ_ANALYTICS_DB"]
        self.request.side_effect = [self.private, self.private, response()]
        with self.assertRaisesRegex(RuntimeError, "Invalid response"):
            self.new_podcast()
        self.request.side_effect = [self.private, self.private, response(id=73)]
        with patch("builtins.print"):
            self.new_podcast()
        self.assertEqual(self.rows(), [])
        self.assertNotIn(PROFILE, [c.kwargs["url"] for c in self.request.call_args_list])


if __name__ == "__main__":
    unittest.main()
