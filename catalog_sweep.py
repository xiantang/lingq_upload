"""Refresh public LingQ duplicate badges from the local graded-reader catalog."""

import argparse
import fcntl
import json
import math
import os
import sqlite3
import stat
import time
from contextlib import closing
from datetime import datetime, timedelta, timezone
from pathlib import Path

import lingq_catalog as catalog
from upload_policy import UploadValidationError

_BATCH = 40
_REQUEST_INTERVAL = 1.5
_RUN_SECONDS = 15 * 60
_MAX_REQUESTS = 240

# Match the dashboard's latest observation and exact (source URL, title) key.
# An identical rediscovery does not expire the last public search.
_DUE = """
WITH current_books AS (
    SELECT entry ->> '$.source_url' AS source_url, entry ->> '$.metadata.title' AS title,
           row_number() OVER (
               PARTITION BY candidate_id
               ORDER BY retrieved_at DESC, window_key DESC, enriched_at DESC
           ) AS position
    FROM discovery_history WHERE source IN ('englishereader','storybookscanada')
)
SELECT DISTINCT source_url, title, checked_at
FROM current_books LEFT JOIN graded_catalog_checks USING(source_url, title)
WHERE position = 1 AND (
    checked_at IS NULL OR checked_at <= CASE WHEN result = 'incomplete' THEN ? ELSE ? END
)
AND NOT EXISTS (SELECT 1 FROM json_each(?) WHERE key = source_url AND value = checked_at)
ORDER BY checked_at, source_url LIMIT ?
"""


def due_books(path, now, deferred=None):
    """Return new titles first, followed by the oldest expired checks."""
    def cutoff(hours):
        return (now - timedelta(hours=hours)).isoformat(timespec="microseconds").replace("+00:00", "Z")

    uri = path.as_uri() + "?mode=ro"
    with closing(sqlite3.connect(uri, uri=True)) as db:
        skipped = json.dumps(deferred or {})
        return db.execute(_DUE, (cutoff(3), cutoff(24), skipped, _BATCH)).fetchall()


class BudgetReached(Exception):
    """Leave unfinished titles due for the next tick."""


class Pacer:
    """Space all remote GETs, including alternate spellings and pagination."""

    def __init__(self):
        self.next_time = time.monotonic()
        self.deadline = self.next_time + _RUN_SECONDS
        self.requests = 0

    def __call__(self):
        now = time.monotonic()
        if max(now, self.next_time) >= self.deadline or self.requests >= _MAX_REQUESTS:
            raise BudgetReached
        if now < self.next_time:
            time.sleep(self.next_time - now)
        if time.monotonic() >= self.deadline:
            raise BudgetReached
        self.requests += 1
        self.next_time = time.monotonic() + _REQUEST_INTERVAL


def sweep(path, key):
    """Run one bounded batch. Persist only identifiers and outcome, never response text."""
    if not key or not key.strip():
        raise ValueError("missing credential")
    path = path.resolve(strict=True)
    # The OS releases the lock on exit, even after a crash. Keep it outside the
    # database so no transaction is held during a network call or sleep.
    fd = os.open(str(path) + ".catalog-lock", os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600)
    with os.fdopen(fd, "r+", encoding="ascii") as lock:
        info = os.fstat(fd)
        if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid() or info.st_nlink != 1:
            raise ValueError("invalid lock")
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            print("Catalog check already running")
            return 0
        state = json.loads(lock.read() or "{}")
        if state.get("resume", 0) > time.time():
            print("Catalog check cooling down")
            return 0
        # A failed refresh of a previous match keeps its real timestamp
        # on the badge. Defer that exact version too, so repeatedly incomplete
        # matches cannot occupy the whole batch on every tick.
        holds = {url: item for url, item in state.get("holds", {}).items()
                 if item["retry"] > time.time()}

        def checkpoint(resume=0):
            lock.seek(0)
            json.dump({"resume": resume, "holds": holds}, lock)
            lock.truncate()
            lock.flush()

        pacer = Pacer()
        results = {}
        counts = {"match": 0, "no_match": 0, "incomplete": 0}
        deferred = {url: item["stamp"] for url, item in holds.items()}
        for source, title, checked_at in due_books(path, datetime.now(timezone.utc), deferred):
            if title not in results:
                try:
                    results[title] = catalog.check_public_title(
                        key, title, before_request=pacer, raise_on_unavailable=True,
                    )
                except BudgetReached:
                    break
                except catalog.CatalogUnavailable as exc:
                    # Respect Retry-After across restarts. Keep a prior successful
                    # check intact and stop the whole batch on an outage.
                    wait = max(1800, exc.retry_after_seconds or 0)
                    checkpoint(math.ceil(time.time()) + wait)
                    if checked_at is None:
                        catalog.save_public_check(
                            path, source, title, catalog.PublicCheck("incomplete"),
                            expected_checked_at=None,
                        )
                    print("LingQ search unavailable, batch paused")
                    return 1
            check = results[title]
            if catalog.save_public_check(path, source, title, check, expected_checked_at=checked_at):
                counts[check.result] += 1
            elif checked_at and check.result == "incomplete":
                holds[source] = {"stamp": checked_at, "retry": time.time() + 3 * 3600}
        if holds or state:
            checkpoint()
        print("Catalog check", *(f"{name}={n}" for name, n in counts.items()),
              f"requests={pacer.requests}")
        return 0


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--db", required=True, type=Path)
    args = parser.parse_args(argv)
    try:
        return sweep(args.db, os.environ.get("APIKey"))
    except (ValueError, OSError, sqlite3.Error, UploadValidationError):
        print("Catalog check failed. Verify credentials, database and permissions.")
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
