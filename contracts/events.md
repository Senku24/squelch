# Internal event topics (Redpanda)

All payloads are JSON with `schema_version`. Headers carry `trace_id`. Consumers are at-least-once and must be idempotent. Each consumer group has a dead-letter topic `<topic>.dlq.<group>`.

| Topic | Key | Producer | Consumers | Payload |
| --- | --- | --- | --- | --- |
| `transmissions.closed` | feed_id | ingest | asr, api (ws) | `{transmission_id, feed_id, start_ts, end_ts, audio_uri, source}` |
| `transcripts.partial` | feed_id | asr | api (ws captions) | `{transmission_id, feed_id, words[], model_version, delayed?}` (one message per decoded segment, cumulative words) |
| `transcripts` | feed_id | asr | api, event worker, follow engine | `{transmission_id, feed_id, text, words[], speaker_role, speaker_label?, callsigns[], confidence, model_version, rank, delayed?}` |
| `attributions` | feed_id | asr | api (ws highlight), event worker | `{transmission_id, feed_id, icao24 \| null, score, margin, model_version}` (published twice per transmission: `<attr>/stream` after the streaming pass, `<attr>/final` after the final transcript; the latest wins) |
| `positions.raw` | icao24 | ingest (from edge adsb frames, `source:'own'`); fusion adsb.lol poller (`source:'adsblol'`, one leader) | fusion | `{icao24, ts, lat, lon, alt_ft, gs_kt, track_deg, vrate_fpm, squawk, callsign, on_ground, source, registration?, type_code?, category?}`; blocked aircraft are dropped before publishing |
| `positions.fused` | icao24 | fusion | api (ws), follow engine, event worker | `{icao24, ts, lat, lon, alt_ft, gs_kt, track_deg, vrate_fpm, squawk, callsign, on_ground, phase, category, type_code, source}` (at most 1 Hz per aircraft; blocked aircraft never published) |
| `follow.changes` | icao24 | follow engine (in api) | api (ws) | FollowState from OpenAPI |
| `events.candidate` | dedupe_key | event worker | event worker (LLM stage) | `{dedupe_key, type, severity, icao24, feed_id, transmission_ids[], detected_at}` |
| `events.confirmed` | event_id | outbox relay | notifier, api (home feed cache) | Event object (OpenAPI) |
| `feed.health` | feed_id | ingest | api (ws feed_status), alerting | `{feed_id, state, last_packet_at, squelch_duty, snr_db}` |
| `entitlement.changes` | user_id | outbox relay | api (token refresh hint), notifier (trial reminders) | `{user_id, product, status, expires_at, trial_ends_at, will_renew}` |
| `push.requests` | user_id | notifier fan-out, notifier trial-reminder scheduler | notifier senders | `{event_id, user_id, title, body, deep_link, kind?, severity?}`; `kind` is `event` (default; `event_id` = event.id) or `trial_reminder` (`event_id` = scheduled_push.id). Payloads never carry icao24, registration or owner identity |

Retention: 7 days for all topics except `positions.raw` (24 h). Partitions: 24 for feed-keyed topics, 48 for `positions.*`.

`delayed` (optional, `transcripts.partial` and `transcripts`): `true` when the ASR worker published more than `ASR_DELAYED_AFTER` (10 s) after the transmission ended, i.e. under ASR backlog (docs/BACKEND.md §4). The API may forward it so clients render captions as delayed.
