import argparse
import os

from dotenv import load_dotenv

from upload_history import post_create, upload_attempt
from upload_podcast import processing_without_transcript, read_episode
from upload_policy import upload_status

parser = argparse.ArgumentParser(description="A tool for uploading a podcast to LingQ.")
parser.add_argument("-p", "--mp3_path", required=True, help="Path to the MP3 file.")
parser.add_argument("-t", "--title", required=True, help="Title of the podcast.")
parser.add_argument(
    "-d", "--description", required=False, help="Description of the podcast."
)

load_dotenv()
key = os.getenv("APIKey")

level_mapping = {
    "Beginner 1": 1,
    "Beginner 2": 2,
    "Intermediate 1": 3,
    "Intermediate 2": 4,
    "Advanced 1": 5,
    "Advanced 2": 6,
}

header = {"Authorization": key, "Content-Type": "application/json"}


def create_collections(title, description, tags, level, sourceURL, *, attempt=None):
    status = upload_status()
    url = "https://www.lingq.com/api/v3/en/collections/"
    if description == None:
        description = ""

    tags.append("book")
    body = {
        "description": description,
        "hasPrice": False,
        "isFeatured": False,
        "sourceURLEnabled": False,
        "language": "en",
        "level": level_mapping.get(level, 1),
        "sellAll": False,
        "tags": tags,
        "title": title,
        "sourceURL": sourceURL,
        "status": status,
    }
    return post_create(
        url,
        attempt=attempt,
        course=True,
        json=body,
        headers=header,
    )


def main():
    args = parser.parse_args()
    upload_status()
    audio = read_episode(args.mp3_path)
    with upload_attempt(key, args.title, "Podcast") as attempt:
        collectionID = create_collections(
            args.title, args.description, ["Podcast"], "Intermediate 2", "", attempt=attempt
        )
        processing_without_transcript(args.mp3_path, collectionID, attempt=attempt, audio=audio)


if __name__ == "__main__":
    main()
