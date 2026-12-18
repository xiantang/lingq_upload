"""Exercise the real request builders without local credentials, media or network."""

import io
import os
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import MagicMock, Mock, patch


SETTINGS = {
    "APIKey": "Token synthetic",
    "postAddress": "https://example.invalid/v3/lessons/",
    "PATH": os.defpath,
}


def reply(**body):
    return Mock(status_code=200, json=Mock(return_value=body))


# The legacy uploaders load credentials on import.
with patch.dict(os.environ, SETTINGS, clear=True), patch("dotenv.load_dotenv"):
    with patch("requests.sessions.Session.request", side_effect=AssertionError("HTTP on import")):
        import generate_timestamp
        import update_lesson
        import upload_book
        import upload_eligradedreaders
        import upload_podcast
        import upload_podcast_cmd
        import youtube_playlist_upload


class UploadPolicyTests(unittest.TestCase):
    def setUp(self):
        environment = patch.dict(os.environ, SETTINGS, clear=True)
        environment.start()
        self.addCleanup(environment.stop)

        transport = patch("requests.sessions.Session.request")
        self.request = transport.start()
        self.addCleanup(transport.stop)
        self.request.return_value.status_code = 200
        self.request.return_value.json.return_value = {
            "id": 42, "status": "private", "results": [{"id": 7}]
        }

    @patch("lingq_catalog.require_no_public_duplicate", return_value=None)
    def test_candidate_intent_never_overrides_private_upload(self, _catalog):
        fixtures = Path(__file__).resolve().parents[1] / "internal/candidate/testdata"
        for name in ("legacy.json", "partial.json", "complete.json"):
            with self.subTest(name=name):
                metadata = upload_book.load_metadata(fixtures / name)
                self.assertTrue(metadata["title"])
                self.assertNotIn("candidate", metadata)
                upload_book.create_collections(
                    metadata["title"], metadata["description"], metadata["tags"],
                    metadata["level"], "",
                )
                body = self.request.call_args.kwargs["json"]
                self.assertEqual(body["status"], "private")
                self.assertNotIn("candidate", body)

    def test_unsafe_settings_stop_all_write_paths(self):
        cases = [
            (upload_book.create_collections, ("Test", "", [], "Beginner 1", "")),
            (upload_book.upload_cover, ("cover.jpg", 42)),
            (upload_book.upload_lessons, (42, None, [], [])),
            (upload_podcast_cmd.create_collections, ("Test", "", [], "Beginner 1", "")),
            (upload_podcast.processing_without_transcript, ("sample.mp3", 42)),
            (upload_eligradedreaders.upload, ("sample",)),
            (youtube_playlist_upload.uploading, ("sample.mp3", 42)),
            (update_lesson.update_metadata, (42, [], 1)),
            (generate_timestamp.generate_timestamp, (7,)),
            (generate_timestamp.generate_timestamp_for_course, (42,)),
        ]
        for status in ("shared", "public", "", "PRIVATE", " private "):
            os.environ["status"] = status
            for func, args in cases:
                with self.subTest(status=status, func=func):
                    reason = "rights clearance and human approval" if status == "shared" else "Invalid"
                    with self.assertRaisesRegex(ValueError, reason):
                        func(*args)
                    self.request.assert_not_called()

    def test_public_duplicate_blocks_book_and_eli_before_course_creation(self):
        title = "The Lost Pearl"
        duplicate = {"type": "collection", "id": 21, "title": title, "status": "shared"}
        self.request.return_value = reply(results=[duplicate], next=None, previous=None)
        with TemporaryDirectory() as temp:
            reader = Path(temp)
            (reader / f"{reader.name}.json").write_text(
                '{"title":"The Lost Pearl","detail":"Test","level":"Beginner 1"}'
            )
            (reader / "chapter.mp3").write_bytes(b"audio")
            for create, args in (
                (upload_book.create_collections, (title, "", [], "Beginner 1", "")),
                (upload_eligradedreaders.upload, (reader,)),
            ):
                with self.subTest(create=create):
                    self.request.reset_mock()
                    with self.assertRaisesRegex(ValueError, "/library/course/21"):
                        create(*args)
                    self.request.assert_called_once()
                    search = self.request.call_args.kwargs
                    self.assertEqual(search["method"].lower(), "get")
                    self.assertEqual(search["url"], "https://www.lingq.com/api/v3/en/search/")
                    self.assertEqual(search["params"]["q"], title)
                    self.assertEqual(search["params"]["type"], "collection")

    def test_book_title_override_preserves_original_and_repeated_search_titles(self):
        with TemporaryDirectory() as temp:
            root = Path(temp)
            (root / "metadata.json").write_text('{"title":"Original Story"}')
            (root / "story.epub").touch()
            (root / "chapter.mp3").write_bytes(b"audio")
            argv = ["book", temp, "--title", "Private Label",
                    "--search-title", "First Alias", "--search-title", "Second Alias"]
            chapter = Mock(content="<p>Sample text</p>")
            chapter.get_name.return_value = "sample.xhtml"
            book = Mock()
            book.get_items_of_type.return_value = [chapter]
            for title in ("Original Story", "First Alias", "Second Alias", "Private Label"):
                def search(*, method, params, match=title, **kwargs):
                    self.assertEqual(method.lower(), "get")
                    rows = []
                    if params["type"] == "collection" and params["q"] == match:
                        rows.append({
                            "type": "collection", "id": 21, "title": match, "status": "shared"
                        })
                    return reply(results=rows, next=None, previous=None)

                self.request.side_effect = search
                with self.subTest(title=title), patch("sys.argv", argv), \
                        patch.object(upload_book.epub, "read_epub", return_value=book):
                    with self.assertLogs(upload_book.logger, "ERROR") as logs, \
                            self.assertRaises(SystemExit) as stopped:
                        upload_book.main()
                    self.assertEqual(stopped.exception.code, 1)
                    self.assertIn("/library/course/21", logs.output[-1])

    def test_reader_preflight_passes_catalog_identity_and_bare_title(self):
        with TemporaryDirectory() as temp:
            root = Path(temp) / "rain-at-sea-pat-lane"
            root.mkdir()
            (root / "metadata.json").write_text(
                '{"title":"Rain at Sea - Pat Lane","source":"English-e-reader","author":"Pat Lane"}'
            )
            (root / "story.epub").touch()
            (root / "chapter.mp3").write_bytes(b"audio")
            chapter = Mock(content="<p>Sample text</p>")
            chapter.get_name.return_value = "sample.xhtml"
            book = Mock()
            book.get_items_of_type.return_value = [chapter]
            with patch("sys.argv", ["book", str(root), "--title", "Custom label"]), \
                    patch.object(upload_book.epub, "read_epub", return_value=book), \
                    patch("lingq_catalog.require_no_public_duplicate", side_effect=ValueError) as preflight, \
                    self.assertLogs(upload_book.logger, "ERROR"), self.assertRaises(SystemExit):
                upload_book.main()
            self.request.assert_not_called()
            self.assertIn("Rain at Sea", preflight.call_args.kwargs["aliases"])
            self.assertEqual(
                preflight.call_args.kwargs["source_url"],
                "https://english-e-reader.net/book/rain-at-sea-pat-lane",
            )

    def test_book_defaults_to_private_through_metadata_updates(self):
        def respond(**request):
            if request["url"].endswith("/search/"):
                return reply(results=[], next=None, previous=None)
            return self.request.return_value

        self.request.side_effect = respond
        chapter = Mock(content="<p>Sample text</p>")
        chapter.get_name.return_value = "sample.xhtml"
        book = Mock()
        book.get_items_of_type.return_value = [chapter]
        collection = upload_book.create_collections("Sample", "", [], "Beginner 1", "")
        calls = [call.kwargs for call in self.request.call_args_list]
        self.assertEqual({c["params"]["type"] for c in calls[:-1]}, {"collection", "content"})
        self.assertEqual(calls[-1]["method"].lower(), "post")
        with patch("builtins.open", return_value=io.BytesIO(b"sample")):
            upload_book.upload_lessons(collection, book, ["sample.mp3"], [])
        update_lesson.update_metadata(collection, ["fiction"], 1)

        bodies = [
            call.kwargs["json"]
            for call in self.request.call_args_list
            if call.kwargs["method"].lower() == "post"
        ]
        self.assertEqual([body.get("status") for body in bodies], ["private", "private", None, None])
        self.assertEqual(bodies[2], {"ids": [7], "add_shelves": ["books"], "add_tags": ["fiction"]})
        self.assertEqual(bodies[3], {"ids": [7], "level": 1})

    @patch("lingq_catalog.require_no_public_duplicate", return_value=None)
    def test_course_acknowledgement_must_confirm_private(self, _catalog):
        for create in (upload_book.create_collections, upload_podcast_cmd.create_collections):
            for status in ("shared", "unknown", "PRIVATE", "", None, False):
                with self.subTest(create=create, status=status):
                    self.request.reset_mock()
                    self.request.side_effect = [reply(id=42, status=status)]
                    with self.assertRaisesRegex(ValueError, "private"):
                        create("Example", "", [], "Beginner 1", "")
                    self.request.assert_called_once()
            for detail in (reply(id=42), reply(id=42, status="shared"),
                           reply(id=19, status="private")):
                self.request.reset_mock()
                self.request.side_effect = [reply(id=42), detail]
                with self.assertRaisesRegex(ValueError, "private"):
                    create("Example", "", [], "Beginner 1", "")
                self.assertEqual(self.request.call_count, 2)
                self.assertEqual(self.request.call_args.kwargs["method"].lower(), "get")
            self.request.side_effect = [reply(id=42), reply(id=42, status="private")]
            self.assertEqual(create("Example", "", [], "Beginner 1", ""), 42)

    def test_existing_book_destination_is_checked_before_cover_lesson_and_audio(self):
        private = reply(id=42, status="private")
        shared = reply(id=42, status="shared")
        self.request.side_effect = [shared]
        with self.assertRaisesRegex(ValueError, "private"):
            upload_book.upload_cover("does-not-exist.jpg", 42)
        self.assertEqual(self.request.call_args.kwargs["method"].lower(), "get")
        for replies, methods in (
            ([shared], ["get"]),
            ([private, reply(id=7, status="shared")], ["get", "post"]),
            ([private, reply(id=7), shared], ["get", "post", "get"]),
            ([private, reply(id=7), private, reply(), shared],
             ["get", "post", "get", "patch", "get"]),
        ):
            with self.subTest(methods=methods):
                self.request.reset_mock()
                self.request.side_effect = replies
                chapters = [("One", "one.mp3"), ("Two", "two.mp3")]
                with patch.object(upload_book, "prepare_lessons", return_value=chapters), \
                        patch("builtins.open", return_value=io.BytesIO(b"audio")), \
                        self.assertRaisesRegex(ValueError, "private"):
                    upload_book.upload_lessons(42, None, [], [])
                self.assertEqual(
                    [c.kwargs["method"].lower() for c in self.request.call_args_list], methods
                )

    @patch("lingq_catalog.require_no_public_duplicate", return_value=None)
    def test_shared_course_stops_next_podcast_chunk_or_eli_chapter(self, _catalog):
        private = reply(id=42, status="private")
        shared = reply(id=42, status="shared")
        with TemporaryDirectory() as temp, patch("builtins.print"):
            root = Path(temp)
            (root / f"{root.name}.json").write_text(
                '{"title":"Sample","detail":"Test","level":"Beginner 1"}'
            )
            for name in ("one.mp3", "two.mp3"):
                (root / name).write_bytes(b"audio")
            audio = MagicMock()
            audio.__len__.return_value = 600001
            for eli in (False, True):
                self.request.reset_mock()
                self.request.side_effect = ([private] if eli else []) + [
                    private, reply(id=7), shared,
                ]
                with self.assertRaisesRegex(ValueError, "private"):
                    if eli:
                        upload_eligradedreaders.upload(root)
                    else:
                        upload_podcast.processing_without_transcript("one.mp3", 42, audio=audio)
                methods = [c.kwargs["method"].lower() for c in self.request.call_args_list]
                self.assertEqual(methods, (["post"] if eli else []) + ["get", "post", "get"])

    @patch("lingq_catalog.require_no_public_duplicate", return_value=None)
    def test_private_multipart_imports(self, catalog):
        os.environ["status"] = "private"
        podcast = upload_podcast_cmd.create_collections("Test", "", [], "Beginner 1", "")
        catalog.assert_not_called()

        with TemporaryDirectory() as temp, patch("builtins.print"):
            root = Path(temp)
            episode = root / "episode.mp3"
            episode.write_bytes(b"audio")
            (root / "episode.en.srt").write_text("captions")
            # Only the freshly encoded chunk belongs in the podcast upload.
            (root / "episode-1.mp3").write_bytes(b"stale chunk")
            audio = MagicMock()
            audio.__len__.return_value = 1
            with patch.object(upload_podcast.AudioSegment, "from_mp3", return_value=audio):
                upload_podcast.processing_without_transcript(episode, podcast)
            audio.__getitem__.return_value.export.assert_called_once()

            book = root / "reader"
            book.mkdir()
            (book / "reader.json").write_text(
                '{"title":"Sample","detail":"Test","level":"Beginner 1"}'
            )
            (book / "chapter.mp3").write_bytes(b"book audio")
            sibling = root / "reader-old"
            sibling.mkdir()
            (sibling / "other.mp3").write_bytes(b"unrelated")
            upload_eligradedreaders.upload(book)
            catalog.assert_called_once()
            youtube_playlist_upload.uploading(episode, 42)

        requests = [call.kwargs for call in self.request.call_args_list]
        collections = [r["json"] for r in requests if r["url"].endswith("/collections/")]
        self.assertEqual([c["status"] for c in collections], ["private", "private"])
        imports = [dict(r["data"].fields) for r in requests if r["url"].endswith("/import/")]
        self.assertEqual(len(imports), 3)
        self.assertEqual([f["audio"][0] for f in imports], [
            "episode-0.mp3", "chapter.mp3", "episode.mp3",
        ])
        self.assertEqual(imports[0]["collection"], str(podcast))
        self.assertEqual(imports[2]["file"][0], "episode.en.srt")
        checks = [r for r in requests if r["method"].lower() == "get"]
        self.assertEqual(len(checks), 4)
        for check in checks:
            self.assertEqual(check["url"], "https://www.lingq.com/api/v3/en/collections/42/")
            self.assertEqual(check["headers"]["Authorization"], SETTINGS["APIKey"])
            self.assertFalse(check["allow_redirects"])
        for fields in imports:
            self.assertEqual(fields["status"], "private")
            self.assertEqual(fields["isHidden"], "true")

    def test_existing_destinations_require_an_explicit_positive_id(self):
        for module in (upload_podcast, youtube_playlist_upload):
            with patch("sys.argv", ["script", "sample"]), patch("sys.stderr", io.StringIO()):
                with self.assertRaises(SystemExit) as error:
                    module.main()
                self.assertEqual(error.exception.code, 2)

        for func in (upload_podcast.processing_without_transcript, youtube_playlist_upload.uploading):
            for course_id in (0, -1, None, True, "42"):
                with self.assertRaisesRegex(ValueError, "positive integer"):
                    func("sample.mp3", course_id)
            with patch.dict(os.environ, {"APIKey": ""}):
                with self.assertRaisesRegex(ValueError, "APIKey"):
                    func("sample.mp3", 42)
        self.request.assert_not_called()

    def test_existing_destinations_reject_unverified_visibility_before_writes(self):
        cases = [
            (200, {"id": 42, "status": "shared"}),
            (200, {"id": 42, "status": "unknown"}),
            (200, {"id": 42}),
            (200, {"id": 24, "status": "private"}),
            (200, {"id": 42.0, "status": "private"}),
            (200, None),
            (200, []),
            (302, {"id": 42, "status": "private"}),
            (403, {"id": 42, "status": "private"}),
        ]
        for func in (upload_podcast.processing_without_transcript, youtube_playlist_upload.uploading):
            for code, detail in cases:
                with self.subTest(func=func, code=code, detail=detail):
                    self.request.reset_mock()
                    self.request.return_value.status_code = code
                    self.request.return_value.json.return_value = detail
                    with self.assertRaisesRegex(ValueError, "target collection"):
                        func("sample.mp3", 42)
                    self.request.assert_called_once()
                    self.assertEqual(self.request.call_args.kwargs["method"].lower(), "get")


if __name__ == "__main__":
    unittest.main()
