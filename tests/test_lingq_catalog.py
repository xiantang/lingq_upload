"""Offline coverage of the public LingQ duplicate check."""

import json
import os
import sqlite3
import unittest
from datetime import datetime
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import Mock, patch

import requests

from lingq_catalog import (
    CatalogUnavailable,
    PublicCheck,
    check_public_title,
    main,
    require_no_public_duplicate,
    save_public_check,
)
from upload_policy import UploadValidationError


SEARCH = "https://www.lingq.com/api/v3/en/search/"
KEY = "Token synthetic"
TITLE = "The Lost Pearl"
BOOK = "https://english-e-reader.net/book/the-lost--pearl"


def page(*items, following=None, previous=None):
    return Mock(status_code=200, json=Mock(return_value={
        "results": list(items), "next": following, "previous": previous,
    }))


def course(title=TITLE, status="shared", item_id=21):
    return {"type": "collection", "id": item_id, "status": status, "title": title}


def lesson(title, **extra):
    return {"type": "content", "id": 35, "status": "shared", "title": title, **extra}


class CatalogTests(unittest.TestCase):
    def setUp(self):
        guard = patch("requests.sessions.Session.request", side_effect=AssertionError("Live HTTP"))
        guard.start()
        self.addCleanup(guard.stop)
        get = patch("lingq_catalog.requests.get")
        self.get = get.start()
        self.addCleanup(get.stop)

    def test_grader_page_title_and_cefr_are_not_part_of_the_book_name(self):
        self.get.return_value = page(course("The Lighthouse by B. Smith (B1+)"))
        with self.assertRaisesRegex(UploadValidationError, "/library/course/21"):
            require_no_public_duplicate(
                KEY, "GR - The Lighthouse (A2) - B. Smith - English-e-reader"
            )
        self.assertEqual(self.get.call_args.kwargs["params"]["q"], "The Lighthouse")

    def test_invalid_inputs_make_no_request(self):
        for key, title in (("", TITLE), (KEY, " "), (KEY, "?!")):
            with self.subTest(title=title), self.assertRaises(UploadValidationError):
                require_no_public_duplicate(key, title)
        self.get.assert_not_called()

    def test_structured_match_for_batch_and_unknown_visibility(self):
        self.get.side_effect = [
            page(), page(lesson(TITLE, collectionId=21, collectionTitle=TITLE)),
            page(course(status="pending")),
            page(course(item_id=2**63)),
        ]
        self.assertEqual(check_public_title(KEY, TITLE), PublicCheck("match", 21, 35))
        self.assertEqual(check_public_title(KEY, TITLE), PublicCheck("incomplete"))
        self.assertEqual(check_public_title(KEY, TITLE), PublicCheck("incomplete"))

    def test_ignores_private_and_external_matches_and_unrelated_shared_titles(self):
        def search(url, *, params, headers, timeout, allow_redirects):
            self.assertEqual(url, SEARCH)
            self.assertEqual(headers["Authorization"], KEY)
            self.assertFalse(allow_redirects)
            self.assertGreater(timeout, 0)
            self.assertEqual((params["page"], params["page_size"]), (1, 100))
            if params["type"] == "collection":
                return page(course(status="private"), course("The Lost Ship", item_id=22),
                            course("The Lost Pearls", item_id=23))
            self.assertEqual(params["type"], "content")
            return page(lesson(TITLE, status="private"), lesson(TITLE, status="external", id=36),
                        lesson("A Pearl Necklace", id=37))

        self.get.side_effect = search
        self.assertIsNone(require_no_public_duplicate(KEY, TITLE))
        searches = [call.kwargs["params"] for call in self.get.call_args_list]
        self.assertEqual({s["type"] for s in searches if s["q"] == TITLE},
                         {"collection", "content"})

    def test_normalized_shared_course_returns_the_course_link(self):
        self.get.return_value = page(course("LOST—PEARL!"))
        with self.assertRaisesRegex(UploadValidationError, "/library/course/21"):
            require_no_public_duplicate(KEY, TITLE)

    def test_one_word_book_with_legacy_author_suffix(self):
        for title, result in (("Aladdin", "Aladdin - Ruth Hobart"),
                              ("The Interpreter", "The Interpreter — Charles Randolph"),
                              ("Aladdin - Ruth Hobart - English-e-reader", "Aladdin – Ruth Hobart")):
            with self.subTest(title=title):
                self.get.return_value = page(course(result))
                self.assertEqual(check_public_title(KEY, title), PublicCheck("match", 21))
        self.get.side_effect = [page(course("Aladdin returns - Story time")), page()]
        self.assertEqual(check_public_title(KEY, "Aladdin"), PublicCheck("no_match"))

    def test_searches_alternate_title(self):
        def search(url, *, params, **kwargs):
            if params["q"] == "Captain Grey" and params["type"] == "collection":
                return page(course("Captain Grey"))
            return page()

        self.get.side_effect = search
        with self.assertRaisesRegex(UploadValidationError, "/library/course/21"):
            require_no_public_duplicate(KEY, TITLE, aliases=("Captain Grey",))

    def test_identifies_course_from_lesson_and_standalone_chapter(self):
        for item in (lesson("The Ghost Ship", collectionId=21, collectionTitle=TITLE),
                     lesson("The Lost Pearl(01)")):
            with self.subTest(item=item):
                self.get.side_effect = [page(), page(item)]
                with self.assertRaisesRegex(UploadValidationError, "/reader/35"):
                    require_no_public_duplicate(KEY, TITLE)

    def test_checks_second_page_of_same_search(self):
        self.get.side_effect = [
            page(course("The Lost Ship", item_id=22), following=SEARCH + "?page=2"),
            page(course(), previous=SEARCH + "?page=1"),
        ]
        with self.assertRaisesRegex(UploadValidationError, "/library/course/21"):
            require_no_public_duplicate(KEY, TITLE)
        first, second = self.get.call_args_list
        self.assertEqual(second.args[0], SEARCH)
        self.assertEqual(second.kwargs["params"], {**first.kwargs["params"], "page": 2})

    def test_sweep_paces_every_request_including_pages_and_aliases(self):
        events = []

        def search(url, *, params, **kwargs):
            events.append((params["q"], params["type"], params["page"]))
            if params["q"] == "Beacon":
                return page(course("Beacon"))
            if params["type"] == "content":
                return page()
            if params["page"] == 1:
                return page(course("Other"), following="?page=2")
            return page(course("Another", item_id=22), previous="?page=1")

        self.get.side_effect = search
        check = check_public_title(KEY, "Harbor", aliases=["Beacon"],
                                   before_request=lambda: events.append("pace"))
        self.assertEqual(check, PublicCheck("match", 21))
        self.assertEqual(events, [
            "pace", ("Harbor", "collection", 1), "pace", ("Harbor", "collection", 2),
            "pace", ("Harbor", "content", 1), "pace", ("Beacon", "collection", 1),
        ])

    def test_sweep_can_abort_before_the_next_get(self):
        pace = Mock(side_effect=[None, RuntimeError("budget")])
        self.get.return_value = page()
        with self.assertRaisesRegex(RuntimeError, "budget"):
            check_public_title(KEY, "Beacon", before_request=pace)
        self.get.assert_called_once()

    def test_sweep_outages_are_sanitized_and_never_retried(self):
        for response, status, seconds in (
            (requests.Timeout(KEY), None, None),
            (Mock(status_code=429, headers={"Retry-After": " 120 "}), 429, 120),
            (Mock(status_code=503, headers={"Retry-After": "0"}), 503, None),
            (Mock(status_code=403, headers={"Retry-After": KEY}), 403, None),
            (Mock(status_code=200, json=Mock(side_effect=ValueError(KEY))), 200, None),
        ):
            with self.subTest(status=status):
                self.get.reset_mock()
                self.get.side_effect = [response]
                with self.assertRaises(CatalogUnavailable) as raised:
                    check_public_title(KEY, TITLE, raise_on_unavailable=True)
                self.assertEqual(raised.exception.status_code, status)
                self.assertEqual(raised.exception.retry_after_seconds, seconds)
                self.assertNotIn(KEY, str(raised.exception))
                self.get.assert_called_once()
        self.get.side_effect = [page(course(status="pending"))]
        self.assertEqual(check_public_title(KEY, TITLE, raise_on_unavailable=True),
                         PublicCheck("incomplete"))

    def test_rejects_untrusted_or_looping_next_without_forwarding_key(self):
        for url in ("https://outside.invalid/?page=2", SEARCH + "?page=1"):
            with self.subTest(url=url):
                self.get.reset_mock()
                self.get.side_effect = [page(course("The Lost Ship"), following=url)]
                with self.assertRaises(UploadValidationError):
                    require_no_public_duplicate(KEY, TITLE)
                self.get.assert_called_once()

    def test_repeated_page_does_not_clear_upload(self):
        self.get.side_effect = [
            page(course("The Lost Ship"), following="?page=2"),
            page(course("The Lost Ship"), previous="?page=1"),
        ]
        with self.assertRaises(UploadValidationError):
            require_no_public_duplicate(KEY, TITLE)
        self.assertEqual(self.get.call_count, 2)

    def test_pending_does_not_hide_later_public_match_or_clear_a_search(self):
        unknown = course(status="pending", item_id=44)
        self.get.side_effect = [page(unknown, course()), page(unknown)]
        self.assertEqual(check_public_title(KEY, TITLE), PublicCheck("match", 21))
        self.assertEqual(check_public_title(KEY, TITLE), PublicCheck("incomplete"))

    def test_uncertain_search_blocks_upload_and_redacts_errors(self):
        secret = "synthetic-private-detail"
        for result in (
            requests.Timeout(secret),
            Mock(status_code=302, text=secret),
            Mock(status_code=429, text=secret),
            Mock(status_code=200, json=Mock(side_effect=ValueError(secret))),
            Mock(status_code=200, json=Mock(return_value={"results": []})),
            page(None),
            page(course(secret, status="unknown")),
            page({**course(secret), "id": False}),
        ):
            with self.subTest(result=result):
                self.get.side_effect = [result]
                with self.assertRaises(UploadValidationError) as raised:
                    require_no_public_duplicate(KEY, TITLE)
                self.assertNotIn(secret, str(raised.exception))
                self.assertNotIn(KEY, str(raised.exception))


