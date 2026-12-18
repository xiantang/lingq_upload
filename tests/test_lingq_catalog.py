"""Offline coverage of the public LingQ duplicate check."""

import unittest
from unittest.mock import Mock, patch

import requests

from lingq_catalog import require_no_public_duplicate
from upload_policy import UploadValidationError


SEARCH = "https://www.lingq.com/api/v3/en/search/"
KEY = "Token synthetic"
TITLE = "The Lost Pearl"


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
