# Chaos scenarios (WP15)

Bash scripts that break one dependency of the **local** Docker Compose stack at a time and assert the behaviour `docs/BACKEND.md` §4 promises. Above all: **audio keeps flowing** whatever else fails. They talk only to our stack. Nothing here calls LiveATC, Broadcastify, adsb.lol or any other third party; the adsb.lol outage uses a local fake.

```sh
make dev
docker compose -f infra/docker-compose.yml --profile observability up -d prometheus alertmanager grafana
CHAOS_REQUIRE_ALERTS=1 tools/chaos/all.sh                 # WP15 acceptance set
tools/chaos/redpanda-down.sh                              # one scenario
```

Requirements: Docker Compose, `curl`, `jq`. `network-delay.sh` also pulls `nicolaka/netshoot` to run `tc` inside the target's network namespace. Each script restores what it broke on exit, including Ctrl-C, writes `.chaos/<scenario>.log`, and exits non-zero on any failed assertion.

| Script | Fault | Assertions |
| --- | --- | --- |
| `receiver-drop.sh` (C2) | stop the `simulator` (edge disconnect) for 200 s | `feed_state{state="offline"}` within 60 s; **FeedOffline fires**; AudioStalled quiet; feed live again after reconnect; audio flows |
| `asr-down.sh` | stop the ASR services (`ASR_SERVICES`, auto-detected as `^asr`) | audio flows; **ASRWorkersDown** and **ASRBacklog fire**; AudioStalled quiet; lag drains after restart. Skips while no ASR service exists |
| `redpanda-down.sh` (C6) | stop `redpanda` for 150 s | audio flows the whole time; relay `/readyz` stays 200; **RedpandaDown fires**; AudioStalled quiet; ingest bus backlog drains after restart |
| `adsblol-outage.sh` (C7) | fusion pointed at a local fake that returns 500 (or hangs: `BLACKHOLE_MODE=timeout`) | breaker opens (`adsblol_breaker_state=2`); own-receiver positions keep flowing; **AdsbLolBreakerOpen fires**; breaker closes once the fake turns healthy |
| `postgres-down.sh` | pause `postgres` | audio flows; API `/readyz` not ready; new sessions fail cleanly; API ready again and new grants work after unpause |
| `redis-down.sh` | stop `redis` for 60 s | audio recovers within 60 s of Redis returning. A blip during the outage is logged: ingest leases live in Redis |
| `network-delay.sh` | `tc netem` 300 ms ±100 ms, 0.5% loss on `DELAY_TARGET` (default `simulator`, the receiver uplink) | audio flows; AudioStalled quiet; late frames reported |

"Audio flows" means the feed's media playlist advances in every 10 s slice of the window (a fresh anonymous grant, as a listener would have).

## Variables

| Variable | Default | Meaning |
| --- | --- | --- |
| `SQUELCH_API_URL` | `http://localhost:8080` | API |
| `PROM_URL` | `http://localhost:9090` | Prometheus (alert checks) |
| `CHAOS_REQUIRE_ALERTS` | `0` | `1` fails alert checks when Prometheus is down, instead of skipping them |
| `CHAOS_FEED` | dev seed SFO Tower | feed to watch |
| `INGEST_OPS`, `RELAY_OPS`, `API_OPS`, `FUSION_OPS` | `http://localhost:9111`…`9114` | ops ports (`/metrics`, `/readyz`) |
| `OUTAGE_SECONDS` | per script | fault duration |
| `ASR_SERVICES`, `RECEIVER_SERVICE`, `DELAY_TARGET` | auto, `simulator`, `simulator` | services to break |
| `DELAY`, `JITTER`, `LOSS` | `300ms`, `100ms`, `0.5%` | netem settings |

## Known gap found while writing these

ingest's `/readyz` includes Kafka. That is fine for Compose healthchecks, but if it becomes the Kubernetes readiness probe, a Redpanda outage removes ingest from the Service and **stops audio**. Use `/healthz` for ingest readiness in Kubernetes, or drop Kafka from its readiness set (see `docs/runbooks/redpanda-down.md`).
