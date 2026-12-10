# Markets and legal rules

Four markets only: USA, Canada, UK, India. This file is the rulebook the code enforces. It is based on research, not legal advice; counsel must review each market before live audio launches there.

## What each market gets

| Market | Live local ATC audio | ADS-B map and follow | Airport maps | Learn ATC | Listen to US/Canada feeds | Pricing |
| --- | --- | --- | --- | --- | --- | --- |
| USA | Yes, own receivers | Yes | Yes | Yes | Yes | USD |
| Canada | Yes, after legal sign-off (`pending_legal` until then) | Yes | Yes | Yes | Yes | CAD |
| UK | No, until Ofcom authorises it through a partner | Yes, follow without audio | Top 20 airports | Yes, UK phraseology | Yes | GBP |
| India | No, until AAI and DoT WPC license it through a partner | Yes, follow without audio | Top 30 airports | Yes, Indian-English phraseology | Yes | INR |

No other country is in scope. Users elsewhere can install from the US store only if the store allows; do not localise for them.

## Legal basis (summary)

| Market | Rule | Effect on the product | Source |
| --- | --- | --- | --- |
| USA | 47 U.S.C. §605 bars divulging intercepted radio communications without the sender's authorisation; FCC applies it to FAA air-ground traffic for its licensees. Incumbents (LiveATC, Broadcastify, ATC) operate openly. | Go, with counsel sign-off on our model | https://uscode.house.gov/us/usc/119-136/t47/s605/ |
| Canada | Radiocommunication Act s.9(2) bars intercepting and divulging radiocommunication except as permitted by the originator. Listening is allowed. | Live audio after counsel sign-off; ask NAV CANADA for consent | https://laws-lois.justice.gc.ca/eng/acts/R-2/section-9.html |
| UK | Wireless Telegraphy Act: Ofcom says listening to services other than general broadcasts without authorisation is an offence (cited in the LiveATC FAQ). | No UK audio feeds | https://www.liveatc.net/faq/ |
| India | Indian Wireless Telegraphy Act 1933 and Telegraph Act; plane spotters were charged in Delhi in 2010 for recording ATC. | No Indian audio feeds | https://www.thehindu.com/news/national/Plane-spotters-booked-under-Telegraph-Act/article16816018.ece |

## Rules the code enforces

1. `feed.market` in (`UK`, `IN`) is impossible: a database CHECK constraint rejects it. Do not add a code path that creates such a feed.
2. Audio is served only when `feed.legal_status = 'live'`. Canada feeds are created `pending_legal`. Only an admin can change `legal_status`, and the change is audit-logged.
3. **Kill switch:** an admin can set any feed, facility or whole market to `disabled`. Effects: the API stops issuing stream and history URLs immediately; signed URLs expire within 5 minutes and the origin rejects `disabled` feeds on every playlist refresh, so playback stops within 60 s; the CDN cache for that feed is purged.
4. **Edition** (USA, Canada, UK, India) comes from the App Store / Play storefront country, with IP country as a tiebreaker. It changes the home screen, maps, lessons and prices shown. It never unlocks local audio in UK or India, because none exists.
5. UK and India users may listen to US and live Canadian feeds; this is ordinary access to an overseas stream, the same as listening to any US-hosted audio. Counsel should confirm.
6. The UK and India home screens show a plain notice: no live local ATC audio, and why.
7. **Privacy:** block lists (FAA LADD, owner requests, user deletion requests) are applied before positions are stored. Retention: audio 30 days, raw positions 30 days, then downsampled. Account deletion removes user rows and clips within 30 days.
8. **Content:** real radio may contain profanity. Age rating 12+. Banter events are filtered by the classifier for slurs and personal data before publishing.

## Licence applications to pursue

| Market | Body | Route |
| --- | --- | --- |
| Canada | NAV CANADA consent; counsel opinion on s.9 | Direct request |
| UK | Ofcom authorisation | With a partner: an airport, flying school or ATC training organisation |
| India | AAI and DoT Wireless Planning and Coordination wing | With a partner: an airport operator or DGCA-approved flying school |
