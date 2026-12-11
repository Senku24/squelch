package com.example.squelch

/**
 * The working brand name. Its value comes from `squelch.appName` in gradle.properties (the single
 * place to rename the app, CLAUDE.md non-negotiable); never hard-code the name anywhere else.
 */
const val APP_NAME: String = BuildConfig.APP_NAME

/** Attribution required by the adsb.lol ODbL licence: shown in the map corner and on the About screen. */
const val ADSB_ATTRIBUTION = "Aircraft data © adsb.lol contributors, ODbL"
const val OSM_ATTRIBUTION = "© OpenStreetMap contributors"

/** RevenueCat entitlement that unlocks every premium capability (docs/BUSINESS_LOGIC.md §5). */
const val PREMIUM_ENTITLEMENT = "premium"

/** Legal pages served by apps/web-share on the share host. */
const val TERMS_URL = "https://${BuildConfig.SHARE_HOST}/terms"
const val PRIVACY_URL = "https://${BuildConfig.SHARE_HOST}/privacy"

/** Where Google Play manages subscriptions when RevenueCat has no management URL. */
const val PLAY_SUBSCRIPTIONS_URL = "https://play.google.com/store/account/subscriptions"
