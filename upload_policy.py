"""Visibility policy shared by all LingQ upload entry points."""

import os

import requests


def upload_status() -> str:
    """Fail before writing until clearance and human approval can be verified."""
    status = os.getenv("status", "private")
    if status == "shared":
        raise ValueError(
            "Shared uploads are disabled until rights clearance and human approval "
            "can be verified. Set status=private to upload privately."
        )
    if status != "private":
        raise ValueError("Invalid upload status. Set status=private or omit the setting.")
    return status


def verify_private_collection(collection_id: int, key: str) -> None:
    """Require an authenticated, matching course detail with explicit private visibility."""
    if type(collection_id) is not int or collection_id <= 0:
        raise ValueError("A positive integer collection ID is required.")
    if not key or not key.strip():
        raise ValueError("APIKey is required to verify the target collection.")
    response = requests.get(
        f"https://www.lingq.com/api/v3/en/collections/{collection_id}/",
        headers={"Authorization": key},
        timeout=30,
        allow_redirects=False,
    )
    if response.status_code != 200:
        raise ValueError(f"Cannot verify the target collection (HTTP {response.status_code}).")
    course = response.json()
    if (
        not isinstance(course, dict)
        or type(course.get("id")) is not int
        or course["id"] != collection_id
        or course.get("status") != "private"
    ):
        raise ValueError("The target collection could not be verified as private.")
