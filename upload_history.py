"""Optional private upload history in the analytics database."""

import hashlib
import json
import os
import re
import sqlite3
from contextlib import closing, contextmanager
from datetime import datetime, timezone
from pathlib import Path
from tempfile import TemporaryFile
from uuid import uuid4

import requests

from upload_policy import UploadValidationError, upload_status, verify_private_collection


def _now():
    return datetime.now(timezone.utc).isoformat(timespec="microseconds").replace("+00:00", "Z")


class _UploadError(RuntimeError):
    """Only fixed, non-sensitive error codes may be persisted."""

    def __init__(self, code, message="Invalid response from LingQ."):
        self.code = code
        super().__init__(message)


def response_json(response):
    try:
        return response.json()
    except ValueError:
        raise _UploadError("invalid_response") from None


def _response_id(data):
    value = data.get("id") if isinstance(data, dict) else None
    if type(value) is not int or not 0 < value < 2**63:
        raise _UploadError("invalid_response")
    return value


def _account_id(key):
    if not key or not key.strip():
        raise ValueError("APIKey is required to record upload history.")
    try:
        response = requests.get(
            "https://www.lingq.com/api/v2/profiles/me/",
            headers={"Authorization": key},
            allow_redirects=False,
            timeout=30,
        )
        if response.status_code != 200:
            raise _UploadError("rejected")
        return _response_id(response_json(response))
    except (requests.RequestException, _UploadError, ValueError):
        raise RuntimeError("Cannot verify the LingQ account for upload history.") from None


def safe_label(value):
    """Keep short display labels only. Never truncate a suspect value."""
    if not value or len(value) > 255 or not value.isprintable():
        return None
    if value.startswith(".") or ".." in value or re.search(
        r"[/\\:?%#@=&<>]|www\.|token|bearer|api[-_ ]?key|password|secret|[a-z0-9]{32,}",
        value, re.I,
    ):
        return None
    key = os.getenv("APIKey", "").strip()
    if key and key.split()[-1] in value:
        return None
    return value


def _reference(path):
    path = Path(path)
    name = safe_label(path.name)
    root = os.getenv("LINGQ_MEDIA_ROOT")
    if not name or not root or not root.strip() or ".." in path.parts:
        return name, None
    try:
        base = Path(root).expanduser().absolute()
        relative = path.absolute().relative_to(base)
        if (not relative.parts or not all(map(safe_label, relative.parts))
                or path.resolve(strict=True) != base.resolve(strict=True) / relative):
            return name, None
        return name, relative.as_posix()
    except (OSError, ValueError, RuntimeError):
        return name, None


def _digest(stream, snapshot=None):
    digest = hashlib.sha256()
    for block in iter(lambda: stream.read(1024 * 1024), b""):
        digest.update(block)
        if snapshot is not None:
            snapshot.write(block)
    return digest.hexdigest()


@contextmanager
def media_snapshot(path):
    """Keep the hashed bytes stable even if another process edits the source."""
    with TemporaryFile() as snapshot:
        with open(path, "rb") as stream:
            digest = _digest(stream, snapshot)
        snapshot.seek(0)
        yield snapshot, digest


@contextmanager
def upload_media(attempt, position, kind, path):
    """Stream a verified copy for recorded uploads, one file at a time."""
    if attempt is None:
        with open(path, "rb") as stream:
            yield stream
        return
    with media_snapshot(path) as (stream, digest):
        expected = attempt.db.execute(
            """SELECT sha256 FROM upload_materials
               WHERE account_id=? AND attempt_id=? AND position=? AND kind=?""",
            (*attempt.identity, position, kind),
        ).fetchone()
        if not expected or expected[0] != digest:
            raise _UploadError("validation", "Media changed after inspection.")
        yield stream


class _Attempt:
    def __init__(self, db, account_id, title, source, author):
        self.db = db
        self.identity = (account_id, str(uuid4()))
        self.course_id = None
        self.lesson_ids = []
        self.may_have_written = False
        db.execute(
            """INSERT INTO upload_attempts
               (account_id, attempt_id, language, title, author, source, visibility,
                started_at, outcome)
               VALUES (?, ?, 'en', ?, ?, ?, 'private', ?, 'running')""",
            (*self.identity, title, author or None, source, _now()),
        )

    def material(self, position, kind, *, path=None, content=None, digest=None):
        """Hash file bytes or an in-memory payload without persisting its contents."""
        filename = relative = None
        if path is not None:
            if kind != "text":
                filename, relative = _reference(path)
            if digest is None:
                with open(path, "rb") as stream:
                    digest = _digest(stream)
        else:
            digest = hashlib.sha256(content).hexdigest()
        self.db.execute(
            """INSERT INTO upload_materials
               (account_id, attempt_id, position, kind, filename, relative_path, sha256)
               VALUES (?, ?, ?, ?, ?, ?, ?)""",
            (*self.identity, position, kind, filename, relative, digest),
        )

    def chapter(self, position, heading=None, alignment="unknown", timestamps=False):
        self.db.execute(
            """INSERT INTO upload_chapters
               (account_id, attempt_id, position, heading, alignment, audio_state, timestamp_state)
               VALUES (?, ?, ?, ?, ?, 'pending', ?)""",
            (*self.identity, position, safe_label(heading), alignment,
             "pending" if timestamps else "unknown"),
        )

    def confirm_lesson(self, lesson_id, position, includes_audio):
        if lesson_id in self.lesson_ids:
            raise _UploadError("invalid_response")
        self.lesson_ids.append(lesson_id)
        # Keep the legacy ID list and the chapter acknowledgement atomic.
        with self.db:
            self.db.execute("BEGIN")
            self.save()
            if position is not None:
                self.db.execute(
                    """UPDATE upload_chapters SET lesson_id=?, audio_state=?
                       WHERE account_id=? AND attempt_id=? AND position=?""",
                    (lesson_id, "confirmed" if includes_audio else "pending",
                     *self.identity, position),
                )

    def audio(self, position, state):
        self.db.execute(
            """UPDATE upload_chapters SET audio_state=?
               WHERE account_id=? AND attempt_id=? AND position=?""",
            (state, *self.identity, position),
        )

    def timestamp(self, lesson_id, state):
        self.db.execute(
            """UPDATE upload_chapters SET timestamp_state=?
               WHERE account_id=? AND attempt_id=? AND lesson_id=?""",
            (state, *self.identity, lesson_id),
        )

    def set_course(self, course_id):
        if self.course_id == course_id:
            return
        if self.course_id is not None:
            raise _UploadError("invalid_response")
        self.course_id = course_id
        self.save()

    def save(self, outcome="running", error_code=None):
        finished_at = None if outcome == "running" else _now()
        result = self.db.execute(
            """UPDATE upload_attempts SET course_id=?, lesson_ids=?, outcome=?,
                      error_code=?, finished_at=? WHERE account_id=? AND attempt_id=?""",
            (self.course_id, json.dumps(self.lesson_ids), outcome, error_code,
             finished_at, *self.identity),
        )
        if result.rowcount != 1:
            raise sqlite3.DatabaseError("Upload attempt is missing.")


