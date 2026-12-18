"""Check the public English LingQ catalog before creating a private book."""

import argparse
import os
import re
import sqlite3
import unicodedata
from contextlib import closing
from dataclasses import dataclass
from datetime import datetime, timezone
from pathlib import Path
from typing import Optional
from urllib.parse import parse_qs, urljoin, urlsplit

import requests

from upload_policy import UploadValidationError


_SEARCH = "https://www.lingq.com/api/v3/en/search/"
_WEB = "https://www.lingq.com/en/learn/en/web"
_MAX_PAGES = 10
_UNGUARDED = object()
_LEVEL = re.compile(r"\s*\([ABC][12]\+?\)$", re.I)
_BOOK = re.compile(r"https://english-e-reader\.net/book/([a-z0-9]+(?:-+[a-z0-9]+)*)")
_STORY = re.compile(r"https://storybookscanada\.ca/stories/en/([0-9]{4})/")


def storybook_slug(source_url):
    """Return the exact staging folder for a canonical English story URL."""
    match = _STORY.fullmatch(source_url) if isinstance(source_url, str) else None
    return f"storybookscanada-{match[1]}" if match else None


def _valid_id(value):
    return type(value) is int and 0 < value < 2**63


@dataclass(frozen=True)
class PublicCheck:
    """Only a confirmed public match carries identifiers."""

    result: str
    public_course_id: Optional[int] = None
    public_lesson_id: Optional[int] = None

    def __post_init__(self):
        ids = (self.public_course_id, self.public_lesson_id)
        if (self.result not in ("match", "no_match", "incomplete")
                or any(i is not None and not _valid_id(i) for i in ids)
                or (self.result == "match") != any(ids)):
            raise ValueError("Invalid public catalog result.")


def _unbrand(title):
    if not isinstance(title, str):
        raise ValueError
    title = _LEVEL.sub("", " ".join(title.split()))
    title = re.sub(r"^[\[(]?gr\b[\W_]*", "", title, flags=re.I)
    # The downloader retains the page title "Book - Author - English-e-reader".
    # Keep any earlier hyphenated parts of the book title intact.
    parts = title.rsplit(" - ", 2)
    if len(parts) == 3 and parts[-1].casefold() == "english-e-reader":
        title = parts[0]
    title = re.sub(
        r"(?:^|[\s_–—:|(\[\-]+)english[\W_]*e[\W_]*reader(?:\.net)?[\W_]*$",
        "", title, flags=re.I,
    )
    return _LEVEL.sub("", title).strip()


def _normalize(title):
    text = unicodedata.normalize("NFKD", _unbrand(title).casefold())
    text = "".join(c for c in text if not unicodedata.combining(c) and c not in "'’‘")
    # A chapter number may be appended directly to the title, e.g. "Pearl01".
    words = re.findall(r"[^\W\d_]+|\d+", text)
    if len(words) > 1 and words[0] in ("a", "an", "the"):
        words.pop(0)
    return " ".join(words)


def _matches(value, titles):
    text = _normalize(value)
    if not text:
        raise ValueError
    # Legacy uploads often use "Book - Author". A spaced dash provides a
    # boundary for one-word titles without matching every mention of a word.
    parts = re.split(r"\s+[-–—]\s+", value, maxsplit=1)
    if len(parts) == 2 and _normalize(parts[0]) in titles:
        return True
    for title in titles:
        if text == title or text.startswith(f"{title} by "):
            return True
        if " " in title and f" {title} " in f" {text} ":
            return True
        # Avoid treating every occurrence of a single common word as a book.
        if re.match(rf"^{re.escape(title)} (?:(?:chapter|part|episode) .+|\d+\b)", text):
            return True
    return False


def _page_number(link):
    # Validate the continuation, but never send credentials to a returned URL.
    if not isinstance(link, str) or not link.strip():
        raise ValueError
    url = urlsplit(urljoin(_SEARCH, link))
    if url._replace(query="").geturl() != _SEARCH:
        raise ValueError
    pages = parse_qs(url.query, keep_blank_values=True).get("page", ["1"])
    if len(pages) != 1 or not pages[0].isdigit():
        raise ValueError
    return int(pages[0])


class IncompleteSearch(UploadValidationError):
    """The public catalog could not be checked completely."""


class CatalogUnavailable(IncompleteSearch):
    """A batch should pause. Expose no request, response body, or credentials."""

    def __init__(self, status_code=None, retry_after_seconds=None):
        super().__init__("The public LingQ catalog is unavailable.")
        self.status_code = status_code
        self.retry_after_seconds = retry_after_seconds


