"""Synthetic-only speech worker checks without optional speech dependencies."""

import io
import subprocess
import sys
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import MagicMock, Mock, call, patch

import synthesize_lesson as speech


class SynthesisTests(unittest.TestCase):
    def setUp(self):
        tmp = TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)

    def test_chunks_keep_every_word_in_order(self):
        words = [f"word{i}" for i in range(140)]
        text = " ".join(words) + ".\r\n\r\nIs it over?\nNo, not yet."
        chunks = list(speech._chunks(text.encode()))
        self.assertTrue(all(0 < len(body) <= 220 for body, _ in chunks))
        self.assertEqual(" ".join(body for body, _ in chunks).split(), text.split())
        self.assertEqual(chunks[-2:], [("Is it over?", 0.40), ("No, not yet.", 0.40)])
        self.assertEqual(chunks[-3][1], 0.40)

    def test_no_silent_truncation_or_invalid_input(self):
        exact = b"word " * 12000
        self.assertEqual(sum(len(t.split()) for t, _ in speech._chunks(exact)), 12000)
        with patch.object(speech, "_load") as load:
            for data in (exact + b"x", b"\xff", b"", b" \n ", b"a\x00b", b"a" * 221):
                output = io.BytesIO()
                self.assertNotEqual(speech.main([str(self.root)], io.BytesIO(data), output), 0)
                self.assertEqual(output.getvalue(), b"")
            load.assert_not_called()

    def test_default_voice_and_bad_output(self):
        numpy = MagicMock()
        engine = Mock()
        audio = Mock(ndim=1, size=1024)
        with patch.dict(sys.modules, {"numpy": numpy}):
            engine.create.return_value = (audio, speech.RATE)
            speech._pcm(engine, "Test.")
            engine.create.assert_called_once_with(
                "Test.", voice="af_heart", speed=0.95, lang="en-us",
            )
            engine.create.return_value = (audio, 8000)
            with self.assertRaises(ValueError):
                speech._pcm(engine, "Test.")
            engine.create.return_value = (audio, speech.RATE)
            numpy.isfinite.return_value.all.return_value = False
            with self.assertRaises(ValueError):
                speech._pcm(engine, "Test.")

    @patch("synthesize_lesson.os.access", return_value=True)
    @patch("synthesize_lesson._load")
    @patch("synthesize_lesson._pcm")
    @patch("synthesize_lesson.subprocess.run")
    def test_complete_mp3_only(self, run, pcm, load, access):
        raw = b"Part one.\nPart two."
        mp3 = b"ID3" + b"x" * 10000

        def encode(argv, **kwargs):
            self.assertEqual(argv[0], "/opt/homebrew/bin/ffmpeg")
            self.assertEqual(argv[argv.index("-protocol_whitelist") + 1], "pipe")
            self.assertNotIn("Part one.", argv)
            self.assertEqual(kwargs["env"], {})
            self.assertFalse(kwargs.get("shell"))
            self.assertTrue(kwargs["check"])
            data = kwargs["stdin"].read().replace(b"\0", b"")
            self.assertEqual(data, b"1122")
            kwargs["stdout"].write(mp3)

        pcm.side_effect = [b"11", b"22"]
        run.side_effect = encode
        out = io.BytesIO()
        self.assertEqual(speech.main([str(self.root)], io.BytesIO(raw), out), 0)
        self.assertEqual(out.getvalue(), mp3)
        self.assertEqual(pcm.call_args_list, [
            call(load.return_value, "Part one."), call(load.return_value, "Part two."),
        ])

    @patch("synthesize_lesson.os.access", return_value=True)
    @patch("synthesize_lesson._load")
    @patch("synthesize_lesson._pcm")
    @patch("synthesize_lesson.subprocess.run")
    def test_never_publish_partial_or_oversized_audio(self, run, pcm, load, access):
        def reject():
            out = io.BytesIO()
            raw = io.BytesIO(b"First.\nLast.")
            self.assertNotEqual(speech.main([str(self.root)], raw, out), 0)
            self.assertEqual(out.getvalue(), b"")

        pcm.side_effect = [b"11", ValueError("synthetic speech error")]
        reject()
        run.assert_not_called()
        pcm.side_effect = None
        pcm.return_value = b"22"
        run.side_effect = subprocess.CalledProcessError(1, "ffmpeg")
        reject()
        with patch.object(speech, "MAX_MP3", 24000):
            for size in (0, 20, 24001):
                run.side_effect = lambda *args, **kw: kw["stdout"].write(b"x" * size)
                reject()
        self.assertEqual(run.call_count, 4)

    def test_bad_model_cli_is_silent(self):
        (self.root / speech.MODEL).write_bytes(b"wrong digest")
        result = subprocess.run(
            [sys.executable, "-B", speech.__file__, str(self.root)],
            env={}, input=b"Private text.", capture_output=True, timeout=10,
        )
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(result.stdout + result.stderr, b"")
