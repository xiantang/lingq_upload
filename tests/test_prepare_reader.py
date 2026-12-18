"""Synthetic checks for the credential-free discovery book preparation worker."""

import json
import os
import subprocess
import sys
import unittest
from contextlib import ExitStack, nullcontext
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import Mock, patch

from ebooklib import epub

import prepare_reader as reader


class ReaderTests(unittest.TestCase):
    def setUp(self):
        tmp = TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        (self.root / "metadata.json").write_text('{"title":"Sample","author":"A"}')
        self.source = self.root / "sample.epub"
        self.cue = self.root / "001.cue"
        self.track = self.root / "001.mp3"

    def book(self, *pages, reverse=False):
        book = epub.EpubBook()
        book.set_identifier("example")
        book.set_title("Sample")
        book.set_language("en")
        for name, html in pages:
            page = epub.EpubHtml(title="Test", file_name=name)
            page.content = html
            book.add_item(page)
            book.spine.append(page)
        if reverse:
            book.spine.reverse()
        book.add_item(epub.EpubNcx())
        epub.write_epub(str(self.source), book)

    def cli(self, directory):
        return subprocess.run(
            [sys.executable, "-B", reader.__file__, str(directory)],
            env={}, capture_output=True, text=True, timeout=10,
        )

    def lessons(self):
        with patch("dotenv.load_dotenv"):
            import upload_book
        files = upload_book.discover_book_files(str(self.root))
        return upload_book.prepare_lessons(epub.read_epub(files["epub"]), files["mp3s"])

    def test_cli_private_single_chapter_unchanged(self):
        self.book(("story.xhtml", "<p>This story must never appear in the output.</p>"))
        self.track.write_bytes(b"one track")
        original = self.source.read_bytes()
        result = self.cli(self.root)
        self.assertEqual(result.returncode, 0)
        self.assertEqual(result.stderr, "")
        self.assertEqual(json.loads(result.stdout), {"chapters": 1, "headings": [""]})
        self.assertEqual(self.source.read_bytes(), original)
        self.assertEqual(len(self.lessons()), 1)

    def test_dashboard_uses_reviewed_lesson_titles_before_writing(self):
        self.book(("a.xhtml", "<p>First</p>"), ("b.xhtml", "<p>Second</p>"))
        self.track.write_bytes(b"first")
        (self.root / "002.mp3").write_bytes(b"second")
        metadata = {"title": "Sample", "source": "English-e-reader"}
        labels = ["The First Day", ""]
        with ExitStack() as stack:
            stack.enter_context(patch.dict(os.environ, {"status": "private"}, clear=True))
            stack.enter_context(patch("dotenv.load_dotenv"))
            import upload_book

            def mock(name, **kwargs):
                return stack.enter_context(patch.object(upload_book, name, **kwargs))

            mock("logger")
            mock("verify_private_collection")
            mock("checked_request")
            mock("update_metadata")
            mock("generate_timestamp_for_course")
            mock("create_collections", return_value=12)
            cover = mock("extract_cover_from_epub", return_value=None)
            attempt = mock("upload_attempt", return_value=nullcontext(None))
            post = mock("post_create", side_effect=range(100, 108))
            dashboard = Mock()

            def run(session):
                (self.root / "metadata.json").write_text(json.dumps(metadata))
                post.reset_mock()
                upload_book.main([str(self.root)], dashboard=session)
                return [c.kwargs["json"]["title"] for c in post.call_args_list]

            for bad in (None, "ab", ["one"], [1, ""], ["a\nb", ""], [" ", ""], ["x" * 121, ""]):
                metadata["lesson_headings"] = bad
                with self.subTest(bad=bad), self.assertRaisesRegex(ValueError, "lesson headings"):
                    run(dashboard)
            cover.assert_not_called()
            attempt.assert_not_called()
            post.assert_not_called()

            metadata["lesson_headings"] = labels
            self.assertEqual(run(dashboard), ["The First Day", "Chapter 2"])
            self.assertEqual(run(None), ["001", "002"])
            metadata.pop("lesson_headings")
            self.assertEqual(run(dashboard), ["001", "002"])

    def test_spine_order_and_split_across_documents(self):
        self.book(
            ("index_split_002.html", "<p>Chapter 2</p><p>B</p><p>Chapter 3</p><p>C</p>"
             "<p>- THE END -</p><p>Hope you have enjoyed reading!</p>"
             "<p>Come back to https://english-e-reader.net for more</p>"),
            ("index_split_001.html", "<p>CHAPTER ONE</p><p>A &amp; B</p>"),
            ("titlepage.xhtml", "<p>Title only</p>"),
            reverse=True,
        )
        for n in (2, 3, 1):
            (self.root / f"Book - Chapter 0{n}.mp3").write_text(str(n))
        result = reader.prepare(self.root)
        self.assertEqual(result["headings"], ["CHAPTER ONE", "Chapter 2", "Chapter 3"])
        lessons = self.lessons()
        self.assertEqual([text.splitlines()[-1] for text, _ in lessons], ["A & B", "B", "C"])
        self.assertEqual([Path(p).read_text() for _, p in lessons], ["1", "2", "3"])
        self.assertEqual(result, reader.prepare(self.root))

    def test_eleven_chapters_in_one_document(self):
        self.book(("index.xhtml", "".join(
            f"<h2>Chapter {n}</h2><p>Story {n}</p>" for n in range(1, 12)
        )))
        for n in range(1, 12):
            (self.root / f"track-{n}.mp3").write_text(str(n))
        self.assertEqual(reader.prepare(self.root)["chapters"], 11)
        for n, (text, track) in enumerate(self.lessons(), 1):
            self.assertEqual(text, f"Story {n}")
            self.assertEqual(Path(track).read_text(), str(n))

    def test_malformed_pairs_no_output_or_modification(self):
        self.book(("story.xhtml", "<p>Chapter I</p><p>One</p><p>Chapter II</p><p>Two</p>"))
        self.track.write_bytes(b"one")
        original = self.source.read_bytes()
        for directory in (self.root, "."):
            result = self.cli(directory)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(result.stdout + result.stderr, "")
        for name in ("1.mp3", "3.mp3", "part-2-a-3.mp3", "unknown.mp3"):
            other = self.root / name
            other.write_bytes(b"bad")
            with self.subTest(name=name), self.assertRaises(ValueError):
                reader.prepare(self.root)
            other.unlink()
        self.assertEqual(original, self.source.read_bytes())
        self.assertEqual(self.track.read_bytes(), b"one")

    def test_reject_symlink_and_ambiguous_text(self):
        self.book(("story.xhtml", "<p>Chapter 1</p><p>A</p><p>Chapter 3</p><p>B</p>"))
        self.track.write_bytes(b"one")
        other = self.root / "002.mp3"
        other.write_bytes(b"two")
        with self.assertRaises(ValueError):
            reader.prepare(self.root)
        other.unlink()
        self.book(("story.xhtml", "<p>Safe</p>"))
        self.track.unlink()
        self.track.symlink_to(self.source)
        with self.assertRaises(ValueError):
            reader.prepare(self.root)

    def test_only_strip_recognizable_front_matter(self):
        self.track.write_bytes(b"one")
        self.book(("story.xhtml", "<p>Prologue</p><p>Chapter 1</p><p>Story</p>"))
        with self.assertRaises(ValueError):
            reader.prepare(self.root)
        self.book(("story.xhtml", "<p>Sample</p><p>By A</p><p>Chapter 1</p><p>Story</p>"))
        self.assertEqual(reader.prepare(self.root)["headings"], ["Chapter 1"])
        self.assertEqual(self.lessons()[0][0], "Chapter 1\r\n\r\nStory")

    def test_cue_uses_only_local_source_and_centiseconds(self):
        self.book(("story.xhtml", "<p>Chapter I</p><p>A</p><p>Chapter II</p><p>B</p>"
                   "<p>Chapter III</p><p>C</p>"))
        self.track.write_bytes(b"source")
        self.cue.write_text('FILE "http://invalid.example/unsafe" MP3\n'
                            "  TRACK 01 AUDIO\n  INDEX 01 00:00:00\n"
                            "  TRACK 02 AUDIO\n  INDEX 01 05:17:44\n"
                            "  TRACK 03 AUDIO\n  INDEX 01 09:53:92\n")

        def fake_ffmpeg(args, **kwargs):
            self.assertEqual(args[args.index("-i") + 1], str(self.track))
            self.assertEqual(args[args.index("-segment_times") + 1], "317.440000,593.920000")
            self.assertEqual(args[args.index("-protocol_whitelist") + 1], "file")
            self.assertNotIn("unsafe", " ".join(args))
            self.assertFalse(kwargs.get("shell"))
            self.assertEqual(kwargs["env"], {})
            for n in (1, 2, 3):
                (kwargs["cwd"] / f"{n:03d}.mp3").write_bytes(bytes([n]) * 300)

        with patch("prepare_reader.os.access", return_value=True), \
                patch("prepare_reader.subprocess.run", side_effect=fake_ffmpeg):
            self.assertEqual(reader.prepare(self.root)["chapters"], 3)
        self.assertEqual([Path(p).read_bytes()[0] for _, p in self.lessons()], [1, 2, 3])

    def test_reject_bad_cue_or_missing_output_before_replacing_files(self):
        self.book(("story.xhtml", "<p>Chapter 1</p><p>A</p><p>Chapter 2</p><p>B</p>"))
        self.track.write_bytes(b"one")
        original = self.source.read_bytes()
        prefix = 'FILE "ignored" WAVE\nTRACK 01 AUDIO\nINDEX 01 00:00:00\n'
        for suffix in ("TRACK 03 AUDIO\nINDEX 01 00:00:50", "TRACK 02 AUDIO",
                       "TRACK 02 AUDIO\nINDEX 01 00:00:00", "FILE other WAVE"):
            self.cue.write_text(prefix + suffix)
            with self.subTest(suffix=suffix), self.assertRaises(ValueError):
                reader.prepare(self.root)
        self.cue.write_text(prefix + "TRACK 02 AUDIO\nINDEX 01 00:02:30")
        self.assertEqual(reader._cue(self.cue), [0, 2.4])
        with patch("prepare_reader.os.access", return_value=True), \
                patch("prepare_reader.subprocess.run"), self.assertRaises(ValueError):
            reader.prepare(self.root)
        self.assertEqual(original, self.source.read_bytes())
        self.assertEqual(self.track.read_bytes(), b"one")
