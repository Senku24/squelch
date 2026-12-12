from __future__ import annotations

import csv
import io
from datetime import timedelta

import pytest

from squelch_asr.common import topics
from squelch_asr.common.kafka import Message
from squelch_asr.finetune.prepare import read_corrected, split
from squelch_asr.label_export import COLUMNS, rows_to_records, write_csv
from squelch_asr.pipeline import PermanentError, job_from_message
from squelch_asr.worker import Runner

from . import harness


def setup(scenarios, extractor, name="normal_tower", **kw):
    sc = next(s for s in scenarios if s["_name"] == name)
    deps, repo, store, pub, jobs, clock = harness.build(sc, **kw)
    deps.extractor = extractor
    from squelch_asr.pipeline import Processor

    return Processor(deps), deps, repo, store, pub, jobs, clock


def test_job_from_message() -> None:
    v = {"schema_version": 1, "transmission_id": "a" * 32, "feed_id": "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b",
         "start_ts": "2026-12-09T16:34:12.120Z", "end_ts": "2026-12-09T16:34:14.900Z",
         "audio_uri": "s3://b/k.ogg", "source": "live"}
    job = job_from_message(Message("transmissions.closed", 0, 5, "f", v, {"trace_id": "t1"}))
    assert job.trace_id == "t1" and job.duration_s == pytest.approx(2.78)
    with pytest.raises(PermanentError):
        job_from_message(Message("transmissions.closed", 0, 6, "f", {**v, "source": "x"}))


def test_runner_happy_path_and_backlog(scenarios, extractor) -> None:
    proc, deps, repo, store, pub, jobs, clock = setup(scenarios, extractor)
    done = []
    r = Runner(proc, on_done=done.append)
    rec_old, rec_new = jobs[0], jobs[1]
    repo.records.extend([rec_old, rec_new])
    clock["t"] = rec_new.job.end_epoch + 40  # backlog: both older than the 30 s stream cut-off
    r.submit(rec_old.job)
    r.submit(rec_new.job)
    assert len(r.stream_q) == 0 and len(r.final_q) == 2
    assert r.final_once(0) and r.final_once(0)
    assert [j.transmission_id for j in done] == [rec_new.job.transmission_id, rec_old.job.transmission_id]
    finals = pub.on(topics.TRANSCRIPTS)
    assert all(m.value.get("delayed") is True for m in finals)  # captions marked delayed
    assert not pub.on(topics.TRANSCRIPTS_PARTIAL)
    assert r.inflight == 0


def test_runner_stream_then_final(scenarios, extractor) -> None:
    proc, deps, repo, store, pub, jobs, clock = setup(scenarios, extractor)
    r = Runner(proc)
    rec = jobs[0]
    repo.records.append(rec)
    clock["t"] = rec.job.end_epoch + 0.3
    r.submit(rec.job)
    assert len(r.stream_q) == 1
    assert r.stream_once(0)
    assert len(r.final_q) == 1 and pub.on(topics.TRANSCRIPTS_PARTIAL)
    assert r.final_once(0) and r.inflight == 0


def test_stream_failure_still_runs_final(scenarios, extractor) -> None:
    proc, deps, repo, store, pub, jobs, clock = setup(scenarios, extractor)
    rec = jobs[0]
    deps.stream_engine.fail_ids = {rec.job.transmission_id}
    repo.records.append(rec)
    clock["t"] = rec.job.end_epoch
    r = Runner(proc)
    r.submit(rec.job)
    r.stream_once(0)
    r.final_once(0)
    assert pub.on(topics.TRANSCRIPTS)


def test_retries_then_dead_letter(scenarios, extractor) -> None:
    proc, deps, repo, store, pub, jobs, clock = setup(scenarios, extractor, stream=False)
    store.fail = True
    dlq, done = [], []
    r = Runner(proc, max_attempts=3, retry_backoff_s=0, on_done=done.append,
               dead_letter=lambda job, reason: dlq.append(reason))
    rec = jobs[0]
    repo.records.append(rec)
    r.submit(rec.job)
    for _ in range(3):
        r.final_once(0)
    assert len(dlq) == 1 and "failed 3 times" in dlq[0] and len(done) == 1


def test_missing_audio_is_permanent(scenarios, extractor) -> None:
    proc, deps, repo, store, pub, jobs, clock = setup(scenarios, extractor, stream=False)
    rec = jobs[0]
    deps.objects.objects.clear()
    dlq = []
    r = Runner(proc, dead_letter=lambda job, reason: dlq.append(reason))
    r.submit(rec.job)
    r.final_once(0)
    assert dlq and "audio object missing" in dlq[0]


def test_reprocessing_is_idempotent(scenarios, extractor) -> None:
    proc, deps, repo, store, pub, jobs, clock = setup(scenarios, extractor)
    rec = jobs[1]
    repo.records.append(rec)
    proc.run_final(rec.job)
    n = len(store.transcripts)
    proc.run_final(rec.job)
    assert len(store.transcripts) == n  # same (transmission_id, model_version): first row kept


def test_label_export_csv() -> None:
    from datetime import UTC, datetime

    t0 = datetime(2026, 12, 9, 16, tzinfo=UTC)
    rows = [("a" * 32, "feed", t0, t0 + timedelta(seconds=2.5), "s3://b/k.ogg", "asr-final-2026.12", 0.91, "atc",
             ["UAL574", "N617XY"], "United 574, cleared to land.")]
    recs = rows_to_records(rows, presign=lambda u: "https://signed/" + u[5:], blocked_callsigns=frozenset({"N617XY"}))
    buf = io.StringIO()
    write_csv(recs, buf)
    out = list(csv.DictReader(io.StringIO(buf.getvalue())))
    assert list(out[0].keys()) == COLUMNS
    assert out[0]["callsigns"] == "UAL574" and out[0]["audio_url"] == "https://signed/b/k.ogg"
    assert out[0]["duration_s"] == "2.5" and out[0]["corrected_text"] == ""


def test_finetune_prepare(tmp_path) -> None:
    p = tmp_path / "labels.csv"
    with p.open("w", newline="") as fh:
        w = csv.DictWriter(fh, fieldnames=COLUMNS)
        w.writeheader()
        base = dict.fromkeys(COLUMNS, "")
        w.writerow({**base, "transmission_id": "t1", "feed_id": "f", "start_ts": "2026-12-09T16:00:00.000Z",
                    "audio_uri": "s3://b/1.ogg", "transcript": "United 574", "duration_s": "1.2"})
        w.writerow({**base, "transmission_id": "t2", "feed_id": "f", "start_ts": "2026-12-09T16:01:00.000Z",
                    "audio_uri": "s3://b/2.ogg", "transcript": "x", "corrected_text": "#skip"})
        w.writerow({**base, "transmission_id": "t3", "feed_id": "g", "start_ts": "2026-12-10T16:01:00.000Z",
                    "audio_uri": "s3://b/3.ogg", "transcript": "bad", "corrected_text": "Delta 1123",
                    "corrected_speaker_role": "PILOT", "corrected_callsigns": "dal1123"})
    ex, skipped = read_corrected(str(p))
    assert skipped == 1 and [e.text for e in ex] == ["United 574", "Delta 1123"]
    assert ex[1].speaker_role == "pilot" and ex[1].callsigns == ("DAL1123",)
    train, ev = split(ex, 0.5)
    assert len(train) + len(ev) == 2
