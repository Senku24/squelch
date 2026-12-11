#!/usr/bin/env python3
"""Generate the Grafana dashboards in grafana/dashboards/ from compact panel lists.

Edit this file, then run: python3 infra/observability/grafana/gen_dashboards.py
The JSON is committed so Grafana provisioning works without running anything.
"""
import json
import os

DS = {"type": "prometheus", "uid": "prometheus"}
OUT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "dashboards")


def ts(title, exprs, unit="short", thresholds=None, w=12, h=8, desc=""):
    """Time series panel. exprs: list of (expr, legend)."""
    p = {
        "type": "timeseries",
        "title": title,
        "description": desc,
        "datasource": DS,
        "fieldConfig": {"defaults": {"unit": unit, "custom": {"lineWidth": 1, "fillOpacity": 10}}, "overrides": []},
        "options": {"legend": {"displayMode": "table", "placement": "bottom", "calcs": ["lastNotNull", "max"]}, "tooltip": {"mode": "multi"}},
        "targets": [{"datasource": DS, "expr": e, "legendFormat": l, "refId": chr(65 + i)} for i, (e, l) in enumerate(exprs)],
        "_w": w,
        "_h": h,
    }
    if thresholds:
        p["fieldConfig"]["defaults"]["thresholds"] = {"mode": "absolute", "steps": [{"color": "green", "value": None}] + [
            {"color": c, "value": v} for v, c in thresholds]}
        p["fieldConfig"]["defaults"]["custom"]["thresholdsStyle"] = {"mode": "line"}
    return p


def stat(title, expr, unit="short", thresholds=None, w=6, h=4, desc=""):
    steps = [{"color": "green", "value": None}] + [{"color": c, "value": v} for v, c in (thresholds or [])]
    return {
        "type": "stat",
        "title": title,
        "description": desc,
        "datasource": DS,
        "fieldConfig": {"defaults": {"unit": unit, "thresholds": {"mode": "absolute", "steps": steps}}, "overrides": []},
        "options": {"reduceOptions": {"calcs": ["lastNotNull"]}, "colorMode": "background", "graphMode": "area"},
        "targets": [{"datasource": DS, "expr": expr, "refId": "A"}],
        "_w": w,
        "_h": h,
    }


def table(title, expr, w=24, h=8):
    return {
        "type": "table",
        "title": title,
        "datasource": DS,
        "targets": [{"datasource": DS, "expr": expr, "format": "table", "instant": True, "refId": "A"}],
        "_w": w,
        "_h": h,
    }


def row(title):
    return {"type": "row", "title": title, "collapsed": False, "panels": [], "_w": 24, "_h": 1}


def dashboard(uid, title, panels, tags, desc):
    x = y = rowh = 0
    pid = 1
    laid = []
    for p in panels:
        w, h = p.pop("_w"), p.pop("_h")
        if x + w > 24:
            x, y, rowh = 0, y + rowh, 0
        p["gridPos"] = {"x": x, "y": y, "w": w, "h": h}
        p["id"] = pid
        pid += 1
        laid.append(p)
        x += w
        rowh = max(rowh, h)
        if p["type"] == "row":
            x, y, rowh = 0, y + h, 0
    return {
        "uid": uid,
        "title": title,
        "description": desc,
        "tags": ["squelch"] + tags,
        "timezone": "utc",
        "schemaVersion": 39,
        "version": 1,
        "editable": False,
        "refresh": "30s",
        "time": {"from": "now-6h", "to": "now"},
        "templating": {"list": []},
        "annotations": {"list": []},
        "links": [{"type": "dashboards", "tags": ["squelch"], "asDropdown": True, "title": "Squelch"}],
        "panels": laid,
    }


FEED_VAR = {
    "name": "feed", "type": "query", "datasource": DS, "refresh": 2, "includeAll": True, "multi": True,
    "query": {"query": "label_values(feed_state, feed)", "refId": "feed"}, "current": {"text": "All", "value": "$__all"},
}

D = []

