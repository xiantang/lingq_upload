"""One private book upload for the dashboard. Only fixed JSON leaves this worker."""

import json
import logging
import os
import sys
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path

import requests

import lingq_catalog
from upload_history import checked_request, response_json
from upload_policy import UploadValidationError

_LESSONS = "https://www.lingq.com/api/v3/en/lessons/"
_COLLECTIONS = "https://www.lingq.com/api/v3/en/collections/"


def _private_resource(item, expected_id, account):
    return (
        isinstance(item, dict)
        and type(item.get("id")) is int and item["id"] == expected_id
        and type(item.get("sharedById")) is int and item["sharedById"] == account
        and item.get("status") == "private"
    )


class _DashboardUpload:
    def __init__(self, account):
        self.account = account
        self.attempt = None

    def reserve(self, attempt, metadata, digest):
        """Check the account and the latest snapshot in the same lock as insertion."""
        self.attempt = attempt
        account, attempt_id = attempt.identity
        if account != self.account:
            raise UploadValidationError("Unexpected LingQ account.")
        db = attempt.db
        latest = db.execute("""
            SELECT account_id, run_id FROM sync_runs JOIN run_languages USING(account_id,run_id)
            WHERE language='en' AND status='complete'
            ORDER BY observed_at DESC, run_id DESC, account_id DESC LIMIT 1
        """).fetchone()
        if not latest or latest[0] != account:
            raise UploadValidationError("A matching complete English catalog is required.")
        names = {lingq_catalog._normalize(metadata["title"])}
        if metadata.get("work_title"):
            names.add(lingq_catalog._normalize(metadata["work_title"]))
        if "" in names:
            raise UploadValidationError("Invalid book title.")
        prior = db.execute("""
            SELECT title, NULL FROM course_observations JOIN courses USING(account_id,course_id)
            WHERE account_id=? AND run_id=? AND language='en'
            UNION ALL
            SELECT title, sha256 FROM upload_attempts AS a
            LEFT JOIN upload_materials AS m ON a.account_id=m.account_id
                AND a.attempt_id=m.attempt_id AND m.kind='epub'
            WHERE a.account_id=? AND a.attempt_id<>? AND language='en'
              AND outcome IN ('running','succeeded','uncertain')
        """, (*latest, account, attempt_id))
        for title, epub_hash in prior:
            # Also compare "Book - Author" labels in older snapshots.
            if digest == epub_hash or (lingq_catalog._normalize(title)
                                       and lingq_catalog._matches(title, names)):
                raise lingq_catalog.DuplicateTitle("Duplicate book.")

    def verify(self, key):
        """Confirm the whole private course, including every acknowledged lesson."""
        course_id = self.attempt.course_id
        expected = set(self.attempt.lesson_ids)
        url = f"{_COLLECTIONS}{course_id}/"

        def get(endpoint, **kwargs):
            return response_json(checked_request(
                requests.get, endpoint, headers={"Authorization": key}, timeout=30, **kwargs
            ))

        course = get(url)
        if (not expected or not _private_resource(course, course_id, self.account)
                or type(course.get("lessonsCount")) is not int
                or course["lessonsCount"] != len(expected)):
            raise UploadValidationError("Cannot verify private course.")
        pending = expected.copy()
        for page in range(1, len(expected) + 1):
            data = get(url + "lessons/", params={"page": page, "page_size": 100})
            if (not isinstance(data, dict) or type(data.get("count")) is not int
                    or data["count"] != len(expected)
                    or not isinstance(data.get("results"), list) or not data["results"]
                    or "next" not in data):
                break
            for row in data["results"]:
                lesson_id = row.get("id") if isinstance(row, dict) else None
                if (not _private_resource(row, lesson_id, self.account)
                        or lesson_id not in pending or type(row.get("collectionId")) is not int
                        or row["collectionId"] != course_id):
                    raise UploadValidationError("Cannot verify private lesson.")
                pending.remove(lesson_id)
            if not pending and data["next"] is None:
                return
            if not pending or not isinstance(data["next"], str) or not data["next"]:
                break
        raise UploadValidationError("Incomplete lesson confirmation.")


def _validate(directory):
    media = Path(os.environ["LINGQ_MEDIA_ROOT"])
    if (not directory.is_absolute() or not media.is_absolute() or directory.is_symlink()
            or not directory.is_dir() or directory.resolve().parent != media.resolve(strict=True)
            or directory.name.startswith(".") or any(c in str(directory) for c in "*?[")
            or not os.environ["APIKey"].strip() or not os.environ["LINGQ_ANALYTICS_DB"]
            or os.environ.get("status") != "private" or os.environ.get("postAddress") != _LESSONS
            or os.environ.get("PYTHON_DOTENV_DISABLED") != "1"):
        raise UploadValidationError("Invalid worker settings.")
    for folder in (directory, directory / (directory.name + "_splitted")):
        if folder.is_symlink() or folder.is_dir() and any(p.is_symlink() for p in folder.iterdir()):
            raise UploadValidationError("Unsafe book files.")


def run(args):
    session = None
    try:
        raw, account_id = args
        account = int(account_id)
        if not 0 < account < 2**63 or str(account) != account_id:
            raise ValueError
        directory = Path(raw)
        _validate(directory)
        import upload_book

        if upload_book.key != os.environ["APIKey"] or upload_book.postAddress != _LESSONS:
            raise UploadValidationError("Invalid uploader settings.")
        session = _DashboardUpload(account)
        upload_book.main([str(directory)], dashboard=session)
        return "private", session.attempt.course_id
    except (Exception, SystemExit) as error:
        attempt = session.attempt if session else None
        if attempt and attempt.may_have_written:
            return "uncertain", attempt.course_id or 0
        if isinstance(error, lingq_catalog.DuplicateTitle):
            return "duplicate", 0
        if isinstance(error, lingq_catalog.IncompleteSearch):
            return "incomplete", 0
        if isinstance(error, (ValueError, FileNotFoundError, KeyError, SystemExit)):
            return "invalid", 0
        return "failed", 0


def main():
    logging.disable(logging.CRITICAL)
    with open(os.devnull, "w") as sink, redirect_stdout(sink), redirect_stderr(sink):
        state, course_id = run(sys.argv[1:])
    print(json.dumps({"state": state, "course_id": course_id}))


if __name__ == "__main__":
    main()