def checked_request(method, url, *, expected=(200,), timeout=(10, 120), **kwargs):
    """Require a complete acknowledgement independently of history recording."""
    try:
        response = method(url, allow_redirects=False, timeout=timeout, **kwargs)
    except (requests.RequestException, ValueError):
        raise _UploadError("transport", "Cannot confirm the LingQ request.") from None
    status = response.status_code
    if status not in expected:
        # A timeout does not establish whether LingQ processed the request.
        if 400 <= status < 500 and status != 408:
            code = "rejected"
        elif 200 <= status < 300:
            code = "invalid_response"
        else:
            code = "remote"
        raise _UploadError(code, f"Unexpected LingQ response (HTTP {status}).")
    return response


def post_create(url, *, attempt, course=False, position=None, includes_audio=False, **kwargs) -> int:
    """Require an ID on every create and record it before the next step."""
    upload_status()
    if attempt is not None:
        if includes_audio:
            attempt.audio(position, "uncertain")
        previous_write = attempt.may_have_written
        attempt.may_have_written = True
    try:
        response = checked_request(
            requests.post, url, expected=(200, 201), timeout=(10, 300), **kwargs
        )
    except _UploadError as error:
        if attempt is not None and error.code == "rejected":
            attempt.may_have_written = previous_write
        raise
    data = response_json(response)
    resource_id = _response_id(data)
    if attempt is not None:
        if course:
            attempt.set_course(resource_id)
        else:
            attempt.confirm_lesson(resource_id, position, includes_audio)
    # Preserve acknowledged IDs for reconciliation even if the server ignored
    # the private setting. Never send the next part on a conflicting response.
    if "status" in data and data["status"] != "private":
        raise UploadValidationError("LingQ did not confirm private visibility. Upload stopped.")
    if course and "status" not in data:
        verify_private_collection(resource_id, kwargs.get("headers", {}).get("Authorization"))
    return resource_id


def _error_code(error):
    if isinstance(error, _UploadError):
        return error.code
    if isinstance(error, requests.RequestException):
        return "transport"
    if isinstance(error, (ValueError, FileNotFoundError)):
        return "validation"
    if isinstance(error, (KeyboardInterrupt, SystemExit)):
        return "interrupted"
    return "internal"


@contextmanager
def upload_attempt(key, title, source, author=None, *, admit=None):
    """Record one operation, without holding a database lock over network I/O."""
    upload_status()
    path = os.getenv("LINGQ_ANALYTICS_DB")
    if not path:
        if admit is not None:
            raise UploadValidationError("Dashboard uploads require upload history.")
        yield None
        return

    # Open only an existing database. Autocommit makes progress durable even
    # if the process dies during a later HTTP request.
    uri = Path(path).expanduser().absolute().as_uri() + "?mode=rw"
    try:
        with closing(sqlite3.connect(uri, uri=True, isolation_level=None)) as db:
            db.execute("SELECT 1 FROM upload_attempts LIMIT 0")
            db.execute("SELECT 1 FROM upload_chapters LIMIT 0")
            db.execute("SELECT 1 FROM upload_materials LIMIT 0")
            account_id = _account_id(key)
            # Reserve the title and EPUB together. Never hold this transaction
            # open during a LingQ request.
            with db:
                db.execute("BEGIN IMMEDIATE")
                attempt = _Attempt(db, account_id, title, source, author)
                if admit is not None:
                    admit(attempt)
            try:
                yield attempt
                if not attempt.course_id or not attempt.lesson_ids:
                    raise UploadValidationError("No course or lessons were confirmed.")
            except BaseException as error:
                outcome = "uncertain" if attempt.may_have_written else "failed"
                code = _error_code(error)
                attempt.save(outcome, code)
                if not isinstance(error, Exception) or isinstance(
                    error, (UploadValidationError, FileNotFoundError)
                ):
                    raise
                detail = f" {error}" if isinstance(error, _UploadError) else ""
                raise RuntimeError(
                    f"LingQ upload {outcome} ({code}).{detail} Check LingQ before retrying."
                ) from None
            attempt.save("succeeded")
    except sqlite3.Error:
        raise RuntimeError(
            "Cannot record upload history. Check LINGQ_ANALYTICS_DB, run analytics init "
            "and check LingQ before retrying."
        ) from None