# 1. Overview: one screen per SLO.
D.append(dashboard("squelch-overview", "Squelch · Overview (SLOs)", [
    row("SLOs (docs/BACKEND.md §7)"),
    stat("Air-to-ear p50", "squelch:air_to_ear_seconds:p50_10m", "s", [(3, "red")]),
    stat("Air-to-ear p95", "squelch:air_to_ear_seconds:p95_10m", "s", [(4.5, "orange"), (6, "red")]),
    stat("Transcript p95", "squelch:transcript_latency_seconds:p95_5m", "s", [(1.5, "orange"), (3, "red")]),
    stat("API p95", "squelch:api_latency_seconds:p95_5m", "s", [(0.3, "red")]),
    stat("API success (1h)", "1 - squelch:api_errors:ratio_rate1h", "percentunit", None),
    stat("Feeds off air", "squelch:feeds_offline:count", "short", [(1, "red")]),
    stat("Feeds live", "squelch:feeds_live:count"),
    stat("Firing alerts", 'count(ALERTS{alertstate="firing"}) or vector(0)', "short", [(1, "orange")]),
    row("Trends"),
    ts("Air-to-ear (client reported)", [("squelch:air_to_ear_seconds:p50_10m", "p50"), ("squelch:air_to_ear_seconds:p95_10m", "p95")], "s", [(3, "orange"), (6, "red")]),
    ts("Transcript latency", [("squelch:transcript_latency_seconds:p50_5m", "p50"), ("squelch:transcript_latency_seconds:p95_5m", "p95")], "s", [(1.5, "orange"), (3, "red")]),
    ts("API error ratio", [("squelch:api_errors:ratio_rate5m", "5m"), ("squelch:api_errors:ratio_rate1h", "1h")], "percentunit", [(0.001, "red")]),
    ts("Listeners and WebSocket connections", [("sum(listeners_concurrent)", "listeners"), ("sum(ws_connections)", "ws connections")]),
    table("Firing alerts", 'ALERTS{alertstate="firing"}'),
], ["slo"], "Every BACKEND §7 SLO on one screen."))

# 2. Audio path.
audio = dashboard("squelch-audio", "Squelch · Audio path (edge → ingest → relay)", [
    row("Feeds"),
    table("Feed state", 'feed_state{feed=~"$feed"} == 1', 12, 8),
    ts("Last packet age", [('feed_last_packet_age_seconds{feed=~"$feed"}', "{{feed}}")], "s", [(20, "red")]),
    ts("Squelch duty", [('feed_squelch_duty_ratio{feed=~"$feed"}', "{{feed}}")], "percentunit", [(0.8, "red")]),
    ts("SNR", [('feed_snr_db{feed=~"$feed"}', "{{feed}}")], "dB"),
    row("Ingest"),
    ts("Edge sessions", [("ingest_edge_sessions", "connected"), ("sum by (result) (rate(ingest_edge_sessions_total[5m]))", "{{result}}/s")]),
    ts("Transmissions stored", [("sum by (source) (rate(ingest_transmissions_total[5m]))", "{{source}}")], "ops"),
    ts("Seq gap frames (live loss)", [('sum by (feed) (rate(ingest_seq_gap_frames_total{feed=~"$feed"}[5m]))', "{{feed}}")], "ops"),
    ts("Write latency / failures", [("histogram_quantile(0.95, sum by (le) (rate(ingest_write_seconds_bucket[5m])))", "p95 write"), ("rate(ingest_write_failures_total[5m])", "failures/s")], "s"),
    ts("Redpanda queue (captions pause when it grows)", [("ingest_bus_backlog_messages", "backlog"), ("rate(ingest_bus_dropped_total[5m])", "dropped/s")]),
    ts("Receiver clock offset", [("ingest_receiver_clock_offset_ms", "{{receiver}}")], "ms", [(500, "orange")]),
    row("Relay (LL-HLS origin)"),
    ts("Parts published", [('sum by (feed) (rate(relay_parts_published_total{codec="opus",feed=~"$feed"}[1m]))', "{{feed}}")], "ops", desc="2.5/s per feed when healthy (400 ms parts)."),
    ts("Upstream connected", [('relay_upstream_connected{feed=~"$feed"}', "{{feed}}")]),
    ts("Origin requests", [("squelch:relay_origin_requests:rate5m", "{{kind}} {{code}}")], "reqps"),
    ts("Blocking wait p95", [("histogram_quantile(0.95, sum by (le) (rate(relay_blocking_wait_seconds_bucket[5m])))", "p95")], "s"),
    ts("Late / silence / dropped frames", [('sum(rate(relay_late_frames_total[5m]))', "late"), ('sum(rate(relay_silence_frames_total[5m]))', "silence"), ('sum by (reason) (rate(relay_dropped_frames_total[5m]))', "dropped {{reason}}")], "ops"),
    ts("AAC encoder restarts / timeline skips", [("sum(increase(relay_aac_encoder_restarts_total[1h]))", "aac restarts/h"), ("sum(increase(relay_timeline_skips_total[1h]))", "skips/h")]),
    row("Edge daemons"),
    ts("Frames sent / pending", [("sum by (instance) (rate(squelch_edge_frames_sent_total[5m]))", "sent {{instance}}"), ("sum by (instance) (squelch_edge_frames_pending_total)", "pending {{instance}}")]),
    ts("Ring buffer / backfill", [("squelch_edge_ring_bytes", "ring {{instance}}"), ("rate(squelch_edge_backfill_bytes_total[5m])", "backfill B/s {{instance}}")], "bytes"),
], ["audio"], "Live audio path. Audio never waits on AI: nothing here depends on Redpanda or ASR.")
audio["templating"]["list"] = [FEED_VAR]
D.append(audio)

