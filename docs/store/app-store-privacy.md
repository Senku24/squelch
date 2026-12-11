# App Store Connect: App Privacy

Based on [data-inventory.md](data-inventory.md).

## Data used to track you

**None.** No tracking as Apple defines it (no linking with third-party data for ads, no data brokers). Don't show the App Tracking Transparency prompt; don't link `AdSupport`.

## Data linked to you

| Apple category | Data type | Purposes (Apple terms) |
| --- | --- | --- |
| Contact Info | Email Address *(only with Sign in with Apple/Google)* | App Functionality |
| Identifiers | User ID (account / RevenueCat app user id) | App Functionality |
| Identifiers | Device ID (app-generated install UUID, not IDFA/IDFV) | App Functionality |
| Purchases | Purchase History | App Functionality |
| Usage Data | Product Interaction | Analytics, App Functionality (logbook) |
| User Content | Other User Content (clips metadata, alert settings, airport requests) | App Functionality |

## Data not linked to you

| Apple category | Data type | Purposes |
| --- | --- | --- |
| Location | Coarse Location *(sent rounded to ~1 km, not stored)* | App Functionality |
| Diagnostics | Performance Data (latency reports) | App Functionality, Analytics |
| Diagnostics | Crash Data *(App Store Connect / MetricKit only)* | App Functionality |

If the clients send unrounded coordinates, declare **Precise Location** (not linked, App Functionality) instead.

## Privacy manifest (`PrivacyInfo.xcprivacy`)

- `NSPrivacyTracking` = false; `NSPrivacyTrackingDomains` = empty.
- `NSPrivacyCollectedDataTypes`: mirror the tables above.
- Required-reason APIs: `UserDefaults` (CA92.1, app's own settings); `FileTimestamp` (C617.1, cache files); `SystemBootTime` (35F9.1, measuring elapsed time for audio sync); `DiskSpace` (E174.1, before downloading clips/lessons). Check third-party SDK manifests (RevenueCat, MapLibre) are bundled.

## Privacy policy URL and account deletion

- Privacy policy: `https://<domain>/privacy`, covering PIPEDA, UK GDPR and DPDP. It lists controller contact, grievance officer (India) and data protection contact (UK).
- In-app account deletion (Guideline 5.1.1(v)): Settings → Privacy → Delete account (`DELETE /v1/me`). The flow tells the user that store subscriptions are cancelled in the App Store and links to Manage Subscriptions.
- Data export: Settings → Privacy → Export my data (`POST /v1/me/export`).
