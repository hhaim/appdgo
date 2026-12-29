#!/usr/bin/env python3
"""Manually send a Frigate snapshot POC notification to Telegram and PageFire."""

import argparse
import http.client
import json
import os
import re
import sys
import uuid
from urllib.error import HTTPError
from urllib.parse import urlencode, urlsplit
from urllib.request import HTTPRedirectHandler, Request, build_opener

TELEGRAM_URL = "https://api.telegram.org"
MAX_PHOTO_BYTES = 10_000_000
MAX_JSON_BYTES = 256 * 1024


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def request(service, url, *, limit=MAX_JSON_BYTES, body=None, headers=None):
    try:
        with build_opener(NoRedirect()).open(
            Request(url, data=body, headers=headers or {}), timeout=20
        ) as response:
            data = response.read(limit + 1)
            content_type = response.headers.get_content_type()
    except HTTPError as error:
        error.close()
        raise RuntimeError(f"{service} returned HTTP {error.code}") from None
    except (OSError, ValueError, http.client.HTTPException):
        raise RuntimeError(f"{service} request failed before confirmation") from None
    if len(data) > limit:
        raise RuntimeError(f"{service} response exceeded {limit} bytes")
    return data, content_type


def request_json(service, url, **kwargs):
    data, _ = request(service, url, **kwargs)
    try:
        return json.loads(data)
    except (ValueError, RecursionError):
        raise RuntimeError(f"{service} returned invalid JSON") from None


def base_url(name, value):
    try:
        url = urlsplit(value)
        port = url.port
    except ValueError:
        url, port = None, None
    if (not url or url.scheme not in {"http", "https"} or not url.hostname
            or url.username is not None or "?" in value or "#" in value
            or port == 0 or re.search(r"[\s\x00-\x1f\x7f]", value)):
        raise RuntimeError(f"Set {name} to an HTTP(S) base URL without credentials, query or fragment")
    return value.rstrip("/")


def required_env(name, pattern):
    value = os.environ.get(name, "").strip()
    if not re.fullmatch(pattern, value):
        raise RuntimeError(f"Set {name} to a valid value")
    return value


def snapshot(frigate, camera, event_id):
    filters = {
        "camera": camera, "limit": 1, "has_snapshot": 1,
        "include_thumbnails": 0, "in_progress": 0, "sort": "date_desc",
    }
    if event_id:
        filters["event_id"] = event_id
    events = request_json("Frigate events", f"{frigate}/api/events?{urlencode(filters)}")
    if events == []:
        raise RuntimeError(f"Frigate has no matching saved snapshot for {camera}")
    if not isinstance(events, list) or len(events) != 1 or not isinstance(events[0], dict):
        raise RuntimeError("Frigate returned an unexpected event list")
    event = events[0]
    selected_id = event.get("id")
    if (event.get("camera") != camera or event.get("has_snapshot") is not True
            or not isinstance(selected_id, str) or not re.fullmatch(r"[\w.-]{1,128}", selected_id, re.ASCII)
            or selected_id in {".", ".."} or (event_id and selected_id != event_id)):
        raise RuntimeError("Frigate returned an event that did not match the snapshot request")
    path = f"/api/events/{selected_id}/snapshot.jpg"
    photo, content_type = request("Frigate snapshot", frigate + path, limit=MAX_PHOTO_BYTES)
    if content_type not in {"image/jpeg", "image/jpg"} or not photo.startswith(b"\xff\xd8\xff"):
        raise RuntimeError("Frigate snapshot was not a JPEG")
    return path, photo


