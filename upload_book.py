#!/usr/bin/env python
import argparse
import json
import logging
import os
import re
import sys
from collections import Counter
from contextlib import ExitStack
from glob import glob
from os.path import basename, splitext
from urllib.parse import urlsplit

import ebooklib
import requests
from bs4 import BeautifulSoup
from dotenv import load_dotenv
from ebooklib import epub
from requests_toolbelt.multipart.encoder import MultipartEncoder

import lingq_catalog
from generate_timestamp import generate_timestamp_for_course
from update_lesson import update_metadata
from upload_history import (
    checked_request, media_snapshot, post_create, safe_label, upload_attempt, upload_media,
)
from upload_policy import UploadValidationError, upload_status, verify_private_collection

# Configure logging
logging.basicConfig(
    level=logging.INFO,
    format='%(asctime)s - %(levelname)s - %(message)s',
    datefmt='%Y-%m-%d %H:%M:%S'
)
logger = logging.getLogger(__name__)

load_dotenv()
key = os.getenv("APIKey")
postAddress = os.getenv("postAddress") or "https://www.lingq.com/api/v3/en/lessons/"

parser = argparse.ArgumentParser(
    description="Upload audio books to LingQ from a structured directory.",
    epilog="Example: python3 upload_book.py downloads/my-book -v"
)

# Position argument (optional, mutually exclusive with -d)
parser.add_argument(
    "directory",
    nargs="?",
    help="Directory containing book files (EPUB, MP3s, metadata.json)"
)

# Named argument (mutually exclusive with position argument)
parser.add_argument(
    "-d", "--dir",
    dest="directory_named",
    help="Directory containing book files (alternative to positional argument)"
)

# Optional override parameters
parser.add_argument(
    "--title",
    help="Override title from metadata.json"
)

parser.add_argument(
    "--search-title",
    action="append",
    default=[],
    help="Also check this alternative book title in LingQ before upload (repeatable)",
)

parser.add_argument(
    "--level",
    choices=["Beginner 1", "Beginner 2", "Intermediate 1", "Intermediate 2", "Advanced 1", "Advanced 2"],
    help="Override level from metadata.json"
)

parser.add_argument(
    "--tags",
    help="Override tags from metadata.json (comma-separated)"
)

parser.add_argument(
    "-v", "--verbose",
    action="store_true",
    help="Enable verbose debug logging"
)

level_mapping = {
    "Beginner 1": 1,
    "Beginner 2": 2,
    "Intermediate 1": 3,
    "Intermediate 2": 4,
    "Advanced 1": 5,
    "Advanced 2": 6,
}


header = {"Authorization": key, "Content-Type": "application/json"}


