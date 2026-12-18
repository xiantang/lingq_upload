"""Offline English narration. Read one UTF-8 lesson and emit a complete MP3."""

import hashlib
import os
import subprocess
import sys
from pathlib import Path
from tempfile import TemporaryFile

MAX_TEXT = 60_000
MAX_MP3 = 64 << 20
RATE = 24_000
BITRATE = 96_000
# Release model-files-v1.0. Later exports reuse filenames but differ in format.
MODEL = "kokoro-v1.0.onnx"
VOICES = "voices-v1.0.bin"
DIGESTS = {
    MODEL: "7d5df8ecf7d4b1878015a32686053fd0eebe2bc377234608764cc0ef3636a6c5",
    VOICES: "bca610b8308e8d99f32e6fe4197e7ec01679264efed0cac9140fe9c29f1fbf7d",
}


def _load(directory):
    if not directory.is_absolute() or directory.is_symlink() or not directory.is_dir():
        raise ValueError
    for name, digest in DIGESTS.items():
        path = directory / name
        if path.is_symlink() or not path.is_file():
            raise ValueError
        with path.open("rb") as file:
            if hashlib.file_digest(file, "sha256").hexdigest() != digest:
                raise ValueError

    # Optional dependencies live only in the isolated speech environment.
    import onnxruntime
    from kokoro_onnx import Kokoro

    onnxruntime.set_seed(27)
    return Kokoro(str(directory / MODEL), str(directory / VOICES))


def _chunks(raw):
    """Keep paragraph order, preferring sentence boundaries over word breaks."""
    if len(raw) > MAX_TEXT:
        raise ValueError
    text = raw.decode("utf-8")
    if not text.strip() or any(ord(c) < 32 and c not in "\n\r\t" for c in text):
        raise ValueError
    for line in text.splitlines():
        chunk = ""
        for word in line.split():
            if len(word) > 220:
                raise ValueError
            if len(chunk) >= 115 and chunk.rstrip("\"'”’)").endswith((".", "?", "!")):
                yield chunk, 0.25
                chunk = ""
            elif chunk and len(chunk) + 1 + len(word) > 220:
                yield chunk, 0.10
                chunk = ""
            chunk = f"{chunk} {word}" if chunk else word
        if chunk:
            yield chunk, 0.40


def _pcm(engine, text):
    import numpy as np

    audio, rate = engine.create(text, voice="af_heart", speed=0.95, lang="en-us")
    if (rate != RATE or audio.ndim != 1 or not audio.size
            or not np.isfinite(audio).all() or not np.any(audio)):
        raise ValueError
    return (np.clip(audio, -1, 1) * 32767).astype("<i2").tobytes()


def synthesize(directory, raw):
    chunks = list(_chunks(raw))
    ffmpeg = next(p for p in ("/opt/homebrew/bin/ffmpeg", "/usr/bin/ffmpeg")
                  if os.access(p, os.X_OK))
    engine = _load(directory)
    # Anonymous files avoid buffering an entire lesson in RAM. Bound duration
    # before encoding and reject oversize results instead of clipping the end.
    limit = (MAX_MP3 * 8 // BITRATE) * RATE * 2
    with TemporaryFile() as pcm, TemporaryFile() as encoded:
        for text, pause in chunks:
            pcm.write(_pcm(engine, text))
            pcm.write(b"\0\0" * int(pause * RATE))
            if pcm.tell() > limit:
                raise ValueError
        # With constant bitrate the MP3 cannot be shorter than this, even
        # before accounting for frame padding and the container header.
        expected = pcm.tell() * BITRATE // (RATE * 16)
        pcm.seek(0)
        subprocess.run(
            [ffmpeg, "-nostdin", "-loglevel", "error", "-xerror", "-protocol_whitelist", "pipe",
             "-f", "s16le", "-ar", str(RATE), "-ac", "1", "-i", "pipe:0",
             "-map_metadata", "-1", "-c:a", "libmp3lame", "-b:a", str(BITRATE),
             "-f", "mp3", "pipe:1"],
            env={}, stdin=pcm, stdout=encoded, stderr=subprocess.DEVNULL, timeout=120, check=True,
        )
        if not expected <= encoded.tell() <= MAX_MP3:
            raise ValueError
        encoded.seek(0)
        return encoded.read()


def main(argv, source, output):
    try:
        directory, = argv
        audio = synthesize(Path(directory), source.read(MAX_TEXT + 1))
        output.write(audio)
        output.flush()
        return 0
    except Exception:
        return 1


if __name__ == "__main__":
    os.umask(0o077)
    # Silence native libraries as well as Python. Only validated audio may
    # cross the process boundary, even when an exception includes lesson text.
    with os.fdopen(os.dup(1), "wb") as output, open(os.devnull, "wb") as sink:
        os.dup2(sink.fileno(), 1)
        os.dup2(sink.fileno(), 2)
        sys.exit(main(sys.argv[1:], sys.stdin.buffer, output))