def _search(key, query, kind, titles, before_request):
    seen = set()
    for page in range(1, _MAX_PAGES + 1):
        if before_request is not None:
            before_request()
        try:
            response = requests.get(
                _SEARCH,
                params={"q": query, "type": kind, "page": page, "page_size": 100},
                headers={"Authorization": key},
                timeout=30,
                allow_redirects=False,
            )
        except requests.RequestException:
            raise CatalogUnavailable() from None
        if response.status_code != 200:
            retry = (getattr(response, "headers", None) or {}).get("Retry-After")
            seconds = None
            if isinstance(retry, str) and re.fullmatch(r"[0-9]{1,9}", retry.strip()):
                seconds = int(retry) or None
            raise CatalogUnavailable(response.status_code, seconds)
        try:
            data = response.json()
        except (requests.RequestException, ValueError):
            raise CatalogUnavailable(response.status_code) from None
        if not isinstance(data, dict) or not {"results", "next", "previous"} <= data.keys():
            raise ValueError
        rows = data["results"]
        if not isinstance(rows, list) or (not rows and (page > 1 or data["next"] is not None)):
            raise ValueError
        if page == 1 and data["previous"] is not None:
            raise ValueError
        if page > 1 and _page_number(data["previous"]) != page - 1:
            raise ValueError
        incomplete = False
        for row in rows:
            if not isinstance(row, dict) or row.get("type") != kind:
                raise ValueError
            item_id = row.get("id")
            if not _valid_id(item_id):
                raise ValueError
            if item_id in seen:
                incomplete = True
                continue
            seen.add(item_id)
            if row.get("status") in ("private", "external"):
                continue
            if row.get("status") != "shared":
                # A pending item cannot clear a search or hide a later,
                # explicitly shared match on the same page.
                incomplete = True
                continue
            match = _matches(row.get("title"), titles)
            if kind == "collection":
                if match:
                    return PublicCheck("match", public_course_id=item_id)
                continue
            course_id = row.get("collectionId")
            if course_id is not None and not _valid_id(course_id):
                raise ValueError
            course = row.get("collectionTitle")
            if match or (course is not None and _matches(course, titles)):
                return PublicCheck("match", course_id, item_id)
        if incomplete:
            raise ValueError
        if data["next"] is None:
            return None
        if _page_number(data["next"]) != page + 1:
            raise ValueError
    raise ValueError  # A bounded, unfinished search cannot clear the upload.


def check_public_title(key: str, title: str, *, aliases=(), before_request=None,
                       raise_on_unavailable=False) -> PublicCheck:
    """Check every title and alias. A sweep can pace GETs and stop on an outage."""
    if not isinstance(key, str) or not key.strip():
        return PublicCheck("incomplete")
    try:
        queries = {}
        titles = set()
        if isinstance(aliases, str):
            aliases = (aliases,)
        for value in (title, *aliases):
            display = _unbrand(value)
            normalized = _normalize(display)
            if not normalized:
                raise ValueError
            titles.add(normalized)
            queries.setdefault(display.casefold(), display)
            queries.setdefault(normalized, normalized)
        for query in queries.values():
            for kind in ("collection", "content"):
                match = _search(key, query, kind, titles, before_request)
                if match:
                    return match
    except CatalogUnavailable:
        if raise_on_unavailable:
            raise
        return PublicCheck("incomplete")
    except (requests.RequestException, TypeError, ValueError):
        return PublicCheck("incomplete")
    return PublicCheck("no_match")


def _latest_book(db, source_url):
    provider = "storybookscanada" if storybook_slug(source_url) else "englishereader"
    row = db.execute("""
        SELECT entry ->> '$.metadata.title' FROM discovery_history
        WHERE source = ? AND entry ->> '$.source_url' = ?
        ORDER BY retrieved_at DESC, snapshot_id DESC LIMIT 1
    """, (provider, source_url)).fetchone()
    return row[0] if row else None


