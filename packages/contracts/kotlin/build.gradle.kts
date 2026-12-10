// Generated Kotlin models for the Squelch API, WebSocket and topic contracts.
// Sources under src/main are produced by `make contracts`; do not edit them by hand.
plugins {
    kotlin("jvm") version "2.1.0"
    kotlin("plugin.serialization") version "2.1.0"
}

group = "com.squelch"
version = "1.0.0"

repositories { mavenCentral() }

dependencies {
    implementation("org.jetbrains.kotlinx:kotlinx-serialization-json:1.7.3")
}

kotlin { jvmToolchain(17) }