def discover_book_files(directory):
    """
    Auto-discover book files in directory.
    
    Returns:
        dict with keys: 'epub', 'mp3s', 'cover', 'metadata'
        
    Raises:
        FileNotFoundError: if required files are missing
    """
    result = {
        'epub': None,
        'mp3s': [],
        'cover': None,
        'metadata': None
    }
    
    dirname = os.path.basename(directory)
    
    # 1. Find metadata.json (REQUIRED)
    metadata_path = os.path.join(directory, "metadata.json")
    if not os.path.exists(metadata_path):
        raise FileNotFoundError(
            f"metadata.json not found in {directory}. "
            f"This file is required for upload."
        )
    result['metadata'] = metadata_path
    logger.debug(f"Found metadata.json: {metadata_path}")
    
    # 2. Find EPUB file (REQUIRED)
    epub_files = glob(os.path.join(directory, "*.epub"))
    if not epub_files:
        raise FileNotFoundError(f"No EPUB file found in {directory}")
    if len(epub_files) > 1:
        logger.warning(f"Multiple EPUB files found, using first: {epub_files[0]}")
    result['epub'] = epub_files[0]
    logger.debug(f"Found EPUB: {os.path.basename(result['epub'])}")
    
    # 3. Find MP3 files (REQUIRED)
    # Priority 1: <dirname>_splitted subdirectory (from Go downloader auto-split)
    splitted_dir = os.path.join(directory, f"{dirname}_splitted")
    mp3_files = []
    if os.path.isdir(splitted_dir):
        mp3_files = sorted(glob(os.path.join(splitted_dir, "*.mp3")))
        if mp3_files:
            logger.info(f"Found MP3s in _splitted subdirectory: {len(mp3_files)} files")
    
    # Priority 2: Root directory (for manually prepared books or old format)
    if not mp3_files:
        mp3_files = sorted(glob(os.path.join(directory, "*.mp3")))
    
    if not mp3_files:
        raise FileNotFoundError(
            f"No MP3 files found in {directory} or {dirname}_splitted/. "
            f"If you have a single MP3 + CUE file, please split it first."
        )
    
    # Defensive check: Warn if CUE + large MP3 detected (catches manual downloads)
    # Note: The Go downloader should handle this automatically, but this catches edge cases
    cue_files = glob(os.path.join(directory, "*.cue"))
    if cue_files and len(mp3_files) == 1:
        size_mb = os.path.getsize(mp3_files[0]) / (1024 * 1024)
        if size_mb > 60:  # Threshold for unsplit audiobook (lowered from 70MB)
            mp3_name = os.path.basename(mp3_files[0])
            cue_name = os.path.basename(cue_files[0])
            logger.warning(
                f"WARNING: Detected CUE file '{cue_name}' with large MP3 '{mp3_name}' ({size_mb:.1f}MB). "
                f"This appears to be an unsplit audiobook. "
                f"Please split it using: m4b-tool split --audio-format mp3 --audio-bitrate 96k "
                f"--audio-channels 1 --audio-samplerate 22050 '{mp3_files[0]}' --use-filenames-chapters-file"
            )
            raise FileNotFoundError(
                f"Unsplit audiobook detected. Please split '{mp3_name}' using the command above."
            )
    
    result['mp3s'] = mp3_files
    logger.debug(f"Found {len(mp3_files)} MP3 chapter files")
    
    # 4. Find cover image (OPTIONAL)
    # Priority 1: Root directory
    for ext in ['jpg', 'jpeg', 'png']:
        cover_pattern = os.path.join(directory, f"cover.{ext}")
        cover_files = glob(cover_pattern)
        if cover_files:
            result['cover'] = cover_files[0]
            logger.debug(f"Found cover: {os.path.basename(result['cover'])}")
            break
    
    # Priority 2: _splitted subdirectory
    if not result['cover']:
        splitted_dir = os.path.join(directory, f"{dirname}_splitted")
        if os.path.isdir(splitted_dir):
            for ext in ['jpg', 'jpeg', 'png']:
                cover_pattern = os.path.join(splitted_dir, f"cover.{ext}")
                cover_files = glob(cover_pattern)
                if cover_files:
                    result['cover'] = cover_files[0]
                    logger.debug(f"Found cover in _splitted: {os.path.basename(result['cover'])}")
                    break
    
    # Priority 3: Extract from EPUB (handled later)
    if not result['cover']:
        logger.debug("No cover file found, will attempt EPUB extraction")
    
    return result


def book_source(data):
    """Prefer a plain display name, then recognize evidence in legacy metadata."""
    for field in ("source", "sourceURL", "source_url"):
        value = data.get(field)
        if not isinstance(value, str) or not value.strip() or not value.isprintable():
            continue
        label = value.strip()
        try:
            url = urlsplit(label)
        except ValueError:
            continue
        if url.scheme in ("http", "https") and url.hostname in (
            "english-e-reader.net", "www.english-e-reader.net",
        ):
            return "English-e-reader"
        if field == "source" and not url.scheme and not any(c in label for c in "/\\?#"):
            if label.casefold() in ("english-e-reader", "english-e-reader.net"):
                return "English-e-reader"
            if label.casefold() == "storybooks canada":
                return "Storybooks Canada"
            return label
    if str(data.get("title", "")).strip().casefold().endswith(" - english-e-reader"):
        return "English-e-reader"
    return None


