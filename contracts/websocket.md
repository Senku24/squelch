# WebSocket contract: `wss://api.squelch.example/v1/ws`

Authenticate with `?token=<access_token>` or the `Authorization` header on upgrade. All messages are JSON objects with a `type` field. Server timestamps are ISO-8601 UTC with milliseconds. The server applies the caller's tier: free connections receive `positions` and `highlight` delayed by `free_delay_seconds` (60) unless the feed is their home feed, and no `caption` messages except `upgrade_required` once per subscription.

## Client → server

| type | Fields | Notes |
| --- | --- | --- |
| `subscribe` | `channel`: `feed` \| `bbox` \| `aircraft`; `feed_id` \| `bbox` [w,s,e,n] \| `icao24`; `since` (cursor, optional) | Up to 3 feed, 1 bbox and 1 aircraft subscription per connection |
| `unsubscribe` | `sub_id` | |
| `follow` | `icao24` | Starts AutoSwitch updates for this aircraft |
| `unfollow` | `icao24` | |
| `ping` | `t` | Server answers `pong` |
| `player_report` | `feed_id`, `latency_ms`, `rendition` | Client air-to-ear latency sample every 30 s (for SLO) |

## Server → client

| type | Fields |
| --- | --- |
| `subscribed` | `sub_id`, `channel`, `delay_seconds` |
| `caption` | `sub_id`, `transmission_id`, `feed_id`, `start_ts`, `words` [{`w`,`t0_ms`,`t1_ms`}], `final` (bool), `speaker_role`, `speaker_label` (e.g. "SFO Tower" or "UAL 2209"), `model_version` |
| `highlight` | `sub_id`, `transmission_id`, `feed_id`, `icao24` (nullable), `score`, `state`: `transmitting` \| `addressed` \| `ended` |
| `positions` | `sub_id`, `t`, `aircraft` [{`icao24`,`callsign`,`lat`,`lon`,`alt_ft`,`gs_kt`,`track_deg`,`on_ground`,`category`,`type_code`}] at 1 Hz |
| `feed_status` | `feed_id`, `state`: `live` \| `degraded` \| `offline`, `listeners`, `last_heard_at` |
| `follow` | `icao24`, `state`: `tuned` \| `gap` \| `landed` \| `lost`, `feed_id`, `reason`, `confidence`, `from_label`, `to_label`, `next_feed_id`, `eta_seconds` |
| `event` | `event` (Event object as in OpenAPI), for events at subscribed airports |
| `upgrade_required` | `feature`: `captions` \| `follow` \| `realtime`, `context` |
| `error` | `code`, `message` |
| `pong` | `t` |

## JSON Schemas

```json
{
  "$id": "caption",
  "type": "object",
  "required": ["type", "transmission_id", "feed_id", "start_ts", "words", "final"],
  "properties": {
    "type": { "const": "caption" },
    "sub_id": { "type": "string" },
    "transmission_id": { "type": "string" },
    "feed_id": { "type": "string", "format": "uuid" },
    "start_ts": { "type": "string", "format": "date-time" },
    "words": { "type": "array", "items": { "type": "object", "required": ["w", "t0_ms", "t1_ms"],
      "properties": { "w": { "type": "string" }, "t0_ms": { "type": "integer" }, "t1_ms": { "type": "integer" } } } },
    "final": { "type": "boolean" },
    "speaker_role": { "enum": ["atc", "pilot", "unknown"] },
    "speaker_label": { "type": "string" },
    "model_version": { "type": "string" }
  }
}
```

```json
{
  "$id": "highlight",
  "type": "object",
  "required": ["type", "transmission_id", "feed_id", "icao24", "score", "state"],
  "properties": {
    "type": { "const": "highlight" },
    "transmission_id": { "type": "string" },
    "feed_id": { "type": "string", "format": "uuid" },
    "icao24": { "type": ["string", "null"], "pattern": "^[0-9a-f]{6}$" },
    "score": { "type": "number", "minimum": 0, "maximum": 1 },
    "state": { "enum": ["transmitting", "addressed", "ended"] }
  }
}
```

```json
{
  "$id": "follow",
  "type": "object",
  "required": ["type", "icao24", "state"],
  "properties": {
    "type": { "const": "follow" },
    "icao24": { "type": "string" },
    "state": { "enum": ["tuned", "gap", "landed", "lost"] },
    "feed_id": { "type": ["string", "null"] },
    "reason": { "enum": ["handoff_heard", "predicted", "heard_elsewhere", null] },
    "confidence": { "type": "number" },
    "from_label": { "type": ["string", "null"] },
    "to_label": { "type": ["string", "null"] },
    "next_feed_id": { "type": ["string", "null"] },
    "eta_seconds": { "type": ["integer", "null"] }
  }
}
```

## Positions delivery (WP7)

- `bbox` subscriptions receive one `positions` message per second with every aircraft whose latest fused position lies inside [w,s,e,n]; `aircraft` subscriptions receive the same message shape with at most one aircraft. Aircraft not heard for 30 s are left out.
- Delay: premium connections get `delay_seconds = 0`. Free connections get `delay_seconds = 60` (the snapshot from 60 s ago), except when the bbox centre is within 30 nm of the airport of the caller's home feed, where they listen in real time (`docs/BUSINESS_LOGIC.md` §5: positions are delayed when listening is delayed). The tier is read from the database on every `subscribe`.
- Aircraft on the block list (`blocked_aircraft`, by icao24 or registration) are never sent, even if a message for one reaches the gateway.
- `bbox` must satisfy w < e, s < n, |lat| ≤ 90, |lon| ≤ 180 and span at most 5° on each axis.
- Error codes: `invalid_message`, `invalid_bbox`, `too_many_subscriptions`, `unknown_subscription`, `unsupported_channel`, `unauthorized`.

## Client behaviour

- Captions: render a balloon on the first `caption` with `final=false`; reveal words as audio playback reaches each `t0_ms` relative to `start_ts` (align with the player clock using the stream's program date time). Replace with the `final=true` words when they arrive.
- A `highlight` with `icao24=null` means "do not anchor to any aircraft".
- Reconnect with exponential backoff (1, 2, 4, 8, max 30 s) and resubscribe with `since` = last received message timestamp.
- Heartbeat: send `ping` every 20 s; reconnect if no `pong` in 10 s.
- Under load the server may stop sending `caption` and `positions` (shedding) before audio is affected; the client shows "Words catching up" and keeps audio playing.
