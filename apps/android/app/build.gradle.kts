import java.util.Properties
import org.jetbrains.kotlin.gradle.dsl.JvmTarget

plugins {
    // AGP 9 compiles Kotlin itself (built-in Kotlin), so org.jetbrains.kotlin.android is not applied.
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.compose)
    alias(libs.plugins.kotlin.serialization)
    alias(libs.plugins.paparazzi)
    alias(libs.plugins.ktlint)
}

// local.properties (git-ignored) overrides gradle.properties for per-developer values.
val localProps = Properties().apply {
    val f = rootProject.file("local.properties")
    if (f.exists()) f.inputStream().use { load(it) }
}

fun prop(name: String, default: String = ""): String =
    localProps.getProperty(name) ?: (findProperty(name) as String?) ?: default

fun quoted(value: String) = "\"" + value.replace("\\", "\\\\").replace("\"", "\\\"") + "\""

val appName = prop("squelch.appName", "Squelch")
val urlScheme = prop("squelch.urlScheme", "squelch")
val shareHost = prop("squelch.shareHost", "share.squelch.example")

// The Firebase plugin fails the build without google-services.json, which is never committed.
// Apply it only when the file is present; without it FCM is disabled at runtime (see README).
if (file("google-services.json").exists()) {
    apply(plugin = libs.plugins.google.services.get().pluginId)
}

android {
    namespace = "com.example.squelch"
    compileSdk = 36

    defaultConfig {
        applicationId = prop("squelch.applicationId", "com.example.squelch")
        minSdk = 26
        targetSdk = 36
        versionCode = 1
        versionName = "0.1.0"

        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"

        buildConfigField("String", "APP_NAME", quoted(appName))
        buildConfigField("String", "URL_SCHEME", quoted(urlScheme))
        buildConfigField("String", "SHARE_HOST", quoted(shareHost))
        buildConfigField("String", "API_BASE_URL", quoted(prop("squelch.apiBaseUrl", "http://10.0.2.2:8080/v1/")))
        buildConfigField("String", "WS_URL", quoted(prop("squelch.wsUrl", "ws://10.0.2.2:8080/v1/ws")))
        buildConfigField("String", "MAP_TILES_URL", quoted(prop("squelch.mapTilesUrl")))
        buildConfigField("String", "MAP_GLYPHS_URL", quoted(prop("squelch.mapGlyphsUrl")))
        buildConfigField("String", "REVENUECAT_KEY", quoted(prop("squelch.revenuecatKey")))
        buildConfigField("boolean", "FCM_ENABLED", file("google-services.json").exists().toString())

        resValue("string", "app_name", appName)
        manifestPlaceholders["urlScheme"] = urlScheme
        manifestPlaceholders["shareHost"] = shareHost
    }

    buildTypes {
        debug {
            applicationIdSuffix = ".debug"
            manifestPlaceholders["cleartextAllowed"] = "true"
        }
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
            manifestPlaceholders["cleartextAllowed"] = "false"
        }
    }

    // JDK 25 runs the toolchain; bytecode targets 17, the newest level D8 desugars for every minSdk.
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
        isCoreLibraryDesugaringEnabled = false
    }

    buildFeatures {
        compose = true
        buildConfig = true
        resValues = true
    }

    sourceSets {
        getByName("main") {
            // Generated contract types (packages/contracts/kotlin, `make contracts`) are compiled
            // straight into the app: one source of truth, no published artifact, no JVM-25 bytecode in dex.
            java.srcDir("../../../packages/contracts/kotlin/src/main/kotlin")
        }
    }

    testOptions {
        unitTests {
            isReturnDefaultValues = true
            isIncludeAndroidResources = true
        }
    }

    packaging {
        resources.excludes += setOf("/META-INF/{AL2.0,LGPL2.1}", "/META-INF/LICENSE*")
    }
}

kotlin {
    jvmToolchain(25)
    compilerOptions {
        jvmTarget.set(JvmTarget.JVM_17)
        freeCompilerArgs.addAll(
            "-opt-in=androidx.compose.material3.ExperimentalMaterial3Api",
            "-opt-in=kotlinx.serialization.ExperimentalSerializationApi",
        )
    }
}

ktlint {
    android.set(true)
    filter {
        exclude { it.file.path.contains("packages/contracts") }
        exclude { it.file.path.contains("/build/") }
    }
}

dependencies {
    implementation(libs.androidx.core.ktx)
    implementation(libs.androidx.activity.compose)
    implementation(libs.androidx.lifecycle.runtime.compose)
    implementation(libs.androidx.lifecycle.viewmodel.compose)
    implementation(libs.androidx.lifecycle.process)
    implementation(libs.androidx.navigation.compose)
    implementation(libs.androidx.datastore.preferences)
    implementation(libs.androidx.work.runtime)
    implementation(libs.androidx.glance.appwidget)
    implementation(libs.androidx.glance.material3)

    implementation(platform(libs.compose.bom))
    implementation(libs.compose.ui)
    implementation(libs.compose.ui.graphics)
    implementation(libs.compose.foundation)
    implementation(libs.compose.material3)
    implementation(libs.compose.material.icons)
    implementation(libs.compose.ui.tooling.preview)
    debugImplementation(libs.compose.ui.tooling)
    debugImplementation(libs.compose.ui.test.manifest)

    implementation(libs.kotlinx.coroutines.android)
    implementation(libs.kotlinx.coroutines.guava)
    implementation(libs.kotlinx.coroutines.play.services)
    implementation(libs.kotlinx.serialization.json)
    implementation(libs.okhttp)

    implementation(libs.media3.exoplayer)
    implementation(libs.media3.exoplayer.hls)
    implementation(libs.media3.session)

    implementation(libs.maplibre.android)
    implementation(libs.revenuecat.purchases)
    implementation(platform(libs.firebase.bom))
    implementation(libs.firebase.messaging)
    implementation(libs.play.services.location)

    testImplementation(libs.junit)
    testImplementation(libs.truth)
    testImplementation(libs.turbine)
    testImplementation(libs.kotlinx.coroutines.test)
    testImplementation(libs.okhttp.mockwebserver)

    androidTestImplementation(platform(libs.compose.bom))
    androidTestImplementation(libs.compose.ui.test.junit4)
}
