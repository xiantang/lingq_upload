"""Check the public English LingQ catalog before creating a private book."""

import re
import unicodedata
from urllib.parse import parse_qs, urljoin, urlsplit

import requests

from upload_policy import UploadValidationError


_SEARCH = "https://www.lingq.com/api/v3/en/search/"
_WEB = "https://www.lingq.com/en/learn/en/web"
_MAX_PAGES = 10
_LEVEL = re.compile(r"\s*\([ABC][12]\+?\)$", re.I)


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


def _search(key, query, kind, titles):
    seen = set()
    for page in range(1, _MAX_PAGES + 1):
        response = requests.get(
            _SEARCH,
            params={"q": query, "type": kind, "page": page, "page_size": 100},
            headers={"Authorization": key},
            timeout=30,
            allow_redirects=False,
        )
        if response.status_code != 200:
            raise ValueError
        data = response.json()
        if not isinstance(data, dict) or not {"results", "next", "previous"} <= data.keys():
            raise ValueError
        rows = data["results"]
        if not isinstance(rows, list) or (not rows and (page > 1 or data["next"] is not None)):
            raise ValueError
        if page == 1 and data["previous"] is not None:
            raise ValueError
        if page > 1 and _page_number(data["previous"]) != page - 1:
            raise ValueError
        for row in rows:
            if not isinstance(row, dict) or row.get("type") != kind:
                raise ValueError
            item_id = row.get("id")
            if type(item_id) is not int or item_id <= 0 or item_id in seen:
                raise ValueError
            seen.add(item_id)
            if row.get("status") in ("private", "external"):
                continue
            if row.get("status") != "shared":
                raise ValueError
            match = _matches(row.get("title"), titles)
            if kind == "collection":
                if match:
                    return f"{_WEB}/library/course/{item_id}"
                continue
            course_id = row.get("collectionId")
            if course_id is not None and (type(course_id) is not int or course_id <= 0):
                raise ValueError
            course = row.get("collectionTitle")
            if match or (course is not None and _matches(course, titles)):
                lesson = f"{_WEB}/reader/{item_id}"
                return f"{_WEB}/library/course/{course_id} {lesson}" if course_id else lesson
        if data["next"] is None:
            return None
        if _page_number(data["next"]) != page + 1:
            raise ValueError
    raise ValueError  # A bounded, unfinished search cannot clear the upload.


def require_no_public_duplicate(key: str, title: str, *, aliases=()) -> None:
    """Block shared title matches and searches that cannot establish a result."""
    if not isinstance(key, str) or not key.strip():
        raise UploadValidationError("APIKey is required for the public LingQ catalog check.")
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
                match = _search(key, query, kind, titles)
                if match:
                    raise UploadValidationError(f"Public LingQ duplicate found. Review {match}")
    except UploadValidationError:
        raise
    except (requests.RequestException, TypeError, ValueError):
        raise UploadValidationError("Cannot verify the public LingQ catalog. Upload stopped.") from None