def load_metadata(metadata_path, overrides=None):
    """
    Load and validate metadata.json.
    
    Args:
        metadata_path: Path to metadata.json
        overrides: Dict with optional 'title', 'level', 'tags' to override
        
    Returns:
        dict with keys: 'title', 'description', 'level', 'tags', 'author', 'source'
    """
    logger.info("Loading metadata from metadata.json")
    
    with open(metadata_path, 'r', encoding='utf-8') as f:
        data = json.load(f)
    
    # Extract fields with defaults
    metadata = {
        'title': data.get('title', ''),
        'description': data.get('description', ''),
        'level': data.get('level', ''),
        'tags': data.get('tags') or [],
        'author': data.get('author', ''),
        "source": book_source(data),
    }
    if not isinstance(metadata["title"], str) or not metadata["title"].strip():
        raise ValueError("metadata.json missing required field: 'title'")
    if metadata["source"] == "Storybooks Canada":
        url = data.get("sourceURL") or data.get("source_url")
        folder = basename(os.path.dirname(os.path.abspath(metadata_path)))
        if (lingq_catalog.storybook_slug(url) != folder
                or data.get("source_url", url) != url):
            raise ValueError("Storybooks Canada requires a matching English story URL and folder.")
        if not isinstance(metadata["description"], str) or not metadata["description"].strip():
            raise ValueError("Storybooks Canada requires an attribution description.")
        if overrides and overrides.get("title") and overrides["title"] != metadata["title"]:
            raise ValueError("Keep the original Storybooks Canada title.")
        metadata["catalog_url"] = url
    elif metadata["source"] == "English-e-reader":
        if "lesson_headings" in data:
            metadata["lesson_headings"] = data["lesson_headings"]
        # Legacy downloads use the book slug as the directory name.
        slug = basename(os.path.dirname(os.path.abspath(metadata_path)))
        metadata["catalog_url"] = (
            data.get("sourceURL") or data.get("source_url") or
            f"https://english-e-reader.net/book/{slug}"
        )
        # Older downloader metadata sometimes omits the provider suffix
        # and retains only "Book - Author". Always search the book itself.
        work, sep, author = metadata["title"].rpartition(" - ")
        if sep and work.strip() and author.strip() == metadata["author"]:
            metadata["work_title"] = work.strip()
    
    # Clean tags (remove HTML entities, limit to 9)
    cleaned_tags = []
    for tag in metadata['tags'][:9]:  # Max 9 (we add "book" later = 10 total)
        clean_tag = tag.replace("&nbsp;", "").replace("&amp;", "&").strip()
        if clean_tag:
            cleaned_tags.append(clean_tag)
    metadata['tags'] = cleaned_tags
    
    # Apply command-line overrides
    if overrides:
        if overrides.get('title'):
            metadata["original_title"] = metadata["title"]
            logger.info(f"Overriding title: {overrides['title']}")
            metadata['title'] = overrides['title']
        
        if overrides.get('level'):
            logger.info(f"Overriding level: {overrides['level']}")
            metadata['level'] = overrides['level']
        
        if overrides.get('tags'):
            # Parse comma-separated tags
            override_tags = [t.strip() for t in overrides['tags'].split(',') if t.strip()]
            logger.info(f"Overriding tags: {override_tags}")
            metadata['tags'] = override_tags[:9]
    
    logger.debug(f"Loaded metadata - Title: '{metadata['title']}', Level: '{metadata['level']}', Tags: {len(metadata['tags'])}")
    
    return metadata


def chapter_to_str(doc):
    soup = BeautifulSoup(doc.content, "html.parser")
    text = [para.get_text() for para in soup.find_all("p")]
    a = "\r\n\r\n".join(text)
    return a


def extract_cover_from_epub(book_obj, output_dir):
    """
    Extract cover image from EPUB object
    
    Args:
        book_obj: ebooklib EPUB object
        output_dir: Directory to save the cover image
        
    Returns:
        str: Path to extracted cover image, or None if not found
    """
    try:
        # Iterate through all image items in the EPUB
        for item in book_obj.get_items_of_type(ebooklib.ITEM_IMAGE):
            item_name = item.get_name().lower()
            
            # Look for images with 'cover' in the filename
            if 'cover' in item_name:
                # Determine file extension
                if item_name.endswith('.jpg') or item_name.endswith('.jpeg'):
                    ext = 'jpg'
                elif item_name.endswith('.png'):
                    ext = 'png'
                else:
                    ext = 'jpg'  # Default to jpg
                
                # Save the cover image
                cover_path = os.path.join(output_dir, f'cover.{ext}')
                with open(cover_path, 'wb') as f:
                    f.write(item.content)
                
                logger.info(f"Extracted cover from EPUB: {item.get_name()}")
                return cover_path
        
        # No cover found
        return None
        
    except Exception as e:
        logger.warning(f"Failed to extract cover from EPUB: {e}")
        return None


