"""Turn a staged English Storybooks Canada page and full recording into one lesson."""

import json
import os
import re
import sys
from contextlib import redirect_stderr, redirect_stdout
from html import escape
from pathlib import Path
from tempfile import TemporaryDirectory

from bs4 import BeautifulSoup
from ebooklib import epub


def _text(tag):
    return " ".join(tag.get_text().split())


def _extract(html, meta):
    match = re.fullmatch(r"https://storybookscanada\.ca/stories/en/([0-9]{4})/", meta["sourceURL"])
    if not match or meta["source"] != "Storybooks Canada":
        raise ValueError
    story = match[1]
    page = BeautifulSoup(html, "html.parser")
    for tag in page.select("script, style, template, nav, footer, button"):
        tag.decompose()
    for br in page.find_all("br"):
        br.replace_with(" ")

    # The cover contains parallel title spans. The colophon has the English
    # credits used to identify this edition in the discovery catalog.
    heading, = page.select("h1")
    title, = heading.select("span.def")
    if not _text(title) or _text(title) != meta["title"]:
        raise ValueError
    credits = {}
    for line in page.select("#colophon h5"):
        label, sep, value = _text(line).partition(":")
        if not sep:
            continue
        if label in credits:
            raise ValueError
        credits[label] = value.strip()
    if (not credits.get("Written by") or credits["Written by"] != meta["author"]
            or credits.get("Language") != "English" or not credits.get("Read by")
            or not re.fullmatch(r"Level [1-5]", credits.get("Level", ""))):
        raise ValueError
    info = meta.get("storybook", {})
    for field, label in (("narrator", "Read by"), ("illustrator", "Illustrated by")):
        if info.get(field) and info[field] != credits.get(label):
            raise ValueError
    if "level" in info and credits["Level"] != f"Level {info['level']}":
        raise ValueError

    # Page-level <audio> elements refer to snippets. Verify the full narration
    # belongs to the same story. No link from the HTML is fetched here.
    source, = page.select("audio#audioplayer source")
    audio = source.get("src", "")
    if audio.startswith("/audio/en/"):
        audio = "https://storybookscanada.ca" + audio
    if not re.fullmatch(
        rf"https://storybookscanada\.ca/audio/en/{story}/en-{story}_[a-z0-9_-]+\.mp3", audio,
    ) or info.get("audio_url", audio) != audio:
        raise ValueError

    pages = page.find_all("div", id=re.compile(r"^text[0-9]+$"))
    if len(pages) < 2 or pages[0].find("h1") is not heading:
        raise ValueError
    paragraphs = []
    for i, part in enumerate(pages, 1):
        if part["id"] != f"text{i:02d}":
            raise ValueError
        if i == 1:
            continue
        # Only .def is the default-language text. .l1 duplicates the English
        # and .l2 supplies a translation. Neither belongs in the transcript.
        block, = part.select("div.def")
        line, = block.select("h3")
        content = _text(line)
        if not content or _text(block) != content:
            raise ValueError
        paragraphs.append(content)
    if len(page.select("div.def")) != len(paragraphs) or pages[-1].select_one(
        f'a[href="#text{len(pages) + 1:02d}"]'
    ):
        raise ValueError
    return paragraphs


def prepare(root):
    if not root.is_absolute() or root.is_symlink() or not root.is_dir():
        raise ValueError
    if any(p.is_symlink() or not p.is_file() for p in root.iterdir()):
        raise ValueError
    audio, = root.glob("*.mp3")
    if (audio.name != "001.mp3" or not 0 < audio.stat().st_size <= 64 << 20
            or any(root.glob("*.epub"))):
        raise ValueError
    source, metadata = root / "story.html", root / "metadata.json"
    if source.stat().st_size > 8 << 20 or metadata.stat().st_size > 1 << 20:
        raise ValueError
    meta = json.loads(metadata.read_text(encoding="utf-8"))
    paragraphs = _extract(source.read_text(encoding="utf-8"), meta)

    title = meta["title"]
    book = epub.EpubBook()
    book.set_identifier(meta["sourceURL"])
    book.set_language("en")
    book.set_title(title)
    book.add_author(meta["author"])
    # An unsplit document keeps even a <200-character story in prepare_lessons.
    lesson = epub.EpubHtml(title=title, file_name="story.xhtml")
    lesson.content = f"<h1>{escape(title)}</h1>" + "".join(
        f"<p>{escape(text)}</p>" for text in paragraphs
    )
    book.add_item(lesson)
    book.add_item(epub.EpubNcx())
    book.spine = [lesson]
    book.toc = [lesson]
    with TemporaryDirectory(dir=root) as scratch:
        output = Path(scratch) / "book.epub"
        epub.write_epub(str(output), book, {"raise_exceptions": True})
        output.replace(root / "book.epub")
    return {"chapters": 1, "headings": [title]}


def main(argv):
    try:
        directory, = argv
        with redirect_stdout(None), redirect_stderr(None):
            result = prepare(Path(directory))
    except Exception:
        return 1
    print(json.dumps(result))
    return 0


if __name__ == "__main__":
    os.umask(0o077)
    sys.exit(main(sys.argv[1:]))
