# adsb.lol outage

**Alerts:** `AdsbLolBreakerOpen` (warn, after 5 min), `AdsbLolBreakerOpenLong` (ticket, after 1 h), `FusionWriteErrors`.

**User impact (ACCEPTANCE C7):** the map shows aircraft from our own receivers only. Coverage thins away from our sites. Attribution may abstain more often, which means fewer highlights but never wrong ones. Audio is unaffected.

## Steps

1. Fusion dashboard: `adsblol_requests_total` by result. `http_429` means we hit the quota (`ADSBLOL_DAILY_BUDGET`, 7,200/day per key). `http_5xx` or `error` means an upstream outage.
2. The breaker opens for 30 s, then doubles up to 10 min, then half-opens to probe. **Do nothing** for an upstream outage; it closes by itself.
3. Quota: check that only one fusion instance holds the poller lock (`adsblol_poller_leader` sums to 1). Two leaders double the request rate. Lower the poll rate with `ADSBLOL_MIN_INTERVAL` or narrow `ADSBLOL_AREAS`.
4. **Never** switch to OpenSky, airplanes.live, adsb.fi or ADS-B Exchange as a fallback. Their terms are non-commercial (CLAUDE.md).
5. A long outage (more than 1 day): tell users in-app ("Map coverage reduced") via a flag, and consider adding receivers at busy airports.

Attribution remains "© adsb.lol contributors, ODbL" in About and on the map whatever the outage state.
