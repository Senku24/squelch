package com.example.squelch.ui.map

import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Paint
import android.graphics.Path
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameMillis
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.viewinterop.AndroidView
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.example.squelch.domain.AircraftFrame
import com.example.squelch.domain.AircraftInterpolator
import com.example.squelch.ui.theme.LocalUiPrefs
import com.example.squelch.ui.theme.Motion
import kotlinx.coroutines.delay
import org.maplibre.android.camera.CameraPosition
import org.maplibre.android.camera.CameraUpdateFactory
import org.maplibre.android.geometry.LatLng
import org.maplibre.android.maps.MapLibreMap
import org.maplibre.android.maps.MapView
import org.maplibre.android.maps.Style
import org.maplibre.android.style.expressions.Expression
import org.maplibre.android.style.layers.LineLayer
import org.maplibre.android.style.layers.Property
import org.maplibre.android.style.layers.PropertyFactory
import org.maplibre.android.style.layers.SymbolLayer
import org.maplibre.android.style.sources.GeoJsonSource
import org.maplibre.geojson.Feature
import org.maplibre.geojson.FeatureCollection
import org.maplibre.geojson.LineString
import org.maplibre.geojson.Point

/** A coloured line behind an aircraft (violet follow, red emergency). */
data class TrailLine(val icao24: String, val points: List<Pair<Double, Double>>, val colorHex: String, val widthDp: Float = 3f)

/** Projects lat/lon to overlay pixels; [version] changes whenever the camera or aircraft move. */
@Stable
class MapProjector {
    internal var map: MapLibreMap? = null
    var version by mutableIntStateOf(0)
        internal set
    var frames by mutableStateOf<List<AircraftFrame>>(emptyList())
        internal set

    fun toScreen(lat: Double, lon: Double): Offset? {
        if (version < 0) return null // reading version subscribes callers to camera changes
        val p = map?.projection?.toScreenLocation(LatLng(lat, lon)) ?: return null
        return Offset(p.x, p.y)
    }

    fun aircraftScreen(icao24: String): Offset? = frames.firstOrNull { it.icao24 == icao24 }?.let { toScreen(it.lat, it.lon) }
}

/** What the camera should do. */
data class CameraCommand(val lat: Double, val lon: Double, val zoom: Double? = null, val id: Long = System.nanoTime())

/**
 * The night airport map (MapLibre Native) with a runtime aircraft layer fed at 60 fps from [interpolator],
 * trails, and a Compose [overlay] (halos, tags, tower, balloons) positioned through [MapProjector].
 * Gestures work on first touch; any user gesture calls [onUserGesture] so callers can pause auto-camera.
 */
