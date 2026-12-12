package com.example.squelch.ui.nav

import kotlinx.serialization.Serializable

// Type-safe Navigation Compose routes. No tab bar: Home is the root, the player is a full-screen push,
// search/paywall/settings behave as modal screens (docs/SCREENS.md).

@Serializable data object OnboardingRoute

@Serializable data object HomeRoute

@Serializable data class PlayerRoute(val feedId: String, val mapOnly: Boolean = false, val airportIcao: String? = null)

@Serializable data class FollowRoute(val icao24: String)

@Serializable data class ReplayRoute(val feedId: String? = null, val eventId: String? = null, val clipSlug: String? = null, val atMs: Long? = null)

@Serializable data object SearchRoute

@Serializable data class PaywallRoute(val trigger: String, val subject: String? = null)

@Serializable data object SettingsRoute

@Serializable data object AboutRoute

@Serializable data class AirportRequestRoute(val icao: String? = null)

@Serializable data object LogbookRoute

@Serializable data object LessonsRoute

@Serializable data class LessonRoute(val lessonId: String)

@Serializable data class TranscriptRoute(val feedId: String, val icao24: String? = null)

@Serializable data class FlightLogRoute(val icao24: String)
