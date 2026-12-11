# Google Play: Data safety form

Based on [data-inventory.md](data-inventory.md).

**Overview answers**

| Question | Answer |
| --- | --- |
| Does your app collect or share any of the required user data types? | Yes |
| Is all user data collected by your app encrypted in transit? | Yes (TLS everywhere; LL-HLS over HTTPS) |
| Do you provide a way for users to request that their data is deleted? | Yes: in-app (Settings → Privacy → Delete account) and a web form at `https://<domain>/delete-account` (Play requires a web link) |
| Data shared with third parties? | **No** sharing as Play defines it. RevenueCat, Google and our cloud are service providers processing for us, which Play treats as not shared |

**Data types collected**

| Play category → type | Collected | Shared | Ephemeral? | Required/optional | Purposes |
| --- | --- | --- | --- | --- | --- |
| Location → Approximate location | Yes | No | **Yes** (processed only, not stored) | Optional | App functionality |
| Personal info → Email address | Yes | No | No | Optional (sign-in) | Account management |
| Personal info → User IDs | Yes | No | No | Required | App functionality, Account management |
| Financial info → Purchase history | Yes | No | No | Optional (only if purchasing) | App functionality |
| App activity → App interactions | Yes | No | No | Optional where consent needed | Analytics, App functionality |
| App activity → Other user-generated content (clips metadata, alert settings) | Yes | No | No | Optional | App functionality |
| App info and performance → Crash logs | Yes (Play Vitals) | No | No | Required | Analytics |
| App info and performance → Diagnostics (latency reports) | Yes | No | No | Required | App functionality |
| Device or other IDs → Device or other IDs (install UUID, FCM token) | Yes | No | No | Required | App functionality |

Not collected: precise location (if clients send unrounded coordinates, declare precise location, ephemeral), contacts, photos/videos, audio recordings (the app never records the user), files, calendar, health, messages, web history, installed apps.

**Permissions to declare and justify**

| Permission | Why |
| --- | --- |
| `ACCESS_COARSE_LOCATION` | Nearby covered airports. Asked with a plain pre-prompt; the app works without it (popular list) |
| `POST_NOTIFICATIONS` | Incident alerts and the day-5 trial reminder; optional |
| `FOREGROUND_SERVICE`, `FOREGROUND_SERVICE_MEDIA_PLAYBACK` | Background audio with media controls (B13). Play Console foreground-service declaration: "media playback of live radio the user started" |
| `INTERNET`, `ACCESS_NETWORK_STATE`, `WAKE_LOCK` | Streaming |

No `ACCESS_BACKGROUND_LOCATION`, no `RECORD_AUDIO`, no `QUERY_ALL_PACKAGES`, no AD_ID permission (declare "no advertising ID" in the Advertising ID form).