# 3. AI path.
D.append(dashboard("squelch-ai", "Squelch · AI path (ASR, attribution, events)", [
    ts("Transcript latency", [("squelch:transcript_latency_seconds:p50_5m", "p50"), ("squelch:transcript_latency_seconds:p95_5m", "p95")], "s", [(1.5, "orange"), (3, "red")]),
    ts("Consumer lag", [("squelch:consumer_lag_messages:max", "{{group}} / {{topic}}")], "short", [(20, "red")]),
    ts("Attribution abstains (no highlight)", [("squelch:attribution_null:ratio_rate1h", "null ratio")], "percentunit", [(0.6, "orange")], desc="Never show a wrong highlight: abstaining is the safe failure."),
    ts("Low-confidence highlights", [("squelch:attribution_low_score:ratio_rate1h", "score < 0.8")], "percentunit", [(0.3, "orange")]),
    ts("Attribution score distribution", [("histogram_quantile(0.5, sum by (le) (rate(attribution_score_bucket[1h])))", "median"), ("histogram_quantile(0.1, sum by (le) (rate(attribution_score_bucket[1h])))", "p10")]),
    ts("Event review decisions", [("sum by (decision) (rate(event_review_decisions_total[1h]))", "{{decision}}")], "ops"),
    ts("Review queue oldest (high severity)", [('event_review_queue_oldest_seconds{severity="high"}', "oldest")], "s", [(300, "orange"), (600, "red")]),
    ts("ASR workers up", [('up{job="asr"}', "{{instance}}")]),
], ["ai"], "Captions and highlights. These may degrade; audio may not."))

# 4. Fusion.
D.append(dashboard("squelch-fusion", "Squelch · ADS-B fusion and privacy", [
    stat("adsb.lol breaker", "adsblol_breaker_state", "short", [(1, "orange"), (2, "red")], desc="0 closed, 1 half-open, 2 open"),
    stat("Block list size", "blocklist_size"),
    stat("API block list age", "time() - positions_blocklist_last_refresh_timestamp_seconds", "s", [(300, "orange"), (600, "red")]),
    stat("Tracks", "fusion_tracks_active"),
    ts("Raw fixes in", [("sum by (source, result) (rate(fusion_positions_in_total[5m]))", "{{source}} {{result}}")], "ops"),
    ts("adsb.lol requests", [("sum by (result) (rate(adsblol_requests_total[5m]))", "{{result}}")], "reqps"),
    ts("adsb.lol aircraft", [("sum by (result) (rate(adsblol_positions_total[5m]))", "{{result}}")], "ops"),
    ts("Published / written", [("rate(fusion_positions_published_total[5m])", "published"), ("rate(fusion_positions_written_total[5m])", "written"), ("rate(fusion_write_errors_total[5m])", "write errors")], "ops"),
    ts("Tick time p95", [("histogram_quantile(0.95, sum by (le) (rate(fusion_tick_seconds_bucket[5m])))", "p95")], "s", [(0.5, "orange")]),
    ts("Block list reloads / LADD imports", [("sum by (result) (increase(blocklist_refresh_total[1h]))", "reload {{result}}"), ("sum by (result) (increase(ladd_import_total[1d]))", "LADD {{result}}")]),
    ts("Blocked aircraft purged", [("increase(blocked_positions_purged_total[1h])", "purged/h")]),
    ts("Fusion consumer lag", [('consumer_lag_messages{job="fusion"}', "{{group}} {{topic}}")]),
], ["fusion", "privacy"], "Map data: own receivers + adsb.lol (ODbL). Blocked aircraft never stored."))

