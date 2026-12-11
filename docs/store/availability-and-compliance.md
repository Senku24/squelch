# Availability, export compliance and content rights

## Markets

| Store setting | Value |
| --- | --- |
| App Store availability | United States, Canada, United Kingdom, India **only**. Untick every other territory |
| Play Console countries | United States, Canada, United Kingdom, India **only** |
| Pre-orders | No |
| Languages | English (US, UK, CA, IN). Hindi metadata is optional later |
| Price tiers | Per [subscriptions.md](subscriptions.md), set per storefront (not auto-converted) |

Editions follow the storefront (MARKETS_AND_LEGAL rule 4). The UK and India listings say plainly in the first lines of the description: "Live local air traffic audio is not available in the UK/India. You get live flight maps, detailed airport maps and Learn ATC, and you can listen to US airports." This avoids the "US only discovered after subscribing" complaints in the incumbent's UK reviews.

The CDN geo-restricts to US, CA, GB and IN (`infra/terraform/cdn.tf`), matching store availability.

## Export compliance (encryption)

- The app uses only standard encryption provided by the OS (HTTPS/TLS via URLSession/OkHttp, Keychain/Keystore). There is no proprietary cryptography. The HMAC URL tokens are server-side authentication.
- App Store Connect: "Does your app use encryption?" **Yes** → "Does it qualify for any exemptions in Category 5, Part 2?" **Yes: uses only standard encryption for authentication and HTTPS** → set `ITSAppUsesNonExemptEncryption = NO` in Info.plist. No year-end self-classification report is needed for exempt-only use. Re-check if end-to-end encryption or a custom crypto library is ever added.
- France distribution declaration: not applicable (not distributed in France).
- Play: there is no encryption form; the same facts apply.

## Content rights (App Store "Content Rights" / Play "App content")

- "Does your app contain, show, or access third-party content?" **Yes.** Air traffic radio received by our own receivers (the legal basis per market is in MARKETS_AND_LEGAL; counsel sign-off is on file for the US before launch), OpenStreetMap data (ODbL), adsb.lol data (ODbL), Bangers and Inter fonts (OFL). We have the rights to use it, and all attributions are in Settings → About.
- No third-party audio streams. No LiveATC.net or Broadcastify content.

## Other declarations

- **EU DSA trader status:** not distributed in the EU. If the store still asks, declare as a trader with the company contact details.
- **Government / news app:** no.
- **Health / financial features:** none.
- **Sign in with Apple:** offered wherever Google sign-in is offered (Guideline 4.8).
- **Kids:** not in the Kids category or Play Families (see [age-rating.md](age-rating.md)).
- **Account deletion web link (Play):** `https://<domain>/delete-account`.