@Composable
fun NightMap(
    styleJson: String,
    initialLat: Double,
    initialLon: Double,
    interpolator: AircraftInterpolator,
    modifier: Modifier = Modifier,
    initialZoom: Double = 12.5,
    trails: List<TrailLine> = emptyList(),
    threeD: Boolean = false,
    camera: CameraCommand? = null,
    bottomInsetPx: Int = 0,
    onAircraftTap: (String) -> Unit = {},
    onUserGesture: () -> Unit = {},
    overlay: @Composable BoxScope.(MapProjector) -> Unit = {},
) {
    val context = LocalContext.current
    val reduced = LocalUiPrefs.current.reducedMotion
    val projector = remember { MapProjector() }
    val mapView = remember {
        MapView(context).apply {
            onCreate(null)
            contentDescription = "Live airport map"
        }
    }
    var style by remember { mutableStateOf<Style?>(null) }
    val tap by rememberUpdatedState(onAircraftTap)
    val gesture by rememberUpdatedState(onUserGesture)

    val lifecycle = LocalLifecycleOwner.current.lifecycle
    DisposableEffect(lifecycle) {
        val obs = LifecycleEventObserver { _, e ->
            when (e) {
                Lifecycle.Event.ON_START -> mapView.onStart()
                Lifecycle.Event.ON_RESUME -> mapView.onResume()
                Lifecycle.Event.ON_PAUSE -> mapView.onPause()
                Lifecycle.Event.ON_STOP -> mapView.onStop()
                else -> Unit
            }
        }
        lifecycle.addObserver(obs)
        onDispose {
            lifecycle.removeObserver(obs)
            mapView.onStop()
            mapView.onDestroy()
            projector.map = null
        }
    }

    LaunchedEffect(styleJson) {
        mapView.getMapAsync { map ->
            projector.map = map
            map.uiSettings.isLogoEnabled = false
            map.uiSettings.isAttributionEnabled = false // our own corner text carries OSM + adsb.lol attribution
            map.uiSettings.isCompassEnabled = false
            map.cameraPosition = CameraPosition.Builder().target(LatLng(initialLat, initialLon)).zoom(initialZoom).build()
            map.addOnCameraMoveListener { projector.version++ }
            map.addOnCameraMoveStartedListener { reason ->
                if (reason == MapLibreMap.OnCameraMoveStartedListener.REASON_API_GESTURE) gesture()
            }
            map.addOnMapClickListener { latLng ->
                val pt = map.projection.toScreenLocation(latLng)
                val hit = map.queryRenderedFeatures(pt, AIRCRAFT_LAYER).firstOrNull()?.getStringProperty("icao24")
                    ?: nearestAircraft(projector, pt.x, pt.y)
                if (hit != null) tap(hit)
                hit != null
            }
            map.setStyle(Style.Builder().fromJson(styleJson)) { s ->
                s.addImage(AIRCRAFT_ICON, aircraftBitmap(context.resources.displayMetrics.density))
                s.addSource(GeoJsonSource(TRAIL_SRC))
                s.addLayer(
                    LineLayer(TRAIL_LAYER, TRAIL_SRC).withProperties(
                        PropertyFactory.lineColor(Expression.get("color")),
                        PropertyFactory.lineWidth(Expression.get("width")),
                        PropertyFactory.lineCap(Property.LINE_CAP_ROUND),
                        PropertyFactory.lineJoin(Property.LINE_JOIN_ROUND),
                    ),
                )
                s.addSource(GeoJsonSource(AIRCRAFT_SRC))
                s.addLayer(
                    SymbolLayer(AIRCRAFT_LAYER, AIRCRAFT_SRC).withProperties(
                        PropertyFactory.iconImage(AIRCRAFT_ICON),
                        PropertyFactory.iconRotate(Expression.get("track")),
                        PropertyFactory.iconSize(Expression.get("scale")),
                        PropertyFactory.iconRotationAlignment(Property.ICON_ROTATION_ALIGNMENT_MAP),
                        PropertyFactory.iconAllowOverlap(true),
                        PropertyFactory.iconIgnorePlacement(true),
                    ),
                )
                if (MapStyle.hasGlyphs) {
                    s.addLayer(
                        SymbolLayer(TAG_LAYER, AIRCRAFT_SRC).withProperties(
                            PropertyFactory.textField(Expression.get("label")),
                            PropertyFactory.textFont(arrayOf("Inter Bold")),
                            PropertyFactory.textSize(11f),
                            PropertyFactory.textOffset(arrayOf(0f, 1.8f)),
                            PropertyFactory.textColor("#11131B"),
                            PropertyFactory.textHaloColor("#FBF8F1"),
                            PropertyFactory.textHaloWidth(2.5f),
                            PropertyFactory.textOptional(true),
                        ).apply { minZoom = 13f },
                    )
                }
                style = s
            }
        }
    }

    // Aircraft at 60 fps (1 Hz with reduced motion: no animation, positions cut to each fix).
    LaunchedEffect(style, reduced) {
        val s = style ?: return@LaunchedEffect
        val src = s.getSourceAs<GeoJsonSource>(AIRCRAFT_SRC) ?: return@LaunchedEffect
        while (true) {
            val now = if (reduced) {
                delay(1_000)
                System.currentTimeMillis() + 1_000
            } else {
                withFrameMillis { }
                System.currentTimeMillis()
            }
            val frames = interpolator.frames(now)
            projector.frames = frames
            projector.version++
            src.setGeoJson(FeatureCollection.fromFeatures(frames.map(::feature)))
        }
    }

    LaunchedEffect(style, trails) {
        val src = style?.getSourceAs<GeoJsonSource>(TRAIL_SRC) ?: return@LaunchedEffect
        src.setGeoJson(
            FeatureCollection.fromFeatures(
                trails.filter { it.points.size >= 2 }.map { t ->
                    Feature.fromGeometry(LineString.fromLngLats(t.points.map { (lat, lon) -> Point.fromLngLat(lon, lat) })).apply {
                        addStringProperty("color", t.colorHex)
                        addNumberProperty("width", t.widthDp)
                    }
                },
            ),
        )
    }

    LaunchedEffect(style, threeD) {
        val s = style ?: return@LaunchedEffect
        s.getLayer("buildings-3d")?.setProperties(PropertyFactory.visibility(if (threeD) Property.VISIBLE else Property.NONE))
        val map = projector.map ?: return@LaunchedEffect
        val pos = CameraPosition.Builder(map.cameraPosition).tilt(if (threeD) 55.0 else 0.0).build()
        if (reduced) map.moveCamera(CameraUpdateFactory.newCameraPosition(pos)) else map.easeCamera(CameraUpdateFactory.newCameraPosition(pos), Motion.CAMERA_EASE_MS)
    }

    // Camera commands: keep the target in the upper-middle third, above the sheet.
    LaunchedEffect(camera, style) {
        val c = camera ?: return@LaunchedEffect
        val map = projector.map ?: return@LaunchedEffect
        map.setPadding(0, 0, 0, bottomInsetPx + mapView.height / 6)
        val b = CameraPosition.Builder(map.cameraPosition).target(LatLng(c.lat, c.lon))
        c.zoom?.let { b.zoom(it) }
        val update = CameraUpdateFactory.newCameraPosition(b.build())
        if (reduced) map.moveCamera(update) else map.easeCamera(update, Motion.CAMERA_EASE_MS)
    }

    Box(modifier.semantics { contentDescription = "Live airport map" }) {
        AndroidView(factory = { mapView }, modifier = Modifier.fillMaxSize())
        overlay(projector)
    }
}