def send_telegram(token, chat_id, caption, photo):
    boundary = uuid.uuid4().hex
    parts = (
        f'--{boundary}\r\nContent-Disposition: form-data; name="chat_id"\r\n\r\n{chat_id}\r\n'
        f'--{boundary}\r\nContent-Disposition: form-data; name="caption"\r\n\r\n{caption}\r\n'
        f'--{boundary}\r\nContent-Disposition: form-data; name="photo"; filename="pir.jpg"\r\n'
        "Content-Type: image/jpeg\r\n\r\n"
    ).encode("utf-8")
    result = request_json(
        "Telegram", f"{TELEGRAM_URL}/bot{token}/sendPhoto",
        body=parts + photo + f"\r\n--{boundary}--\r\n".encode("ascii"),
        headers={"Content-Type": f"multipart/form-data; boundary={boundary}"},
    )
    if not isinstance(result, dict) or result.get("ok") is not True:
        raise RuntimeError("Telegram did not confirm the photo")
    print("Telegram accepted the photo.")


def send_pagefire(url, key, camera, summary, snapshot_url):
    event_id = f"pir-snapshot-poc-{uuid.uuid4().hex}"
    event = {
        "event_id": event_id, "incident_key": f"pir-snapshot-poc/{camera}",
        "event": "info", "severity": "low", "summary": summary,
        "details": f"Frigate snapshot: {snapshot_url}",
    }
    result = request_json(
        "PageFire", url + "/api/v1/events", body=json.dumps(event).encode("utf-8"),
        headers={"Authorization": f"Bearer {key}", "Content-Type": "application/json"},
    )
    if (not isinstance(result, dict) or result.get("event_id") != event_id
            or result.get("status") not in ("applied", "already_seen")):
        raise RuntimeError("PageFire did not confirm the event")
    print(f"PageFire accepted the info event {event_id}.")


def main():
    parser = argparse.ArgumentParser(
        description=__doc__,
        epilog=("Set TELEGRAM_BOT_TOKEN, TELEGRAM_CHAT_ID, PAGEFIRE_URL and PAGEFIRE_INGESTION_KEY "
                "to send. FRIGATE_URL defaults to http://frigate:5000. Set FRIGATE_VIEW_URL "
                "if PageFire readers use a different Frigate base URL."),
    )
    parser.add_argument("camera", help="Frigate camera name for the PIR area")
    parser.add_argument("--event-id", help="Select a specific saved Frigate event")
    parser.add_argument("--dry-run", action="store_true", help="Fetch and check the JPEG without sending")
    args = parser.parse_args()
    if args.camera == "all" or not re.fullmatch(r"[A-Za-z0-9_-]{1,128}", args.camera):
        parser.error("provide one Frigate camera name")

    frigate = base_url("FRIGATE_URL", os.environ.get("FRIGATE_URL", "http://frigate:5000"))
    view_url = base_url("FRIGATE_VIEW_URL", os.environ.get("FRIGATE_VIEW_URL", frigate))
    if not args.dry_run:
        token = required_env("TELEGRAM_BOT_TOKEN", r"[0-9]+:[A-Za-z0-9_-]+")
        chat_id = required_env("TELEGRAM_CHAT_ID", r"-?[0-9]+|@[A-Za-z0-9_]+")
        key = required_env("PAGEFIRE_INGESTION_KEY", r"[\x21-\x7e]+")
        pagefire = base_url("PAGEFIRE_URL", os.environ.get("PAGEFIRE_URL", ""))

    path, photo = snapshot(frigate, args.camera, args.event_id)
    snapshot_url = view_url + path
    if args.dry_run:
        print(f"Frigate JPEG verified ({len(photo)} bytes)\n{snapshot_url}")
        return 0

    summary = f"PIR snapshot POC · {args.camera}"
    status = 0
    try:
        send_telegram(token, chat_id, summary, photo)
    except RuntimeError as error:
        print(error, file=sys.stderr)
        status = 1
    try:
        send_pagefire(pagefire, key, args.camera, summary, snapshot_url)
    except RuntimeError as error:
        print(error, file=sys.stderr)
        status = 1
    return status


if __name__ == "__main__":
    try:
        sys.exit(main())
    except RuntimeError as error:
        sys.exit(str(error))
