# Incident communication

**Severity**

| Sev | Meaning | Examples | Comms |
| --- | --- | --- | --- |
| SEV1 | Most users can't listen, or a legal or privacy breach | All audio down; blocked aircraft shown; UK/IN audio served; wrong high-severity push | Status page within 15 min, in-app banner, updates every 30 min, post-mortem within 5 days |
| SEV2 | A major feature is down or many feeds off air | Captions down for more than 30 min; a top-10 feed offline more than 30 min; pushes failing | Status page within 30 min, hourly updates |
| SEV3 | Degraded, workaround exists | adsb.lol outage (thin map); slow replays | Internal only; status page optional |

## Roles

- **Incident lead** (the on-call engineer who acked the page): owns decisions and the timeline.
- **Comms**: the product owner or delegate. Writes status page, in-app and social updates. Nobody else posts publicly.
- **Legal / privacy**: pulled in for any legal or privacy incident. They decide on regulator notification (UK GDPR breach notification within 72 h to the ICO; PIPEDA breach report to the OPC "as soon as feasible"; DPDP notification to the Data Protection Board and affected users).

## Channels

- `#squelch-incidents` (Alertmanager posts pages there). Open a thread per incident.
- Status page: `status.<domain>`. Components: Live audio, Captions & highlights, Map, Alerts, Accounts & purchases.
- In-app banner: `PUT /v1/admin/flags/incident_banner {"value": {"text": "...", "severity": "warn"}}`. Plain words, no blame, no ETA you can't keep.

## Templates

- **Investigating:** "Some live feeds are off air. We're looking into it. Other feeds work normally."
- **Captions degraded:** "Live audio is working. Transcripts are running late, and they'll catch up."
- **Map degraded:** "The map is showing fewer aircraft than usual because of an outage at a data provider. Live audio is not affected."
- **Resolved:** "Fixed at HH:MM UTC. Cause: <one sentence>. We're sorry for the disruption."

Never mention a private aircraft owner, a user, or a receiver host's location in public comms.

## High-severity event review slow (`HighSeverityReviewSlow`)

A Mayday-class event has waited more than 10 min for review. The reviewer on call must look now: confirm or reject in the review queue. Never auto-publish high-severity events to clear the queue.

## CDN egress over budget (`CDNEgressBudget`)

Check for a viral spike (an event on one feed) and confirm the CDN is collapsing requests (origin request rate flat). Cost levers in order: free tier stays on `d60` only, enforce the per-account concurrency limit, then bitrate. Never cut audio for paying users.

## After every SEV1/SEV2

Write a blameless post-mortem within 5 working days covering timeline, impact (feeds, users, minutes), root cause, what went well, and action items with owners. If the incident exposed a gap, add a chaos scenario (`tools/chaos`).
