"""Labelling export: CSV of clips + best transcripts for human correction.

    python -m squelch_asr.label_export --feed <uuid> --from 2026-12-09T00:00:00Z --to 2026-12-10T00:00:00Z \
        --out labels.csv [--presign 604800] [--limit 5000] [--only-low-confidence 0.85]

Columns: transmission_id, feed_id, start_ts, end_ts, duration_s, audio_uri, audio_url, model_version,
confidence, speaker_role, callsigns, transcript, corrected_text (empty), corrected_speaker_role (empty),
corrected_callsigns (empty), notes (empty). Labellers fill the corrected_* columns; the corrected file
feeds squelch_asr/finetune/prepare.py.

Privacy: only transcripts of our own receivers' audio; no user data. Audio past 30 days is gone
(retention), so export within the window. Blocked aircraft never appear: callsigns of blocked
aircraft are removed from the exported callsigns column.
"""

from __future__ import annotations

import argparse
import csv
import sys
from collections.abc import Iterable
from datetime import datetime
from typing import Any

from .common.timeutil import fmt_ts, parse_ts

COLUMNS = ["transmission_id", "feed_id", "start_ts", "end_ts", "duration_s", "audio_uri", "audio_url",
           "model_version", "confidence", "speaker_role", "callsigns", "transcript", "corrected_text",
           "corrected_speaker_role", "corrected_callsigns", "notes"]

EXPORT_SQL = """
SELECT t.id, t.feed_id::text, t.start_ts, t.end_ts, t.audio_uri,
       tr.model_version, tr.confidence, tr.speaker_role::text, tr.callsigns, tr.text
FROM transmission t
JOIN LATERAL (SELECT * FROM transcript x WHERE x.transmission_id = t.id
              ORDER BY x.model_rank DESC, x.created_at DESC LIMIT 1) tr ON true
WHERE t.feed_id = %(feed)s AND t.start_ts >= %(from)s AND t.start_ts < %(to)s AND t.end_ts IS NOT NULL
  AND t.audio_uri IS NOT NULL AND tr.confidence <= %(max_conf)s
ORDER BY t.start_ts
LIMIT %(limit)s
"""

BLOCKED_CALLSIGNS_SQL = """
SELECT DISTINCT p.callsign FROM aircraft_position p
JOIN blocked_aircraft b ON b.icao24 = p.icao24
WHERE p.callsign IS NOT NULL AND p.ts >= %(from)s AND p.ts < %(to)s
"""


def rows_to_records(rows: Iterable[tuple[Any, ...]], presign: Any = None,
                    blocked_callsigns: frozenset[str] = frozenset()) -> list[dict[str, Any]]:
    out = []
    for r in rows:
        tid, feed, start, end, uri, mv, conf, role, calls, text = r
        url = presign(uri) if presign and uri else ""
        out.append({
            "transmission_id": tid,
            "feed_id": feed,
            "start_ts": fmt_ts(start),
            "end_ts": fmt_ts(end),
            "duration_s": round((end - start).total_seconds(), 3),
            "audio_uri": uri,
            "audio_url": url,
            "model_version": mv,
            "confidence": round(float(conf), 3),
            "speaker_role": role,
            "callsigns": " ".join(c for c in (calls or []) if c not in blocked_callsigns),
            "transcript": text,
            "corrected_text": "",
            "corrected_speaker_role": "",
            "corrected_callsigns": "",
            "notes": "",
        })
    return out


def write_csv(records: list[dict[str, Any]], fh: Any) -> None:
    w = csv.DictWriter(fh, fieldnames=COLUMNS)
    w.writeheader()
    for rec in records:
        w.writerow(rec)


def _presigner(expires: int) -> Any:  # pragma: no cover - needs boto3
    import os

    import boto3

    from .common.s3 import parse_uri

    client = boto3.client("s3", endpoint_url=os.environ.get("S3_PUBLIC_ENDPOINT") or os.environ.get("S3_ENDPOINT"),
                          aws_access_key_id=os.environ.get("S3_ACCESS_KEY"),
                          aws_secret_access_key=os.environ.get("S3_SECRET_KEY"),
                          region_name=os.environ.get("S3_REGION", "us-east-1"))

    def sign(uri: str) -> str:
        bucket, key = parse_uri(uri)
        return client.generate_presigned_url("get_object", Params={"Bucket": bucket, "Key": key}, ExpiresIn=expires)

    return sign


def parse_args(argv: list[str]) -> argparse.Namespace:
    ap = argparse.ArgumentParser(prog="python -m squelch_asr.label_export", description=__doc__.split("\n")[0])
    ap.add_argument("--feed", required=True, help="feed id (uuid)")
    ap.add_argument("--from", dest="from_ts", required=True, type=parse_ts, help="ISO-8601 start (inclusive)")
    ap.add_argument("--to", dest="to_ts", required=True, type=parse_ts, help="ISO-8601 end (exclusive)")
    ap.add_argument("--out", required=True, help="output CSV path ('-' for stdout)")
    ap.add_argument("--limit", type=int, default=5000)
    ap.add_argument("--only-low-confidence", type=float, default=1.0, dest="max_conf",
                    help="export only transcripts with confidence <= this (default: all)")
    ap.add_argument("--presign", type=int, default=0,
                    help="add presigned audio URLs valid for N seconds (0 = s3:// URIs only)")
    ap.add_argument("--database-url", default=None)
    a = ap.parse_args(argv)
    if a.to_ts <= a.from_ts:
        ap.error("--to must be after --from")
    return a


def export(db: Any, feed: str, from_ts: datetime, to_ts: datetime, *, limit: int = 5000, max_conf: float = 1.0,
           presign: Any = None) -> list[dict[str, Any]]:
    params = {"feed": feed, "from": from_ts, "to": to_ts, "limit": limit, "max_conf": max_conf}
    rows = db.fetchall(EXPORT_SQL, params)
    blocked = frozenset(r[0] for r in db.fetchall(BLOCKED_CALLSIGNS_SQL, params) if r[0])
    return rows_to_records(rows, presign, blocked)


def main(argv: list[str] | None = None) -> int:  # pragma: no cover - CLI
    import os

    from .common.db import Database

    a = parse_args(argv if argv is not None else sys.argv[1:])
    url = a.database_url or os.environ.get("DATABASE_URL")
    if not url:
        print("DATABASE_URL is required", file=sys.stderr)
        return 2
    db = Database(url, max_size=2, application_name="squelch-label-export")
    try:
        recs = export(db, a.feed, a.from_ts, a.to_ts, limit=a.limit, max_conf=a.max_conf,
                      presign=_presigner(a.presign) if a.presign else None)
    finally:
        db.close()
    if a.out == "-":
        write_csv(recs, sys.stdout)
    else:
        with open(a.out, "w", newline="", encoding="utf-8") as fh:
            write_csv(recs, fh)
    print(f"exported {len(recs)} transmissions", file=sys.stderr)
    return 0


if __name__ == "__main__":  # pragma: no cover
    raise SystemExit(main())
