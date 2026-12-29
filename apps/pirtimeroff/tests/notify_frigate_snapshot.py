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
PAGEFIRE_MAX_PHOTO_BYTES = 5 * 1024 * 1024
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


def snapshot(frigate, camera, event_id, label):
    filters = {
        "camera": camera, "limit": 1, "has_snapshot": 1,
        "include_thumbnails": 0, "in_progress": 0, "sort": "date_desc",
    }
    if event_id:
        filters["event_id"] = event_id
    if label:
        filters["label"] = label
    events = request_json("Frigate events", f"{frigate}/api/events?{urlencode(filters)}")
    if events == []:
        target = f"{camera} ({label})" if label else camera
        raise RuntimeError(f"Frigate has no matching saved snapshot for {target}")
    if not isinstance(events, list) or len(events) != 1 or not isinstance(events[0], dict):
        raise RuntimeError("Frigate returned an unexpected event list")
    event = events[0]
    selected_id = event.get("id")
    if (event.get("camera") != camera or event.get("has_snapshot") is not True
            or (label and event.get("label") != label)
            or not isinstance(selected_id, str) or not re.fullmatch(r"[\w.-]{1,128}", selected_id, re.ASCII)
            or selected_id in {".", ".."} or (event_id and selected_id != event_id)):
        raise RuntimeError("Frigate returned an event that did not match the snapshot request")
    snapshot_url = f"{frigate}/api/events/{selected_id}/snapshot.jpg"
    photo, content_type = request("Frigate snapshot", snapshot_url, limit=MAX_PHOTO_BYTES)
    if content_type not in {"image/jpeg", "image/jpg"} or not photo.startswith(b"\xff\xd8\xff"):
        raise RuntimeError("Frigate snapshot was not a JPEG")
    return selected_id, snapshot_url, photo


def multipart(parts):
    boundary = uuid.uuid4().hex
    chunks = []
    for disposition, content_type, data in parts:
        headers = f"--{boundary}\r\nContent-Disposition: form-data; {disposition}\r\n"
        if content_type:
            headers += f"Content-Type: {content_type}\r\n"
        chunks.extend(((headers + "\r\n").encode("ascii"), data, b"\r\n"))
    chunks.append(f"--{boundary}--\r\n".encode("ascii"))
    return b"".join(chunks), f"multipart/form-data; boundary={boundary}"


def send_telegram(token, chat_id, caption, photo):
    body, content_type = multipart((
        ('name="chat_id"', None, chat_id.encode("ascii")),
        ('name="caption"', None, caption.encode("utf-8")),
        ('name="photo"; filename="pir.jpg"', "image/jpeg", photo),
    ))
    result = request_json(
        "Telegram", f"{TELEGRAM_URL}/bot{token}/sendPhoto",
        body=body, headers={"Content-Type": content_type},
    )
    if not isinstance(result, dict) or result.get("ok") is not True:
        raise RuntimeError("Telegram did not confirm the photo")
    message = result.get("result")
    if not isinstance(message, dict) or not message.get("photo") or not isinstance(message.get("message_id"), int):
        raise RuntimeError("Telegram did not return a photo message receipt")
    print(f"Telegram accepted the photo in message {message['message_id']}.")


def send_pagefire(url, key, camera, summary, frigate_event_id, photo):
    if len(photo) > PAGEFIRE_MAX_PHOTO_BYTES:
        raise RuntimeError("JPEG exceeds PageFire's 5 MiB attachment limit")
    incident_key = f"pir-snapshot-poc/{camera}"
    capture_id = uuid.uuid5(uuid.NAMESPACE_URL, f"{incident_key}/{frigate_event_id}")
    event_id = f"pir-snapshot-poc-{capture_id.hex}"
    event = {
        "event_id": event_id, "incident_key": incident_key,
        "event": "info", "severity": "low", "summary": summary,
        "details": f"Frigate event {frigate_event_id}",
    }
    body, content_type = multipart((
        ('name="event"', "application/json", json.dumps(event).encode("utf-8")),
        ('name="image"; filename="pir.jpg"', "image/jpeg", photo),
    ))
    result = request_json(
        "PageFire", url + "/api/v1/events", body=body,
        headers={"Authorization": f"Bearer {key}", "Content-Type": content_type},
    )
    if (not isinstance(result, dict) or result.get("event_id") != event_id
            or result.get("status") not in ("applied", "already_seen")):
        raise RuntimeError("PageFire did not confirm the event")
    print(f"PageFire event {event_id} returned {result['status']}.")
    return event_id


def main():
    parser = argparse.ArgumentParser(
        description=__doc__,
        epilog=("Set TELEGRAM_BOT_TOKEN, TELEGRAM_CHAT_ID, PAGEFIRE_URL and PAGEFIRE_INGESTION_KEY "
                "to send. FRIGATE_URL defaults to http://frigate:5000."),
    )
    parser.add_argument("camera", help="Frigate camera name for the PIR area")
    parser.add_argument("--label", help="Select snapshots with this Frigate object label, such as person")
    parser.add_argument("--event-id", help="Select a specific saved Frigate event")
    parser.add_argument("--dry-run", action="store_true", help="Fetch and check the JPEG without sending")
    args = parser.parse_args()
    if args.camera == "all" or not re.fullmatch(r"[A-Za-z0-9_-]{1,128}", args.camera):
        parser.error("provide one Frigate camera name")
    if args.label is not None and (args.label == "all" or not args.label.strip() or "," in args.label):
        parser.error("provide one Frigate object label")

    frigate = base_url("FRIGATE_URL", os.environ.get("FRIGATE_URL", "http://frigate:5000"))
    if not args.dry_run:
        token = required_env("TELEGRAM_BOT_TOKEN", r"[0-9]+:[A-Za-z0-9_-]+")
        chat_id = required_env("TELEGRAM_CHAT_ID", r"-?[0-9]+|@[A-Za-z0-9_]+")
        key = required_env("PAGEFIRE_INGESTION_KEY", r"[\x21-\x7e]+")
        pagefire = base_url("PAGEFIRE_URL", os.environ.get("PAGEFIRE_URL", ""))

    event_id, snapshot_url, photo = snapshot(frigate, args.camera, args.event_id, args.label)
    print(f"Frigate event {event_id} ({len(photo)} JPEG bytes)")
    if args.dry_run:
        print(snapshot_url)
        return 0

    summary = f"PIR snapshot POC · {args.camera}"
    if args.label:
        summary += f" · {args.label}"
    status = 0
    try:
        send_telegram(token, chat_id, summary, photo)
    except RuntimeError as error:
        print(error, file=sys.stderr)
        status = 1
    try:
        send_pagefire(pagefire, key, args.camera, summary, event_id, photo)
    except RuntimeError as error:
        print(error, file=sys.stderr)
        status = 1
    return status


if __name__ == "__main__":
    try:
        sys.exit(main())
    except RuntimeError as error:
        sys.exit(str(error))
