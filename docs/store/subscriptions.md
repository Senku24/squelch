# Subscriptions and Guideline 3.1.2 disclosures

Products (`docs/BUSINESS_LOGIC.md` §7; prices are set in each store and served through RevenueCat offerings in local currency). **No weekly plan.** No lifetime plan at launch.

| Product id | Type | US | CA | UK | IN | Trial |
| --- | --- | --- | --- | --- | --- | --- |
| `squelch.annual` | Auto-renewable, 1 year | $49.99 | C$69.99 | £39.99 | ₹1,499 | 7 days (introductory offer, free) |
| `squelch.monthly` | Auto-renewable, 1 month | $6.99 | C$9.49 | £4.99 | ₹199 | 7 days |
| `squelch.flight_pass` | Non-renewing, 24 hours (consumable on Play / non-renewing subscription on iOS) | $1.99 | C$2.79 | £1.49 | ₹49 | none |
| `squelch.student_annual` | Auto-renewable, 1 year, 50% off via promo code after verification | — | — | — | — | — (not live at launch, OPEN_QUESTIONS #9) |

All auto-renewable products are in one subscription group, "Squelch Premium" (annual ranks above monthly).

## What the paywall shows (Guideline 3.1.2(a), Play subscription policy)

Every item below is on the paywall **before** the purchase button is tapped, with no scroll-trap. The store sheet then confirms the price again.

1. **Title and what you get:** "Squelch Premium: real-time North American ATC audio, live transcripts, follow with AutoSwitch, 30-day replay (annual), alerts, downloads, all Learn ATC lessons."
2. **Length and price, in the store's local currency:** "Annual: $49.99 per year (works out to $4.17 a month)", "Monthly: $6.99 per month", "Flight pass: $1.99 once, 24 hours, never renews". The annual per-month figure is smaller and secondary to the billed amount.
3. **Trial timeline (trial plans only):** "Today: everything unlocked · Day 5: we send a reminder · Day 7: $49.99 billed unless you cancel." The price is in the timeline.
4. **Renewal terms** (small but legible, above the CTA): "Free for 7 days, then $49.99 per year. Renews automatically until cancelled. Cancel at least 24 hours before the trial or period ends in Settings › Apple ID › Subscriptions (Google Play › Payments & subscriptions on Android) to avoid being charged. Payment is charged to your Apple ID (Google Play account) at confirmation of purchase, or when the trial ends."
5. **Links:** Terms of Use (EULA) and Privacy Policy, both working, also in the App Store description and metadata (App Store Connect "License Agreement" set to the standard EULA or our own).
6. **Restore Purchases**, always visible.
7. **Close (X)** always visible, top right, works at every step. "Keep listening free" link too. The app is usable free (CLAUDE.md paywall ethics).

The CTA names what happens: "Start my free week" (trial) or "Buy flight pass for $1.99". Never "Continue".

## Day-5 reminder

A local notification is scheduled at purchase, and a server push is sent from the entitlement webhook. Both are cancelled if the user cancels. If push delivery fails, see `docs/runbooks/push-provider-outage.md` §Trial reminders.

## Cancellation

Settings → Premium → "Manage in App Store" or "Manage in Google Play" opens the store page. No retention dark patterns, no countdowns, no exclamation marks (BUSINESS_LOGIC §6.7–6.8). At most one win-back offer, after cancellation completes.

## Review checklist

- [ ] All prices on the paywall come from StoreKit / Play Billing product details, never hard-coded.
- [ ] The paywall shows correctly in all four storefront currencies and at Dynamic Type XXL without truncating the terms.
- [ ] The trial-eligibility check hides "7 days free" for users who already used the trial (the RevenueCat eligibility API) and shows the plain price instead.
- [ ] The flight pass shows "Nothing renews" and no timeline.
- [ ] Sandbox purchase, restore, cancellation and expiry all tested (B8, B9).
- [ ] App description includes the subscription terms paragraph and links to Terms and Privacy.