def create_collections(title, description, tags, level, sourceURL, *, attempt=None, aliases=(),
                       catalog_url=None):
    status = upload_status()
    lingq_catalog.require_no_public_duplicate(key, title, aliases=aliases, source_url=catalog_url)
    url = "https://www.lingq.com/api/v3/en/collections/"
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


def upload_cover(cover_path, collectonID, *, attempt=None):
    upload_status()
    verify_private_collection(collectonID, key)
    logger.info("Uploading cover image to collection")
    with upload_media(attempt, 0, "cover", cover_path) as cover:
        m = MultipartEncoder([("image", (basename(cover_path), cover, "image/jpg"))])
        checked_request(
            requests.patch,
            f"https://www.lingq.com/api/v3/en/collections/{collectonID}/",
            data=m,
            headers={"Authorization": key, "Content-Type": m.content_type},
            expected=(200, 204),
        )


_NUMBERS = {
    word: number
    for sequence in (
        "one two three four five six seven eight nine ten eleven twelve",
        "i ii iii iv v vi vii viii ix x xi xii",
    )
    for number, word in enumerate(sequence.split(), 1)
}


def _heading(doc):
    soup = BeautifulSoup(doc.content, "html.parser")
    tag = soup.find(re.compile("^h[1-6]$"))
    if tag:
        return safe_label(" ".join(tag.get_text(" ", strip=True).split()))
    # A paragraph may contain prose. Only accept standalone chapter markers.
    para = soup.find("p")
    if para:
        label = para.get_text(" ", strip=True)
        marker = re.fullmatch(r"chapter\s+(\w+)", label, re.I)
        if marker and (marker[1].isdecimal() or marker[1].casefold() in _NUMBERS):
            return safe_label(label)
    return None


def _label_parts(label):
    key = " ".join(re.findall(r"[^\W_]+", (label or "").casefold()))
    marker = re.match(r"(?:(chapter|ch|track|part) *)?(\d{1,6}|[a-z]+)\b", key)
    if marker:
        word = marker[2]
        number = int(word) if word.isdecimal() else _NUMBERS.get(word) if marker[1] else None
        if number is not None:
            return number, key[marker.end():].strip()
    return None, key


def _alignments(headings, lessons):
    """Compare visible labels only. Never change the actual upload order."""
    titles = [_label_parts(h) for h in headings]
    tracks = [_label_parts(splitext(basename(path))[0]) for _, path in lessons]
    title_counts, track_counts = Counter(titles), Counter(tracks)
    for position, (title, track) in enumerate(zip(titles, tracks), 1):
        chapter, left = title
        audio, right = track
        if (
            track == (None, "") or track_counts[track] > 1
            or (title != (None, "") and title_counts[title] > 1)
            or any(n is not None and n != position for n in (chapter, audio))
            or (left and right and left != right)
        ):
            yield "review"
        elif (left and left == right) or chapter == audio == position:
            yield "matched"
        else:
            yield "ordered"


def _record_book(attempt, headings, lessons, cover):
    if cover:
        attempt.material(0, "cover", path=cover[0])
    for position, alignment in enumerate(_alignments(headings, lessons), 1):
        text, audio = lessons[position - 1]
        attempt.chapter(position, headings[position - 1], alignment, timestamps=True)
        attempt.material(position, "audio", path=audio)
        attempt.material(position, "text", content=text.encode("utf-8"))


