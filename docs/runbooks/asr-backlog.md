# ASR backlog, captions delayed, highlight quality

**Alerts:** `ASRBacklog` (consumer lag > ~10 s), `ASRWorkersDown`, `TranscriptLatencyHigh` (page: p95 > 3 s for 5 min), `HighlightAbstainingOften`, `HighlightLowConfidence`.

**User impact:** captions show "Words catching up" and arrive late. Highlights may be missing. **Audio is unaffected.** If audio is also affected, it is a different incident ([audio-latency.md](audio-latency.md)).

## Backlog

1. AI path dashboard: is lag growing on `transmissions.closed` for the `asr-*` groups? Are the workers up? Check GPU utilisation.
2. Scale out the streaming ASR deployment (HPA max, or by hand: `kubectl scale deploy/asr-streaming --replicas=N`). The workers prefer the newest transmissions and catch up on the backlog after.
3. If GPUs are unavailable (quota or zone issue), lower the load: set flag `asr_final_pass_enabled=false` (the larger correction model) so the streaming model has the GPUs.
4. Captions for free users are already delayed (OPEN_QUESTIONS #3), so prioritise the premium feeds.
5. Do not restart ingest or relay.

## Highlight quality

`HighlightAbstainingOften` usually means ADS-B is thin (see the Fusion dashboard: adsb.lol breaker open, a receiver down) or a callsign parser regression after a model rollout. `HighlightLowConfidence` means many highlights sit just above the threshold.

- A model rollout in the last 24 h: roll back the model version. Transcripts are versioned per `model_version`, and the API serves the best-ranked one.
- Not sure? Turn highlights off rather than show wrong ones: `PUT /v1/admin/flags/highlights_enabled {"value": false}`. **A wrong highlight is worse than none.**
- Sample 50 recent highlights in the review tool and record the precision in the ticket.
