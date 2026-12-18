import json
import os
from pathlib import Path

from requests_toolbelt.multipart.encoder import MultipartEncoder

from upload_book import create_collections
from upload_history import post_create, upload_attempt, upload_media
from upload_policy import upload_status, verify_private_collection


def upload(name):
    upload_status()
    directory = Path(name)
    with open(directory / f"{directory.name}.json", "r") as file:
        data = json.load(file)

    chapters = sorted(directory.rglob("*.mp3"))
    if not chapters:
        raise ValueError("No MP3 chapters found in the selected reader directory.")
    for mp3 in chapters:
        with mp3.open("rb") as audio:
            if not audio.read(1):
                raise ValueError(f"Empty MP3 file: {mp3.name}")
    with upload_attempt(os.getenv("APIKey"), data["title"], "ELI", data.get("author")) as attempt:
        _upload_chapters(chapters, data, attempt)


def _upload_chapters(chapters, data, attempt):
    status = upload_status()
    key = os.getenv("APIKey")
    if attempt is not None:
        for position, mp3 in enumerate(chapters, 1):
            attempt.chapter(position)
            attempt.material(position, "audio", path=mp3)
    collection_id = create_collections(
        data["title"], data["detail"], [], data["level"], "https://www.eligradedreaders.com",
        attempt=attempt,
    )

    for position, mp3 in enumerate(chapters, 1):
        with upload_media(attempt, position, "audio", mp3) as audio:
            body = MultipartEncoder([
                ("language", "en"),
                ("collection", str(collection_id)),
                ("status", status),
                ("isHidden", "true"),
                ("title", mp3.name),
                ("save", "true"),
                ("audio", (mp3.name, audio, "audio/mpeg")),
            ])
            verify_private_collection(collection_id, key)
            post_create(
                "https://www.lingq.com/api/v3/en/lessons/import/",
                attempt=attempt, position=position, includes_audio=True,
                data=body,
                headers={"Authorization": key, "Content-Type": body.content_type},
            )
            print("Uploaded", mp3.name)


if __name__ == "__main__":
    upload("A Tale of Two Cities")