def prepare_lessons(book, audio_files, *, headings=None):
    """Validate all chapter/audio pairs before a course or upload attempt exists."""
    documents = list(book.get_items_of_type(ebooklib.ITEM_DOCUMENT))
    split = [doc for doc in documents if "split" in doc.get_name().lower()]
    if split:
        # Calibre may include short metadata pages in the split sequence.
        chapters = [
            doc for doc in split
            if len(BeautifulSoup(doc.get_content(), "html.parser").get_text().strip()) >= 200
        ]
    else:
        excluded = ("title", "copyright", "toc", "contents")
        chapters = [
            doc for doc in documents
            if not any(word in doc.get_name().lower() for word in excluded)
        ]
    if not chapters:
        raise ValueError("No valid chapters found in EPUB. The EPUB may be empty or corrupted.")
    if len(chapters) != len(audio_files):
        raise ValueError(
            f"Chapter count ({len(chapters)}) must match MP3 count ({len(audio_files)}). "
            "Please ensure you have the same number of text chapters and audio files."
        )

    prepared = []
    for idx, (doc, audiofile) in enumerate(zip(chapters, audio_files), 1):
        text = chapter_to_str(doc)
        if not text.strip():
            raise ValueError(f"Chapter {idx} contains no readable paragraph text.")
        if headings is not None:
            headings.append(_heading(doc))
        prepared.append((text, audiofile))
    return prepared


def upload_lessons(collectionID, book, listofmp3s, cover, *, attempt=None):
    """Upload a book to an existing collection."""
    upload_status()
    headings = [] if attempt is not None else None
    lessons = prepare_lessons(book, listofmp3s, headings=headings)
    if attempt is not None:
        _record_book(attempt, headings, lessons, cover)
    return _upload_prepared(collectionID, lessons, cover, attempt)


def _upload_prepared(collectionID, lessons, cover, attempt, *, titles=None):
    status = upload_status()
    lesson_ids = []
    logger.info(f"Starting upload of {len(lessons)} lessons")
    for idx, (text, audiofile) in enumerate(lessons, 1):
        mp3name = basename(audiofile)
        title = titles[idx - 1] if titles is not None else mp3name.split(".")[0]
        logger.info(f"Creating lesson {idx}/{len(lessons)}: {title}")
        body = {
            "title": title,
            "status": status,
            "collection": collectionID,
            "text": text,
        }
        h = {"Authorization": key, "Content-Type": "application/json"}
        # Use v3 API endpoint (v2 is obsolete for POST)
        lesson_endpoint = postAddress.replace("/v2/", "/v3/")
        verify_private_collection(collectionID, key)
        lesson_id = post_create(
            lesson_endpoint, attempt=attempt, position=idx, json=body, headers=h
        )
        if lesson_id in lesson_ids:
            raise UploadValidationError("LingQ returned the same ID for multiple chapters.")
        lesson_ids.append(lesson_id)
        
        logger.info(f"Uploading audio file: {basename(audiofile)}")
        with ExitStack() as files:
            audio = files.enter_context(upload_media(attempt, idx, "audio", audiofile))
            body = [("language", "en"), ("audio", (mp3name, audio, "audio/mpeg"))]
            if cover:
                image = files.enter_context(upload_media(attempt, 0, "cover", cover[0]))
                body.append(("image", (basename(cover[0]), image, "image/jpg")))

            m = MultipartEncoder(body)
            verify_private_collection(collectionID, key)
            if attempt is not None:
                attempt.audio(idx, "uncertain")
            checked_request(
                requests.patch,
                f"https://www.lingq.com/api/v3/en/lessons/{lesson_id}/",
                data=m,
                headers={"Authorization": key, "Content-Type": m.content_type},
                expected=(200, 204),
                timeout=(10, 300),
            )
            if attempt is not None:
                attempt.audio(idx, "confirmed")
    return lesson_ids