class PublicCheckStorageTests(unittest.TestCase):
    def setUp(self):
        temp = TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.path = Path(temp.name) / "catalog #1.sqlite"
        self.db = sqlite3.connect(self.path)
        self.addCleanup(self.db.close)
        migrations = Path(__file__).resolve().parents[1] / "internal/storage/migrations"
        for migration in sorted(migrations.glob("*.sql")):
            self.db.executescript(migration.read_text())
        entry = {
            "source": "englishereader", "source_url": BOOK,
            "work_id": "book", "edition_id": "book",
            "metadata": {"title": TITLE, "candidate": {"id": "book"}},
        }
        self.db.execute("""
            INSERT INTO discovery_history(candidate_id, retrieved_at, entry)
            VALUES ('book', '2026-01-01T00:00:00Z', ?)
        """, (json.dumps(entry),))
        self.db.commit()
        env = patch.dict(os.environ, {"LINGQ_ANALYTICS_DB": str(self.path)}, clear=True)
        env.start()
        self.addCleanup(env.stop)

    def rows(self):
        return self.db.execute("""
            SELECT source_url, title, result, public_course_id, public_lesson_id
            FROM graded_catalog_checks
        """).fetchall()

    @patch("dotenv.load_dotenv")
    @patch("requests.sessions.Session.request")
    def test_refresh_without_an_upload(self, request, _env):
        os.environ["APIKey"] = KEY
        request.return_value = page(course())
        with patch("builtins.print"):
            self.assertEqual(main(["--book", "the-lost--pearl"]), 0)
        self.assertEqual(self.rows(), [(BOOK, TITLE, "match", 21, None)])
        request.assert_called_once()
        self.assertEqual(request.call_args.kwargs["method"].lower(), "get")
        self.assertEqual(request.call_args.kwargs["params"]["q"], TITLE)

    @patch("dotenv.load_dotenv")
    @patch("requests.sessions.Session.request")
    def test_refresh_storybook_keeps_same_title_english_reader_check(self, request, _env):
        link = "https://storybookscanada.ca/stories/en/0006/"
        self.assertTrue(save_public_check(self.path, BOOK, TITLE, PublicCheck("no_match")))
        self.db.execute("""
            INSERT INTO discovery_history(candidate_id, retrieved_at, entry)
            VALUES ('story', '2026-01-02T00:00:00Z', ?)
        """, (json.dumps({"source": "storybookscanada", "source_url": link,
                          "work_id": "story", "edition_id": "story",
                          "metadata": {"title": TITLE, "candidate": {"id": "story"}}}),))
        self.db.commit()
        os.environ["APIKey"] = KEY
        request.return_value = page(course())
        with patch("builtins.print"):
            self.assertEqual(main(["--book", "storybookscanada-0006"]), 0)
        request.assert_called_once()
        self.assertEqual(request.call_args.kwargs["method"].lower(), "get")
        for invalid in (link.rstrip("/"), link + "?token=secret", link.replace("/en/", "/fr/")):
            self.assertFalse(save_public_check(self.path, invalid, TITLE, PublicCheck("incomplete")))
        self.assertCountEqual(self.rows(), [(BOOK, TITLE, "no_match", None, None),
                                            (link, TITLE, "match", 21, None)])

    @patch("lingq_catalog.requests.get")
    def test_incomplete_upload_search_cannot_erase_previous_match(self, get):
        get.side_effect = [page(), page(lesson(TITLE, collectionId=21)), requests.Timeout(KEY)]
        with self.assertRaisesRegex(UploadValidationError, "/library/course/21"):
            require_no_public_duplicate(KEY, "Private label", aliases=iter([TITLE]), source_url=BOOK)
        self.assertEqual(self.rows(), [(BOOK, TITLE, "match", 21, 35)])
        with self.assertRaisesRegex(UploadValidationError, "Cannot verify"):
            require_no_public_duplicate(KEY, TITLE, source_url=BOOK)
        self.assertEqual(self.rows(), [(BOOK, TITLE, "match", 21, 35)])
        get.side_effect = None
        get.return_value = page()
        require_no_public_duplicate(KEY, TITLE, source_url=BOOK)
        self.assertEqual(self.rows(), [(BOOK, TITLE, "no_match", None, None)])
        timestamp = self.db.execute("SELECT checked_at FROM graded_catalog_checks").fetchone()[0]
        datetime.strptime(timestamp, "%Y-%m-%dT%H:%M:%S.%fZ")
        self.assertEqual(len(timestamp), 27)

    def checked_at(self):
        return self.db.execute("SELECT checked_at FROM graded_catalog_checks").fetchone()[0]

    def test_sweep_compare_and_save_keeps_newer_manual_results(self):
        def sweep(check, expected):
            return save_public_check(self.path, BOOK, TITLE, check, expected_checked_at=expected)

        self.assertTrue(sweep(PublicCheck("incomplete"), None))
        self.assertTrue(sweep(PublicCheck("no_match"), self.checked_at()))
        previous = self.checked_at()
        self.assertTrue(save_public_check(self.path, BOOK, TITLE, PublicCheck("match", 78)))
        manual = self.checked_at()
        self.assertFalse(sweep(PublicCheck("no_match"), None))
        self.assertFalse(sweep(PublicCheck("no_match"), previous))
        self.assertFalse(sweep(PublicCheck("incomplete"), manual))
        self.assertEqual(self.checked_at(), manual)
        self.assertEqual(self.rows(), [(BOOK, TITLE, "match", 78, None)])

    def test_sweep_requires_exact_current_title_even_if_normalization_matches(self):
        self.db.execute("""
            INSERT INTO discovery_history(candidate_id, retrieved_at, entry)
            SELECT candidate_id, '2026-01-02T00:00:00Z',
                   json_set(entry, '$.metadata.title', 'Lost Pearl')
            FROM discovery_history WHERE candidate_id='book'
        """)
        self.db.commit()
        self.assertFalse(save_public_check(self.path, BOOK, TITLE, PublicCheck("no_match"),
                                           expected_checked_at=None))
        self.assertEqual(self.rows(), [])

    @patch("dotenv.load_dotenv")
    @patch("lingq_catalog.requests.get")
    def test_failed_cli_refresh_preserves_positive_match_and_original_date(self, get, _env):
        self.assertTrue(save_public_check(self.path, BOOK, TITLE, PublicCheck("match", 21, 35)))
        original = self.checked_at()
        os.environ["APIKey"] = KEY
        get.side_effect = requests.Timeout(KEY)
        with patch("builtins.print") as output:
            self.assertEqual(main(["--book", "the-lost--pearl"]), 1)
        output.assert_called_once_with("incomplete")
        self.assertEqual(self.rows(), [(BOOK, TITLE, "match", 21, 35)])
        self.assertEqual(self.checked_at(), original)

    def test_batch_saves_only_a_known_canonical_discovery_pair(self):
        check = PublicCheck("match", public_lesson_id=35)
        for url, title in ((BOOK + "?token=secret", TITLE), (BOOK + "-unknown", TITLE),
                           (BOOK, "Private label"), ("file:///tmp/book", TITLE)):
            with self.subTest(url=url):
                self.assertFalse(save_public_check(self.path, url, title, check))
        self.assertEqual(self.rows(), [])
        self.assertTrue(save_public_check(self.path, BOOK, TITLE, check))
        self.assertEqual(self.rows(), [(BOOK, TITLE, "match", None, 35)])

    def test_invalid_ids_and_missing_database_are_rejected(self):
        for values in (("match", None), ("match", True), ("match", -1),
                       ("no_match", 42), ("incomplete", 42)):
            with self.subTest(values=values), self.assertRaises(ValueError):
                PublicCheck(*values)
        missing = self.path.with_name("missing.sqlite")
        with self.assertRaises(UploadValidationError):
            save_public_check(missing, BOOK, TITLE, PublicCheck("no_match"))
        self.assertFalse(missing.exists())
