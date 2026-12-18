import argparse
import io
import os
from pathlib import Path

from dotenv import load_dotenv
from pydub import AudioSegment
from requests_toolbelt.multipart.encoder import MultipartEncoder

from upload_history import post_create, upload_attempt
from upload_policy import UploadValidationError, upload_status, verify_private_collection

load_dotenv()


def read_episode(mp3):
    audio = AudioSegment.from_mp3(mp3)
    if not len(audio):
        raise UploadValidationError("The podcast contains no audio.")
    return audio


def processing_without_transcript(mp3, collection_id, *, attempt=None, audio=None):
    status = upload_status()
    key = os.getenv("APIKey")
    if audio is None:
        # Reject a bad target before decoding a potentially long recording.
        verify_private_collection(collection_id, key)
        audio = read_episode(mp3)
    chunk_length = 600 * 1000  # milliseconds
    for index, start in enumerate(range(0, len(audio), chunk_length)):
        title = f"{Path(mp3).stem}-{index}"
        with io.BytesIO() as chunk:
            audio[start : start + chunk_length].export(chunk, format="mp3")
            chunk.seek(0)
            if attempt is not None:
                attempt.chapter(index + 1)
                attempt.material(index + 1, "audio", content=chunk.getbuffer())
            body = MultipartEncoder([
                ("language", "en"),
                ("collection", str(collection_id)),
                ("status", status),
                ("isHidden", "true"),
                ("title", title.replace("-", " ")),
                ("save", "true"),
                ("audio", (f"{title}.mp3", chunk, "audio/mpeg")),
            ])
            # Visibility may have changed during decoding or a previous upload.
            verify_private_collection(collection_id, key)
            if attempt is not None:
                attempt.set_course(collection_id)
            post_create(
                "https://www.lingq.com/api/v3/en/lessons/import/",
                attempt=attempt, position=index + 1, includes_audio=True,
                data=body,
                headers={"Authorization": key, "Content-Type": body.content_type},
            )
            print("Uploaded", title)


def main():
    parser = argparse.ArgumentParser(description="Add MP3s to a private LingQ course.")
    parser.add_argument("--collection-id", type=int, required=True)
    parser.add_argument("mp3", nargs="+", help="MP3 files to split and import in order.")
    args = parser.parse_args()
    for mp3 in args.mp3:
        with upload_attempt(os.getenv("APIKey"), Path(mp3).stem, "Podcast") as attempt:
            processing_without_transcript(mp3, args.collection_id, attempt=attempt)


if __name__ == "__main__":
    main()
