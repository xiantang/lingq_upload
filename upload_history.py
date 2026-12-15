"""Optional private upload history in the analytics database."""

import json
import os
import sqlite3
from contextlib import closing, contextmanager
from datetime import datetime, timezone
from pathlib import Path
from uuid import uuid4

import requests

from upload_policy import UploadValidationError, upload_status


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


def _response_id(response):
    data = response_json(response)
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
        return _response_id(response)
    except (requests.RequestException, _UploadError, ValueError):
        raise RuntimeError("Cannot verify the LingQ account for upload history.") from None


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


def post_create(url, *, attempt, course=False, **kwargs) -> int:
    """Require an ID on every create and record it before the next step."""
    upload_status()
    if attempt is not None:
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
    resource_id = _response_id(response)
    if attempt is None:
        return resource_id
    if course:
        attempt.set_course(resource_id)
    else:
        if resource_id in attempt.lesson_ids:
            raise _UploadError("invalid_response")
        attempt.lesson_ids.append(resource_id)
        attempt.save()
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
def upload_attempt(key, title, source, author=None):
    """Record one operation, without holding a database lock over network I/O."""
    upload_status()
    path = os.getenv("LINGQ_ANALYTICS_DB")
    if not path:
        yield None
        return

    # Open only an existing database. Autocommit makes progress durable even
    # if the process dies during a later HTTP request.
    uri = Path(path).expanduser().absolute().as_uri() + "?mode=rw"
    try:
        with closing(sqlite3.connect(uri, uri=True, isolation_level=None)) as db:
            db.execute("SELECT 1 FROM upload_attempts LIMIT 0")
            attempt = _Attempt(db, _account_id(key), title, source, author)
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
