import logging
import os

import requests
from dotenv import load_dotenv

from upload_history import _UploadError, checked_request, response_json
from upload_policy import UploadValidationError, upload_status

logger = logging.getLogger(__name__)

load_dotenv()
key = os.getenv("APIKey")
header = {"Authorization": key, "Content-Type": "application/json"}


def generate_timestamp(lesson_id, *, attempt=None):
    upload_status()
    if attempt is not None:
        attempt.timestamp(lesson_id, "uncertain")
    try:
        checked_request(
            requests.post,
            f"https://www.lingq.com/api/v3/en/lessons/{lesson_id}/genaudio/",
            json={},
            headers=header,
        )
    except _UploadError as error:
        if attempt is not None and error.code == "rejected":
            attempt.timestamp(lesson_id, "failed")
        raise
    if attempt is not None:
        attempt.timestamp(lesson_id, "requested")
    logger.debug(f"Requested timestamp generation for lesson {lesson_id}")


def lesson_ids_for_course(collection_id, lesson_ids=None):
    """Use confirmed create IDs. Standalone calls require a complete course list."""
    if lesson_ids is None:
        response = checked_request(
            requests.get,
            f"https://www.lingq.com/api/v3/en/collections/{collection_id}/lessons/",
            params={"page": 1, "page_size": 100, "sortBy": "pos"},
            headers=header,
            timeout=30,
        )
        data = response_json(response)
        results = data.get("results") if isinstance(data, dict) else None
        if (not isinstance(results, list) or data.get("next")
                or data.get("count", len(results)) != len(results)):
            raise UploadValidationError("LingQ returned an incomplete course lesson list.")
        lesson_ids = [item.get("id") if isinstance(item, dict) else None for item in results]
    if (
        not lesson_ids
        or any(type(value) is not int or value <= 0 for value in lesson_ids)
        or len(set(lesson_ids)) != len(lesson_ids)
    ):
        raise UploadValidationError("Expected a nonempty list of distinct LingQ lesson IDs.")
    return lesson_ids


def generate_timestamp_for_course(collection_id, *, lesson_ids=None, attempt=None):
    upload_status()
    ids = lesson_ids_for_course(collection_id, lesson_ids)
    logger.info(f"Generating timestamps for {len(ids)} lessons in collection {collection_id}")
    for lesson_id in ids:
        generate_timestamp(lesson_id, attempt=attempt)
    logger.info(f"Requested timestamp generation for all {len(ids)} lessons")
