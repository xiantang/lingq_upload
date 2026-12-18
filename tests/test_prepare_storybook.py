"""Offline synthetic checks for the Storybooks Canada preparation worker."""

import json
import subprocess
import sys
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch

from ebooklib import epub

import prepare_storybook as worker


STORY = """
<nav>Navigation</nav>
<div id="text01">
  <h1><span class="def">Rain and Sun</span><span class="l2">Other title</span></h1>
  <audio id="audio01" src="/audio/en/0006/mp3/01.mp3"></audio>
  <audio id="audioplayer"><source src="/audio/en/0006/en-0006_rain.mp3"></audio>
</div>
<div id="text02">
  <div class="column level1-txt def"><h3>One &amp; two.</h3></div>
  <div class="column level1-txt l1"><h3>One &amp; two.</h3></div>
  <div class="column level1-txt l2"><h3>Translation</h3></div>
  <a href="#text03">Next</a>
</div>
<div id="text03">
  <div class="column level1-txt def"><h3>It’s
    <em>sunny</em>!</h3></div>
  <div class="column level1-txt l2"><h3>Another translation</h3></div>
</div>
<div id="colophon">
  <h5><span>Written by:</span> Pat Lane</h5>
  <h5><span>Read by:</span> Sam Test</h5>
  <h5><span>Language:</span> <a>English</a></h5>
  <h5><span>Level:</span> <a>Level 1</a></h5>
</div>
<footer>Copyright</footer>
"""


class StorybookTests(unittest.TestCase):
    def setUp(self):
        tmp = TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.source = self.root / "story.html"
        self.source.write_text(STORY, encoding="utf-8")
        self.audio = self.root / "001.mp3"
        self.audio.write_bytes(b"synthetic complete track")
        self.meta = {
            "title": "Rain and Sun", "author": "Pat Lane", "source": "Storybooks Canada",
            "sourceURL": "https://storybookscanada.ca/stories/en/0006/",
            "storybook": {"level": 1, "narrator": "Sam Test",
                          "audio_url": "https://storybookscanada.ca/audio/en/0006/en-0006_rain.mp3"},
        }
        (self.root / "metadata.json").write_text(json.dumps(self.meta))

    def run_worker(self):
        return subprocess.run(
            [sys.executable, "-B", worker.__file__, str(self.root)],
            capture_output=True, timeout=10, env={},
        )

    def test_short_story_one_lesson_only_english_once(self):
        result = self.run_worker()
        self.assertEqual(result.returncode, 0)
        self.assertEqual(result.stderr, b"")
        self.assertEqual(json.loads(result.stdout), {"chapters": 1, "headings": ["Rain and Sun"]})
        with patch("dotenv.load_dotenv"):
            import upload_book
        files = upload_book.discover_book_files(str(self.root))
        headings = []
        lessons = upload_book.prepare_lessons(
            epub.read_epub(files["epub"]), files["mp3s"], headings=headings,
        )
        self.assertEqual(lessons, [("One & two.\r\n\r\nIt’s sunny!", str(self.audio))])
        self.assertEqual(headings, ["Rain and Sun"])
        self.assertEqual(self.audio.read_bytes(), b"synthetic complete track")

    def test_wrong_story_credits_or_recording_rejected(self):
        for old, new in (
            ("Rain and Sun", "Another book"), ("Pat Lane", "Other author"),
            ("Sam Test", ""), ("English", "French"), ("Level 1", "Level 8"),
            ("</h1>", "</h1><h1>Other</h1>"),
            ("Pat Lane</h5>", "Pat Lane</h5><h5>Written by: Pat Lane</h5>"),
            ("en-0006_rain.mp3", "en-0007_rain.mp3"), ("/audio/en/", "/audio/fr/"),
            ("en-0006_rain.mp3", "mp3/02.mp3"),
        ):
            with self.subTest(old=old, new=new), self.assertRaises(ValueError):
                worker._extract(STORY.replace(old, new), self.meta)
        for key, value in (("sourceURL", "https://invalid.example/stories/en/0006/"),
                           ("source", "Other"), ("storybook", {"narrator": "Different reader"}),
                           ("storybook", {"audio_url": "https://invalid.example/track.mp3"}),
                           ("storybook", {"level": 5})):
            with self.subTest(key=key), self.assertRaises(ValueError):
                worker._extract(STORY, dict(self.meta, **{key: value}))

    def test_incomplete_or_ambiguous_pages_rejected(self):
        for old, new in (
            ('id="text03"', 'id="text04"'), ('id="text03"', 'id="text02"'),
            ("One &amp; two.", ""), ("level1-txt def", "level1-txt l2"),
            ("level1-txt l1", "level1-txt def"),
        ):
            with self.subTest(old=old), self.assertRaises(ValueError):
                worker._extract(STORY.replace(old, new), self.meta)

    def test_ambiguous_or_unsafe_inputs_never_publish(self):
        extra = self.root / "002.mp3"
        extra.write_bytes(b"snippet")
        result = self.run_worker()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(result.stdout + result.stderr, b"")
        extra.unlink()
        self.audio.unlink()
        self.audio.symlink_to(self.source)
        with self.assertRaises(ValueError):
            worker.prepare(self.root)
        self.assertFalse((self.root / "book.epub").exists())
