"""Synthetic upload inspection tests. All LingQ requests use a mocked transport."""

import hashlib
import os
import sqlite3
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import Mock, patch

import requests

from upload_history import _reference, safe_label

with patch.dict(os.environ, {"APIKey": "Token synthetic"}, clear=True), patch("dotenv.load_dotenv"):
    import upload_book
    import youtube_playlist_upload


def reply(code=200, **data):
    return Mock(status_code=code, json=Mock(return_value=data))


class InspectionTests(unittest.TestCase):
    def setUp(self):
        temp = TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.book = self.root / "book"
        self.book.mkdir()
        path = self.root / "history.sqlite"
        self.db = sqlite3.connect(path)
        self.addCleanup(self.db.close)
        migrations = Path(__file__).resolve().parents[1] / "internal/storage/migrations"
        for migration in sorted(migrations.glob("*.sql")):
            self.db.executescript(migration.read_text())
        env = patch.dict(os.environ, {
            "APIKey": "Token synthetic",
            "LINGQ_ANALYTICS_DB": str(path),
            "LINGQ_MEDIA_ROOT": str(self.root),
        }, clear=True)
        env.start()
        self.addCleanup(env.stop)
        http = patch("requests.sessions.Session.request")
        self.http = http.start()
        self.addCleanup(http.stop)

    def run_book(self, replies, *, course_reply=None):
        (self.book / "metadata.json").write_text('{"title":"Sample"}')
        (self.book / "book.epub").write_bytes(b"epub")
        (self.book / "cover.jpg").write_bytes(b"cover")
        docs = []
        for i in (1, 2):
            (self.book / f"{i:02}.mp3").write_bytes(f"audio{i}".encode())
            doc = Mock(content=f"<h2>Chapter {i}</h2><p>Private prose {i}</p>")
            doc.get_name.return_value = f"{i}.html"
            docs.append(doc)
        private = reply(id=12, status="private")
        writes = iter([reply(id=10), course_reply or private, reply()] + replies)

        def respond(**request):
            if request["method"].lower() == "get" and request["url"].endswith("/collections/12/"):
                return private
            result = next(writes)
            if isinstance(result, BaseException):
                raise result
            return result

        self.http.side_effect = respond
        with patch("lingq_catalog.require_no_public_duplicate", return_value=None), \
                patch.object(upload_book.epub, "read_epub") as read:
            read.return_value.get_items_of_type.return_value = docs
            with patch("sys.argv", ["book", str(self.book)]), self.assertLogs(level="INFO"):
                upload_book.main()

    def chapters(self):
        return self.db.execute(
            "SELECT heading, alignment, lesson_id, audio_state, timestamp_state "
            "FROM upload_chapters ORDER BY position"
        ).fetchall()

    def test_audio_timeout_preserves_pairs_and_fingerprints(self):
        with self.assertRaisesRegex(RuntimeError, "uncertain"):
            self.run_book([reply(id=41), requests.Timeout()])
        self.assertEqual(self.chapters(), [
            ("Chapter 1", "matched", 41, "uncertain", "pending"),
            ("Chapter 2", "matched", None, "pending", "pending"),
        ])
        rows = self.db.execute(
            "SELECT position, kind, filename, relative_path, sha256 FROM upload_materials"
        ).fetchall()
        self.assertEqual(len(rows), 6)
        for pos, kind, filename, data in [
            (0, "epub", "book.epub", b"epub"), (0, "cover", "cover.jpg", b"cover"),
            (1, "audio", "01.mp3", b"audio1"), (1, "text", None, b"Private prose 1"),
        ]:
            relative = f"book/{filename}" if filename else None
            self.assertIn((pos, kind, filename, relative, hashlib.sha256(data).hexdigest()), rows)
        self.assertNotIn("Private prose", " ".join(self.db.iterdump()))

    def assert_replacement_blocked(self, filename, original, allowed_patches):
        def replace_after_hashing():
            replacement = self.book / "replacement"
            replacement.write_bytes(b"x" * len(original))
            replacement.replace(self.book / filename)
            return {"id": 12, "status": "private"}

        course = reply()
        course.json.side_effect = replace_after_hashing
        with self.assertRaisesRegex(RuntimeError, r"uncertain \(validation\)"):
            self.run_book([reply(id=41), reply()], course_reply=course)
        self.assertEqual(self.db.execute(
            "SELECT outcome, error_code FROM upload_attempts"
        ).fetchall(), [("uncertain", "validation")])
        self.assertEqual(self.db.execute(
            "SELECT sha256 FROM upload_materials WHERE filename=?", (filename,)
        ).fetchone(), (hashlib.sha256(original).hexdigest(),))
        self.assertEqual([row[3] for row in self.chapters()], ["pending", "pending"])
        self.assertEqual([
            call.kwargs["url"] for call in self.http.call_args_list
            if call.kwargs["method"].upper() == "PATCH"
        ], allowed_patches)

    def test_changed_cover_blocked_before_collection_patch(self):
        self.assert_replacement_blocked("cover.jpg", b"cover", [])

    def test_changed_audio_blocked_before_lesson_patch(self):
        self.assert_replacement_blocked(
            "01.mp3", b"audio1", ["https://www.lingq.com/api/v3/en/collections/12/"]
        )

    def test_duplicate_create_id_never_confirms_second_chapter(self):
        with self.assertRaisesRegex(RuntimeError, "invalid_response"):
            self.run_book([reply(id=41), reply(), reply(id=41)])
        self.assertEqual(self.chapters(), [
            ("Chapter 1", "matched", 41, "confirmed", "pending"),
            ("Chapter 2", "matched", None, "pending", "pending"),
        ])

    def test_timestamp_partial_ack(self):
        with self.assertRaisesRegex(RuntimeError, "uncertain"):
            self.run_book([reply(id=41), reply(), reply(id=42), reply(),
                           reply(), reply(), reply(), reply(403)])
        self.assertEqual(self.chapters(), [
            ("Chapter 1", "matched", 41, "confirmed", "requested"),
            ("Chapter 2", "matched", 42, "confirmed", "failed"),
        ])

    def test_subtitles_and_uncertain_timestamp(self):
        (self.book / "clip.mp3").write_bytes(b"clip")
        (self.book / "clip.en.srt").write_bytes(b"subtitle")
        self.http.side_effect = [
            reply(id=10), reply(id=12, status="private"), reply(id=41), reply(503)
        ]
        with patch("sys.argv", ["video", "--collection-id", "12", str(self.book)]):
            with self.assertRaisesRegex(RuntimeError, "uncertain"):
                youtube_playlist_upload.main()
        self.assertEqual(self.chapters(), [(None, "unknown", 41, "confirmed", "uncertain")])
        self.assertEqual(self.db.execute(
            "SELECT filename, relative_path, sha256 FROM upload_materials WHERE kind='text'"
        ).fetchone(), (None, None, hashlib.sha256(b"subtitle").hexdigest()))

    def test_path_boundaries(self):
        path = self.book / "a.mp3"
        path.touch()
        os.environ["LINGQ_MEDIA_ROOT"] = str(self.book)
        outside = self.root / "outside.mp3"
        outside.touch()
        link = self.book / "link.mp3"
        link.symlink_to(outside)
        for file in (outside, link, self.book / "../book/a.mp3"):
            self.assertEqual(_reference(file), (file.name, None))
        del os.environ["LINGQ_MEDIA_ROOT"]
        self.assertEqual(_reference(path), ("a.mp3", None))
        for value in ("https://private", "a\\b", "Token synthetic", "synthetic.mp3", "a\nb"):
            self.assertIsNone(safe_label(value))

    def test_order_is_not_evidence_of_matching(self):
        lessons = [("", "01.mp3"), ("", "02.mp3")]
        for headings, expected in [
            ([None, None], "ordered"), (["Intro", "Intro"], "review"),
            (["Chapter 2", "Chapter 1"], "review"),
            (["Chapter TWO", "Chapter ONE"], "review"),
            (["Chapter I", "Chapter II"], "matched"),
        ]:
            self.assertEqual(list(upload_book._alignments(headings, lessons)), [expected] * 2)
