"""Prepare a downloaded English e-Reader book locally, before private upload."""

import json
import os
import re
import subprocess
import sys
from contextlib import redirect_stderr, redirect_stdout
from html import escape
from pathlib import Path
from tempfile import TemporaryDirectory

import ebooklib
from bs4 import BeautifulSoup
from ebooklib import epub


_NUMBERS = {
    word: index
    for words in (
        "one two three four five six seven eight nine ten eleven twelve thirteen fourteen "
        "fifteen sixteen seventeen eighteen nineteen twenty",
        "i ii iii iv v vi vii viii ix x xi xii xiii xiv xv xvi xvii xviii xix xx",
    )
    for index, word in enumerate(words.split(), 1)
}
_MARKER = re.compile(r"^chapter\s+([0-9]{1,3}|[a-z]+)\b", re.I)
_EXTRA = re.compile(
    r"(?:cover|title(?:page)?|copyright|contents|toc|nav|glossary|exercises|activities)"
    r"(?:[-_ ]?[0-9]+)?$", re.I
)


def _order(tracks):
    """Use a single unambiguous sequence, then let the uploader sort lexically."""
    if not 1 <= len(tracks) <= 256 or any(t.stat().st_size == 0 for t in tracks):
        raise ValueError
    if len(tracks) == 1:
        return tracks
    by_number = {}
    for path in tracks:
        numbers = re.findall(r"[0-9]+", path.stem)
        if len(numbers) != 1:
            raise ValueError
        by_number[int(numbers[0])] = path
    if sorted(by_number) != list(range(1, len(tracks) + 1)):
        raise ValueError
    return [by_number[i] for i in sorted(by_number)]


def _cue(path):
    """Read only track boundaries. Never resolve or use CUE-supplied file paths."""
    if path.stat().st_size > 128 * 1024:
        raise ValueError
    starts = []
    files = tracks = 0
    for line in path.read_text(encoding="utf-8-sig").upper().splitlines():
        line = line.strip()
        kind = line.split(maxsplit=1)[0] if line else ""
        if kind == "FILE":
            files += 1
        elif kind == "TRACK":
            match = re.fullmatch(r"TRACK\s+([0-9]{1,3})\s+AUDIO", line)
            if not match or files != 1 or tracks != len(starts) or int(match[1]) != tracks + 1:
                raise ValueError
            tracks += 1
        elif kind == "INDEX":
            match = re.fullmatch(r"INDEX\s+01\s+([0-9]{1,3}):([0-5][0-9]):([0-9]{2})", line)
            if not match or tracks != len(starts) + 1:
                raise ValueError
            starts.append(tuple(map(int, match.groups())))
        elif kind not in ("", "TITLE", "PERFORMER", "REM"):
            raise ValueError
    if files != 1 or not 2 <= tracks <= 256 or tracks != len(starts) or starts[0] != (0, 0, 0):
        raise ValueError
    if any(b <= a for a, b in zip(starts, starts[1:])):
        raise ValueError
    # Some English e-Reader cues use hundredths instead of CD frames.
    rate = 100 if any(frame >= 75 for _, _, frame in starts) else 75
    return [minutes * 60 + seconds + frame / rate for minutes, seconds, frame in starts]


def _split(track, starts, scratch):
    programs = ("/opt/homebrew/bin/ffmpeg", "/usr/bin/ffmpeg")
    ffmpeg = next(p for p in programs if os.access(p, os.X_OK))
    subprocess.run(
        [ffmpeg, "-nostdin", "-loglevel", "error", "-xerror", "-protocol_whitelist", "file",
         "-f", "mp3", "-i", str(track), "-map", "0:a:0", "-map_metadata", "-1",
         "-c:a", "copy", "-f", "segment", "-segment_start_number", "1",
         "-segment_times", ",".join(f"{t:.6f}" for t in starts[1:]),
         "-reset_timestamps", "1", "%03d.mp3"],
        cwd=scratch, env={}, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL, timeout=120, check=True,
    )
    parts = list(scratch.glob("*.mp3"))
    if len(parts) != len(starts) or any(part.stat().st_size < 256 for part in parts):
        raise ValueError


def _marker(text):
    match = _MARKER.match(text)
    if match:
        token = match[1].casefold()
        return int(token) if token.isdigit() else _NUMBERS.get(token)
    return None


def _blocks(doc):
    soup = BeautifulSoup(doc.content, "html.parser")
    body = soup.body or soup
    for element in body.select("nav, script, style"):
        element.decompose()
    for element in body.find_all(["p", "h1", "h2", "h3", "h4", "h5", "h6"]):
        text = " ".join(element.get_text().split())
        if text:
            yield element.name, text


