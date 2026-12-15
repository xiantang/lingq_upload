import json
import os
from pathlib import Path

import requests
from requests_toolbelt.multipart.encoder import MultipartEncoder

from upload_book import create_collections
from upload_policy import upload_status


def upload(name):
    status = upload_status()
    directory = Path(name)
    with open(directory / f"{directory.name}.json", "r") as file:
        data = json.load(file)

    collection_id = create_collections(
        data["title"], data["detail"], [], data["level"], "https://www.eligradedreaders.com"
    )

    for mp3 in sorted(directory.rglob("*.mp3")):
        with open(mp3, "rb") as audio:
            body = MultipartEncoder([
                ("language", "en"),
                ("collection", str(collection_id)),
                ("status", status),
                ("isHidden", "true"),
                ("title", mp3.name),
                ("save", "true"),
                ("audio", (mp3.name, audio, "audio/mpeg")),
            ])
            response = requests.post(
                "https://www.lingq.com/api/v3/en/lessons/import/",
                data=body,
                headers={"Authorization": os.getenv("APIKey"), "Content-Type": body.content_type},
            )
            response.raise_for_status()
            print("Uploaded", mp3.name)


if __name__ == "__main__":
    upload("A Tale of Two Cities")
