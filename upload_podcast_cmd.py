import argparse
import os

import requests
from dotenv import load_dotenv

from upload_podcast import processing_without_transcript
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


def create_collections(title, description, tags, level, sourceURL):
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
    r = requests.post(
        url,
        json=body,
        headers=header,
    )
    return r.json()["id"]


if __name__ == "__main__":
    args = parser.parse_args()
    collectionID = create_collections(
        args.title, args.description, ["Podcast"], "Intermediate 2", ""
    )
    processing_without_transcript(args.mp3_path, collectionID)