def _chapters(book, count, metadata):
    # Ebooklib returns manifest order, which can differ from reading order.
    docs = list(book.get_items_of_type(ebooklib.ITEM_DOCUMENT))
    spine = [book.get_item_with_id(uid) for uid, linear in book.spine if linear != "no"]
    if not spine or None in spine or len(set(spine)) != len(spine):
        raise ValueError
    body = []
    for doc in spine:
        if isinstance(doc, epub.EpubNav) or _EXTRA.fullmatch(Path(doc.file_name).stem):
            continue
        # Ebooklib may expose plain .html spine documents as generic EpubItem.
        # The uploader only sees ITEM_DOCUMENT, so normalize these to XHTML.
        if doc not in docs and doc.media_type != "text/html":
            raise ValueError
        blocks = list(_blocks(doc))
        if blocks:
            body.append(blocks)

    flat = [block for page in body for block in page]
    if (len(flat) >= 3 and flat[-3][1].upper() == "- THE END -"
            and flat[-2][1].startswith("Hope you have enjoyed ")
            and re.match(r"Come back to https?://english-e-reader\.net\b", flat[-1][1])):
        del flat[-3:]
        if len(body[-1]) < 3:
            raise ValueError
        body[-1] = body[-1][:-3]
        footer = True
    else:
        footer = False
    marks = []
    for i, (_, text) in enumerate(flat):
        number = _marker(text)
        if number is not None:
            marks.append((i, number))
    if marks:
        if [num for _, num in marks] != list(range(1, count + 1)):
            raise ValueError
        starts = [i for i, _ in marks] + [len(flat)]
        # Only drop recognizable title and author lines. A short prologue may
        # be part of the recording, so reject it instead of silently cutting it.
        author = (metadata.get("author") or "").strip().casefold()
        front = {metadata["title"].strip().casefold(), author, "by " + author}
        if any(text.casefold() not in front for _, text in flat[:starts[0]]):
            raise ValueError
        chapters = [flat[start:end] for start, end in zip(starts, starts[1:])]
    else:
        chapters = body
    if len(chapters) != count:
        raise ValueError
    for chapter in chapters:
        if not any(tag == "p" and _marker(text) is None for tag, text in chapter):
            raise ValueError

    # Existing, upload-ready EPUBs retain the original artwork and metadata.
    unchanged = (
        not footer and docs == spine and chapters == body and len(body) == len(docs)
        and not any(re.search("split|title|copyright|toc|contents", d.file_name, re.I) for d in docs)
    )
    return chapters, unchanged


def _heading(chapter):
    tag, label = chapter[0]
    if tag.startswith("h") and len(label) <= 120:
        return label
    if _MARKER.fullmatch(label) and _marker(label):
        return label
    return ""


def _write_epub(path, chapters, metadata):
    normalized = epub.EpubBook()
    normalized.set_identifier(metadata.get("sourceURL") or "english-e-reader")
    normalized.set_title(metadata["title"])
    normalized.set_language("en")
    if metadata.get("author"):
        normalized.add_author(metadata["author"])
    pages = []
    for index, chapter in enumerate(chapters, 1):
        page = epub.EpubHtml(title=f"Chapter {index}", file_name=f"lesson-{index:03d}.xhtml")
        page.content = "".join(f"<{tag}>{escape(text)}</{tag}>" for tag, text in chapter)
        normalized.add_item(page)
        pages.append(page)
    normalized.spine = pages
    normalized.toc = pages
    normalized.add_item(epub.EpubNcx())
    epub.write_epub(str(path), normalized, {"raise_exceptions": True})


def prepare(root):
    """Normalize one isolated download directory after the Go archive checks."""
    if not root.is_absolute() or root.is_symlink() or not root.is_dir():
        raise ValueError
    if any(p.is_symlink() or not p.is_file() for p in root.iterdir()):
        raise ValueError
    metadata = json.loads((root / "metadata.json").read_text(encoding="utf-8"))
    if not isinstance(metadata["title"], str) or not metadata["title"].strip():
        raise ValueError
    source, = root.glob("*.epub")
    tracks = _order(list(root.glob("*.mp3")))
    cues = list(root.glob("*.cue"))
    starts = None
    if cues and len(tracks) == 1:
        cue, = cues
        starts = _cue(cue)
    count = len(starts or tracks)
    chapters, unchanged = _chapters(epub.read_epub(str(source)), count, metadata)
    with TemporaryDirectory(dir=root) as temp:
        scratch = Path(temp)
        replacement = scratch / "book.epub"
        if not unchanged:
            _write_epub(replacement, chapters, metadata)
            verified = _chapters(epub.read_epub(str(replacement)), count, metadata)
            if verified != (chapters, True):
                raise ValueError
        if starts:
            _split(tracks[0], starts, scratch)
            tracks[0].rename(scratch / "original")
        elif any(track.name != f"{i:03d}.mp3" for i, track in enumerate(tracks, 1)):
            for i, track in enumerate(tracks, 1):
                track.rename(scratch / f"{i:03d}.mp3")
        for track in scratch.glob("*.mp3"):
            track.rename(root / track.name)
        if not unchanged:
            replacement.replace(source)
    return {"chapters": count, "headings": [_heading(c) for c in chapters]}


def main(argv):
    try:
        directory, = argv
        # A parser warning can contain text taken from a malformed download.
        with redirect_stdout(None), redirect_stderr(None):
            result = prepare(Path(directory))
    except Exception:
        return 1
    print(json.dumps(result))
    return 0


if __name__ == "__main__":
    os.umask(0o077)
    sys.exit(main(sys.argv[1:]))
