import logging
import os

import requests
from dotenv import load_dotenv

from generate_timestamp import lesson_ids_for_course
from upload_history import checked_request
from upload_policy import upload_status

logger = logging.getLogger(__name__)

load_dotenv()
key = os.getenv("APIKey")
header = {"Authorization": key, "Content-Type": "application/json"}


def update_metadata(collection_id, tags, level, *, lesson_ids=None):
    upload_status()
    ids = lesson_ids_for_course(collection_id, lesson_ids)
    url = f"https://www.lingq.com/api/v3/en/collections/{collection_id}/lessons/"
    checked_request(
        requests.post,
        url,
        headers=header,
        json={"ids": ids, "add_shelves": ["books"], "add_tags": tags},
    )
    logger.info(f"Updated tags and shelves for {len(ids)} lessons")
    checked_request(requests.post, url, headers=header, json={"ids": ids, "level": level})
    logger.info(f"Updated level to {level} for {len(ids)} lessons")
