import argparse
import os
import re
from pathlib import Path

import requests
from dotenv import load_dotenv
from requests_toolbelt.multipart.encoder import MultipartEncoder

from generate_timestamp import generate_timestamp
from upload_policy import upload_status, verify_private_collection

load_dotenv()


def num_sort(path):
    number = re.search(r"\d+", path.name)
    return (int(number.group()) if number else float("inf"), path.name)


def uploading(mp3, collection_id):
    status = upload_status()
    key = os.getenv("APIKey")
    verify_private_collection(collection_id, key)
    mp3 = Path(mp3)
    subtitle = mp3.with_suffix(".en.srt")
    title = mp3.stem.split("-")[0].replace("_", " ")
    with open(mp3, "rb") as audio, open(subtitle, "rb") as captions:
        body = MultipartEncoder([
            ("language", "en"),
            ("collection", str(collection_id)),
            ("status", status),
            ("isHidden", "true"),
            ("title", title),
            ("save", "true"),
            ("audio", (mp3.name, audio, "audio/mpeg")),
            ("file", (subtitle.name, captions, "text/srt")),
        ])
        response = requests.post(
            "https://www.lingq.com/api/v3/en/lessons/import/", data=body,
            headers={"Authorization": key, "Content-Type": body.content_type},
        )
        response.raise_for_status()
    generate_timestamp(response.json()["id"])


def main():
    parser = argparse.ArgumentParser(description="Import MP3/SRT pairs into a private LingQ course.")
    parser.add_argument("--collection-id", type=int, required=True)
    parser.add_argument("directory", type=Path, help="Folder containing MP3 and .en.srt files.")
    args = parser.parse_args()
    files = sorted(args.directory.glob("*.mp3"), key=num_sort)
    if not files:
        parser.error("No MP3 files in the selected directory.")
    for mp3 in files:
        uploading(mp3, args.collection_id)


if __name__ == "__main__":
    main()
