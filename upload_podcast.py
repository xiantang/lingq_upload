import argparse
import io
import os
from pathlib import Path

import requests
from dotenv import load_dotenv
from pydub import AudioSegment
from requests_toolbelt.multipart.encoder import MultipartEncoder

from upload_policy import upload_status, verify_private_collection

load_dotenv()


def processing_without_transcript(mp3, collection_id):
    status = upload_status()
    key = os.getenv("APIKey")
    verify_private_collection(collection_id, key)
    audio = AudioSegment.from_mp3(mp3)
    chunk_length = 600 * 1000  # milliseconds
    for index, start in enumerate(range(0, len(audio), chunk_length)):
        title = f"{Path(mp3).stem}-{index}"
        with io.BytesIO() as chunk:
            audio[start : start + chunk_length].export(chunk, format="mp3")
            chunk.seek(0)
            body = MultipartEncoder([
                ("language", "en"),
                ("collection", str(collection_id)),
                ("status", status),
                ("isHidden", "true"),
                ("title", title.replace("-", " ")),
                ("save", "true"),
                ("audio", (f"{title}.mp3", chunk, "audio/mpeg")),
            ])
            response = requests.post(
                "https://www.lingq.com/api/v3/en/lessons/import/",
                data=body,
                headers={"Authorization": key, "Content-Type": body.content_type},
            )
            response.raise_for_status()
            print("Uploaded", title)


def main():
    parser = argparse.ArgumentParser(description="Add MP3s to a private LingQ course.")
    parser.add_argument("--collection-id", type=int, required=True)
    parser.add_argument("mp3", nargs="+", help="MP3 files to split and import in order.")
    args = parser.parse_args()
    for mp3 in args.mp3:
        processing_without_transcript(mp3, args.collection_id)


if __name__ == "__main__":
    main()
