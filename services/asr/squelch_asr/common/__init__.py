"""Shared helpers for the Python workers (ASR worker, event worker).

Every module here imports its heavy third-party dependency lazily, so pure logic can be unit tested
without Kafka, Postgres, S3 or models installed.
"""
