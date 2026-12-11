"""Object storage access for audio (s3://bucket/key URIs written by ingest) and lesson uploads."""

from __future__ import annotations

import logging
from pathlib import Path
from typing import Any, Protocol
from urllib.parse import urlparse

log = logging.getLogger("squelch.s3")


class ObjectStore(Protocol):
    def get(self, uri: str) -> bytes: ...

    def put(self, key: str, data: bytes, content_type: str) -> str: ...

    def exists(self, key: str) -> bool: ...


def parse_uri(uri: str) -> tuple[str, str]:
    """'s3://bucket/a/b.ogg' -> ('bucket', 'a/b.ogg')."""
    u = urlparse(uri)
    if u.scheme != "s3" or not u.netloc or not u.path.strip("/"):
        raise ValueError(f"not an s3 uri: {uri!r}")
    return u.netloc, u.path.lstrip("/")


class S3Store:
    def __init__(self, endpoint: str, bucket: str, access_key: str, secret_key: str, region: str = "us-east-1",
                 client: Any = None):
        self.bucket = bucket
        if client is None:
            import boto3  # lazy
            from botocore.config import Config

            client = boto3.client(
                "s3",
                endpoint_url=endpoint or None,
                aws_access_key_id=access_key or None,
                aws_secret_access_key=secret_key or None,
                region_name=region,
                config=Config(retries={"max_attempts": 3, "mode": "standard"}, connect_timeout=3, read_timeout=10,
                              s3={"addressing_style": "path"}),
            )
        self._c = client

    def get(self, uri: str) -> bytes:
        if uri.startswith("file://"):
            return Path(uri[len("file://"):]).read_bytes()
        bucket, key = parse_uri(uri)
        obj = self._c.get_object(Bucket=bucket, Key=key)
        return obj["Body"].read()

    def put(self, key: str, data: bytes, content_type: str) -> str:
        self._c.put_object(Bucket=self.bucket, Key=key, Body=data, ContentType=content_type)
        return f"s3://{self.bucket}/{key}"

    def exists(self, key: str) -> bool:
        try:
            self._c.head_object(Bucket=self.bucket, Key=key)
            return True
        except Exception:
            return False

    def healthy(self) -> bool:
        try:
            self._c.head_bucket(Bucket=self.bucket)
            return True
        except Exception:
            return False


class MemoryStore:
    """In-memory object store for tests."""

    def __init__(self, objects: dict[str, bytes] | None = None, bucket: str = "mem"):
        self.bucket = bucket
        self.objects: dict[str, bytes] = dict(objects or {})

    def get(self, uri: str) -> bytes:
        if uri not in self.objects:
            raise FileNotFoundError(uri)
        return self.objects[uri]

    def put(self, key: str, data: bytes, content_type: str) -> str:
        uri = f"s3://{self.bucket}/{key}"
        self.objects[uri] = data
        return uri

    def exists(self, key: str) -> bool:
        return f"s3://{self.bucket}/{key}" in self.objects