def main(argv=None, *, dashboard=None):
    args = parser.parse_args(argv)
    try:
        upload_status()
    except ValueError as error:
        parser.error(str(error))

    # Set log level based on verbose flag
    if args.verbose:
        logger.setLevel(logging.DEBUG)
    
    # Get directory (from positional or named argument)
    directory = args.directory or args.directory_named
    if not directory:
        parser.error("Directory is required. Usage: upload_book.py <directory> or upload_book.py -d <directory>")
    
    # Validate directory exists
    if not os.path.isdir(directory):
        logger.error(f"Directory not found: {directory}")
        sys.exit(1)
    
    directory = os.path.abspath(directory.rstrip('/'))
    logger.info(f"Processing directory: {directory}")
    
    try:
        # Step 1: Discover files
        logger.info("Discovering book files...")
        files = discover_book_files(directory)
        
        # Step 2: Load metadata
        overrides = {
            'title': args.title,
            'level': args.level,
            'tags': args.tags,
        }
        metadata = load_metadata(files['metadata'], overrides)
        
        # Step 3: Load EPUB
        logger.info(f"Reading EPUB: {os.path.basename(files['epub'])}")
        headings = [] if os.getenv("LINGQ_ANALYTICS_DB") else None
        epub_digest = None
        if headings is not None:
            with media_snapshot(files["epub"]) as (snapshot, epub_digest):
                book = epub.read_epub(snapshot)
        else:
            book = epub.read_epub(files["epub"])
        lessons = prepare_lessons(book, files["mp3s"], headings=headings)
        titles = None
        if metadata["source"] == "Storybooks Canada":
            if len(lessons) != 1:
                raise ValueError("A Storybooks Canada story must contain exactly one lesson.")
            titles = [metadata["title"]]
        elif dashboard is not None and "lesson_headings" in metadata:
            labels = metadata["lesson_headings"]
            if not isinstance(labels, list) or len(labels) != len(lessons) or any(
                not isinstance(label, str) or len(label) > 120
                or not label.isprintable() or label.strip() != label for label in labels
            ):
                raise ValueError("Invalid lesson headings in metadata.json.")
            titles = [label or f"Chapter {n}" for n, label in enumerate(labels, 1)]
        if not postAddress or not postAddress.strip():
            raise ValueError("Set postAddress to the LingQ lesson endpoint before uploading.")
        
        # Step 4: Handle cover
        cover_path = files['cover']
        if not cover_path:
            logger.info("No cover file found, attempting EPUB extraction")
            cover_path = extract_cover_from_epub(book, directory)
            if cover_path:
                logger.info(f"Extracted cover from EPUB: {os.path.basename(cover_path)}")
            else:
                logger.warning("No cover image available, will skip cover upload")
        
        # Convert to list for compatibility with existing code
        cover = [cover_path] if cover_path else []
        for path in files["mp3s"] + cover:
            with open(path, "rb") as media:
                if not media.read(1):
                    raise ValueError(f"Empty media file: {basename(path)}")
        
        # Step 5: Prepare variables for upload
        title = metadata['title']
        description = metadata['description']
        level = metadata['level']
        tags = metadata['tags']
        source = metadata["source"]
        source_url = "https://english-e-reader.net" if source == "English-e-reader" else ""
        if source == "Storybooks Canada":
            source_url = metadata["catalog_url"]

        def admit(attempt):
            if dashboard is not None:
                dashboard.reserve(attempt, metadata, epub_digest)
            attempt.material(0, "epub", path=files["epub"], digest=epub_digest)

        with upload_attempt(
            key, title, source, metadata["author"],
            admit=admit if dashboard is not None or headings is not None else None,
        ) as attempt:
            if attempt is not None:
                _record_book(attempt, headings, lessons, cover)
            logger.info(f"Creating collection: {title}")
            aliases = list(args.search_title)
            for field in ("original_title", "work_title"):
                if field in metadata:
                    aliases.append(metadata[field])
            collectionID = create_collections(
                title, description, tags, level, source_url, attempt=attempt, aliases=aliases,
                catalog_url=metadata.get("catalog_url"),
            )
            logger.info(f"Collection created (ID: {collectionID})")

            if cover:
                upload_cover(cover[0], collectionID, attempt=attempt)

            lesson_ids = _upload_prepared(collectionID, lessons, cover, attempt, titles=titles)
            logger.info("All lessons uploaded successfully")

            logger.info("Updating collection metadata")
            update_metadata(collectionID, tags, level_mapping.get(level, 1), lesson_ids=lesson_ids)

            logger.info("Generating timestamps for lessons")
            generate_timestamp_for_course(collectionID, lesson_ids=lesson_ids, attempt=attempt)
            if dashboard is not None:
                dashboard.verify(key)

        logger.info("Book upload completed successfully")
        
    except FileNotFoundError as e:
        if dashboard is not None:
            raise
        logger.error(f"File discovery failed: {e}")
        sys.exit(1)
    except ValueError as e:
        if dashboard is not None:
            raise
        logger.error(f"Upload validation failed: {e}")
        sys.exit(1)
    except Exception as e:
        logger.error(f"Upload failed: {e}")
        raise


if __name__ == "__main__":
    main()