# 5. API / WebSocket.
D.append(dashboard("squelch-api", "Squelch · API and WebSocket", [
    ts("Requests by route", [('sum by (route) (rate(http_requests_total{job="api"}[5m]))', "{{route}}")], "reqps"),
    ts("5xx by route", [('sum by (route, code) (rate(http_requests_total{job="api",code=~"5.."}[5m]))', "{{route}} {{code}}")], "reqps"),
    ts("p95 by route", [("squelch:api_latency_seconds:p95_5m_by_route", "{{route}}")], "s", [(0.3, "red")]),
    ts("Error budget burn (99.9%)", [("squelch:api_errors:ratio_rate1h / 0.001", "1h burn"), ("squelch:api_errors:ratio_rate6h / 0.001", "6h burn")], "short", [(6, "orange"), (14.4, "red")]),
    ts("WebSocket connections / subscriptions", [("sum(ws_connections)", "connections"), ("sum by (channel) (ws_subscriptions)", "subs {{channel}}")]),
    ts("WS messages sent", [("sum by (type) (rate(ws_messages_sent_total[5m]))", "{{type}}")], "ops"),
    ts("WS shedding (captions first, then positions)", [("squelch:ws_dropped:rate5m", "{{type}}"), ("rate(ws_slow_client_closes_total[5m])", "slow closes")], "ops"),
    ts("Rate limited", [("sum by (class) (rate(api_rate_limited_total[5m]))", "{{class}}")], "reqps"),
    ts("Sessions minted", [("sum by (kind) (rate(api_sessions_total[5m]))", "{{kind}}")], "ops"),
    ts("Positions buffer", [("positions_buffer_aircraft", "aircraft"), ("sum by (result) (rate(positions_ingested_total[5m]))", "ingested {{result}}")]),
    ts("API memory", [('process_resident_memory_bytes{job="api"}', "rss {{instance}}"), ('go_goroutines{job="api"}', "goroutines")], "bytes"),
], ["api"], "REST + WebSocket gateway."))

# 6. Push.
D.append(dashboard("squelch-push", "Squelch · Push notifications", [
    stat("Push failure ratio (10m)", "squelch:push_failure:ratio_rate10m", "percentunit", [(0.02, "orange"), (0.05, "red")]),
    stat("Notifier up", 'up{job="notifier"}', "short", None),
    ts("Pushes by result", [("sum by (result) (rate(push_sent_total[5m]))", "{{result}}")], "ops"),
    ts("Push requests lag", [('consumer_lag_messages{topic="push.requests"}', "{{group}}"), ('consumer_lag_messages{topic="events.confirmed"}', "events {{group}}")]),
    ts("Events confirmed / outbox", [("rate(outbox_sent_total[5m])", "outbox sent"), ("rate(outbox_publish_errors_total[5m])", "outbox errors")], "ops"),
], ["push"], "APNs + FCM direct. Ledger first, then send."))

# 7. Business / paywall.
D.append(dashboard("squelch-business", "Squelch · Business and paywall", [
    ts("Stream grants by rendition", [("squelch:stream_grants:rate5m", "{{rendition}}")], "ops", desc="rt = premium or home feed, d60 = free delayed."),
    ts("Replays by result", [("squelch:replays:rate1h", "{{result}}")], "ops", desc="replay_quota / tier_window results are paywall moments."),
    ts("Sessions by kind", [("sum by (kind) (rate(api_sessions_total[1h]))", "{{kind}}")], "ops"),
    ts("RevenueCat webhooks", [("squelch:revenuecat_webhooks:rate1h", "{{result}}")], "ops"),
    ts("Entitlement mismatches (reconcile)", [("increase(entitlement_mismatch_total[1d])", "per day")], "short", [(1, "orange")]),
    ts("Concurrent listeners", [("sum(listeners_concurrent)", "listeners")]),
    ts("CDN egress", [("sum(rate(cdn_egress_bytes_total[1h]))", "B/s")], "Bps"),
], ["business"], "Fair freemium: paywall moments, conversions and cost. No personal data."))

os.makedirs(OUT, exist_ok=True)
for d in D:
    name = d["uid"].replace("squelch-", "") + ".json"
    with open(os.path.join(OUT, name), "w") as f:
        json.dump(d, f, indent=2, sort_keys=True)
        f.write("\n")
print(f"wrote {len(D)} dashboards to {OUT}")