private fun nearestAircraft(p: MapProjector, x: Float, y: Float): String? {
    val slop = 44f * 2 // generous touch target around small silhouettes
    return p.frames.mapNotNull { f -> p.toScreen(f.lat, f.lon)?.let { f.icao24 to (it - Offset(x, y)).getDistance() } }
        .filter { it.second < slop }
        .minByOrNull { it.second }?.first
}

private fun feature(f: AircraftFrame): Feature = Feature.fromGeometry(Point.fromLngLat(f.lon, f.lat)).apply {
    addStringProperty("icao24", f.icao24)
    addNumberProperty("track", f.trackDeg)
    addNumberProperty("scale", scaleFor(f.category))
    addStringProperty("label", com.example.squelch.domain.Format.callsign(f.callsign))
}

/** Scaled by category: light 0.85, narrowbody 1.0–1.25, heavy 1.45. */
fun scaleFor(category: String?): Float = when (category?.uppercase()) {
    "A1" -> 0.85f
    "A2" -> 1.0f
    "A3" -> 1.15f
    "A4" -> 1.25f
    "A5" -> 1.45f
    else -> 1.0f
}

/** White top-down silhouette with a 1.6 dp ink outline, nose up (rotated by track at render). */
private fun aircraftBitmap(density: Float): Bitmap {
    val size = (28 * density).toInt()
    val bmp = Bitmap.createBitmap(size, size, Bitmap.Config.ARGB_8888)
    val c = Canvas(bmp)
    val s = size / 28f
    val path = Path().apply {
        moveTo(14f * s, 1.5f * s)
        cubicTo(15.4f * s, 1.5f * s, 15.6f * s, 4f * s, 15.6f * s, 6f * s)
        lineTo(15.6f * s, 10.5f * s)
        lineTo(26f * s, 16f * s)
        lineTo(26f * s, 18.5f * s)
        lineTo(15.6f * s, 15.5f * s)
        lineTo(15.4f * s, 21.5f * s)
        lineTo(18.5f * s, 24f * s)
        lineTo(18.5f * s, 26f * s)
        lineTo(14f * s, 24.8f * s)
        lineTo(9.5f * s, 26f * s)
        lineTo(9.5f * s, 24f * s)
        lineTo(12.6f * s, 21.5f * s)
        lineTo(12.4f * s, 15.5f * s)
        lineTo(2f * s, 18.5f * s)
        lineTo(2f * s, 16f * s)
        lineTo(12.4f * s, 10.5f * s)
        lineTo(12.4f * s, 6f * s)
        cubicTo(12.4f * s, 4f * s, 12.6f * s, 1.5f * s, 14f * s, 1.5f * s)
        close()
    }
    c.drawPath(path, Paint(Paint.ANTI_ALIAS_FLAG).apply { color = android.graphics.Color.WHITE; style = Paint.Style.FILL })
    c.drawPath(
        path,
        Paint(Paint.ANTI_ALIAS_FLAG).apply {
            color = 0xFF11131B.toInt()
            style = Paint.Style.STROKE
            strokeWidth = 1.6f * density
            strokeJoin = Paint.Join.ROUND
        },
    )
    return bmp
}

private const val AIRCRAFT_SRC = "squelch-aircraft"
private const val AIRCRAFT_LAYER = "squelch-aircraft-layer"
private const val TAG_LAYER = "squelch-aircraft-tags"
private const val AIRCRAFT_ICON = "squelch-aircraft-icon"
private const val TRAIL_SRC = "squelch-trails"
private const val TRAIL_LAYER = "squelch-trails-layer"