def save_public_check(db_path, source_url, title, check: PublicCheck, *, aliases=(),
                      expected_checked_at=_UNGUARDED) -> bool:
    """Store a known book's result. Sweeps pass the exact previously seen timestamp
    (None for a new row) to avoid replacing a more recent manual check.
    """
    book = _BOOK.fullmatch(source_url) if isinstance(source_url, str) else None
    if not storybook_slug(source_url) and (not book or len(book[1]) > 255):
        return False
    if not isinstance(check, PublicCheck):
        raise ValueError("Expected a public catalog result.")
    if isinstance(aliases, str):
        aliases = (aliases,)
    searched = {_normalize(t) for t in (title, *aliases) if isinstance(t, str)}
    searched.discard("")
    try:
        uri = Path(db_path).expanduser().absolute().as_uri() + "?mode=rw"
        with closing(sqlite3.connect(uri, uri=True)) as db, db:
            db.execute("BEGIN IMMEDIATE")
            discovered_title = _latest_book(db, source_url)
            if not discovered_title or _normalize(discovered_title) not in searched:
                return False
            # BEGIN IMMEDIATE keeps the discovery and prior-result checks atomic
            # with the upsert, without holding a lock during the HTTP search.
            current = db.execute("""
                SELECT checked_at, result FROM graded_catalog_checks
                WHERE source_url = ? AND title = ?
            """, (source_url, discovered_title)).fetchone()
            if expected_checked_at is not _UNGUARDED:
                previous = current[0] if current else None
                if title != discovered_title or expected_checked_at != previous:
                    return False
            if current and current[1] == "match" and check.result == "incomplete":
                return False
            now = datetime.now(timezone.utc).isoformat(timespec="microseconds")
            db.execute("""
                INSERT INTO graded_catalog_checks
                    (source_url, title, checked_at, result, public_course_id, public_lesson_id)
                VALUES (?, ?, ?, ?, ?, ?)
                ON CONFLICT (source_url, title) DO UPDATE SET
                    checked_at = excluded.checked_at, result = excluded.result,
                    public_course_id = excluded.public_course_id,
                    public_lesson_id = excluded.public_lesson_id
            """, (source_url, discovered_title, now.replace("+00:00", "Z"), check.result,
                  check.public_course_id, check.public_lesson_id))
            return True
    except (sqlite3.Error, OSError, ValueError):
        raise UploadValidationError(
            "Cannot record the public catalog check. "
            "Check LINGQ_ANALYTICS_DB and run analytics init."
        ) from None


class DuplicateTitle(UploadValidationError):
    """A public LingQ search found a possible title match."""


def require_no_public_duplicate(key: str, title: str, *, aliases=(), source_url=None) -> None:
    """Persist the lookup before blocking a duplicate or an incomplete search."""
    # The lookup and recorder must see the same aliases even for a one-shot iterator.
    try:
        aliases = (aliases,) if isinstance(aliases, str) else tuple(aliases)
    except TypeError:
        aliases = ()
        check = PublicCheck("incomplete")
    else:
        check = check_public_title(key, title, aliases=aliases)
    db_path = os.getenv("LINGQ_ANALYTICS_DB")
    if source_url and db_path:
        save_public_check(db_path, source_url, title, check, aliases=aliases)
    if not isinstance(key, str) or not key.strip():
        raise UploadValidationError("APIKey is required for the public LingQ catalog check.")
    if check.result == "match":
        links = []
        if check.public_course_id:
            links.append(f"{_WEB}/library/course/{check.public_course_id}")
        if check.public_lesson_id:
            links.append(f"{_WEB}/reader/{check.public_lesson_id}")
        raise DuplicateTitle(f"Public LingQ duplicate found. Review {' '.join(links)}")
    if check.result != "no_match":
        raise IncompleteSearch("Cannot verify the public LingQ catalog. Upload stopped.")


def main(argv=None):
    """Refresh one discovered book without invoking an upload path."""
    from dotenv import load_dotenv

    load_dotenv()
    parser = argparse.ArgumentParser(description=main.__doc__)
    parser.add_argument("--book", required=True, help="English e-Reader slug or storybookscanada-####")
    parser.add_argument("--db", default=os.getenv("LINGQ_ANALYTICS_DB") or ".lingq/analytics.sqlite")
    parser.add_argument("--search-title", action="append", default=[])
    args = parser.parse_args(argv)
    story = re.fullmatch(r"storybookscanada-([0-9]{4})", args.book)
    source = (f"https://storybookscanada.ca/stories/en/{story[1]}/" if story
              else "https://english-e-reader.net/book/" + args.book)
    if not story and (not _BOOK.fullmatch(source) or len(args.book) > 255):
        parser.error("Expected an English e-Reader slug or storybookscanada-####.")
    key = os.getenv("APIKey", "")
    if not key.strip():
        parser.error("APIKey is required to check the LingQ library.")
    try:
        uri = Path(args.db).expanduser().absolute().as_uri() + "?mode=ro"
        with closing(sqlite3.connect(uri, uri=True)) as db:
            title = _latest_book(db, source)
        if not title:
            parser.error("Book not found in discovery history.")
        check = check_public_title(key, title, aliases=args.search_title)
        saved = save_public_check(args.db, source, title, check)
        if not saved and check.result != "incomplete":
            parser.error("The discovery entry changed. Refresh and try again.")
    except (sqlite3.Error, OSError, UploadValidationError):
        parser.error("Cannot refresh the catalog check. Check the database and run analytics init.")
    print(check.result)
    return 1 if check.result == "incomplete" else 0


if __name__ == "__main__":
    raise SystemExit(main())
