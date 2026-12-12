import SwiftUI
import UIKit
@preconcurrency import MapLibre
import SquelchCore
import SquelchUI

/// MapLibre Native basemap with the bundled night airport style (design/map-style.md).
/// Aircraft, trails, halos, tags and balloons are drawn by SquelchUI's NightMapView on top of it,
/// using this view as the projector, so the same overlay code runs on the canvas fallback and in tests.
struct MapLibreBasemap: UIViewRepresentable {
    let camera: CameraTarget
    let is3D: Bool
    let viewport: MapViewport
    let styleURL: URL

    /// Uses MapLibre when a tiles URL is configured, otherwise the built-in canvas basemap.
    @MainActor
    static func factory(environment env: AppEnvironment) -> BasemapFactory {
        guard let tiles = env.tilesURL, !tiles.isEmpty, let style = NightStyle.write(tilesURL: tiles, glyphsURL: NightStyle.glyphsURL) else {
            return .canvas
        }
        return BasemapFactory { camera, is3D, viewport in
            AnyView(MapLibreBasemap(camera: camera, is3D: is3D, viewport: viewport, styleURL: style).ignoresSafeArea())
        }
    }

    func makeCoordinator() -> Coordinator { Coordinator(viewport: viewport) }

    func makeUIView(context: Context) -> MLNMapView {
        let v = MLNMapView(frame: .zero, styleURL: styleURL)
        v.delegate = context.coordinator
        v.logoView.isHidden = true
        v.attributionButton.isHidden = true // Our own attribution label (OSM + adsb.lol) is drawn in the map corner.
        v.compassView.isHidden = true
        v.showsUserLocation = false
        v.minimumZoomLevel = 3
        v.maximumZoomLevel = 17
        v.accessibilityLabel = "Airport map"
        context.coordinator.mapView = v
        viewport.projector = context.coordinator
        context.coordinator.apply(camera, is3D: is3D, animated: false)
        return v
    }

    func updateUIView(_ v: MLNMapView, context: Context) {
        context.coordinator.viewport = viewport
        viewport.projector = context.coordinator
        context.coordinator.apply(camera, is3D: is3D, animated: camera.animated)
    }

    @MainActor
    final class Coordinator: NSObject, MapProjector {
        var viewport: MapViewport
        weak var mapView: MLNMapView?
        private var last: CameraTarget?
        private var last3D = false

        init(viewport: MapViewport) { self.viewport = viewport }

        func point(for c: Coordinate) -> CGPoint? {
            guard let v = mapView else { return nil }
            return v.convert(CLLocationCoordinate2D(latitude: c.lat, longitude: c.lon), toPointTo: v)
        }
        var bearing: Double { mapView?.direction ?? 0 }
        var zoom: Double { mapView?.zoomLevel ?? 12 }

        func apply(_ camera: CameraTarget, is3D: Bool, animated: Bool) {
            guard let v = mapView, camera != last || is3D != last3D else { return }
            last = camera; last3D = is3D
            // Keep the subject in the upper-middle third, above the bottom sheet.
            v.contentInset = UIEdgeInsets(top: 0, left: 0, bottom: camera.verticalOffset * 2, right: 0)
            let target = MLNMapCamera()
            target.centerCoordinate = CLLocationCoordinate2D(latitude: camera.center.lat, longitude: camera.center.lon)
            target.heading = camera.bearing
            target.pitch = is3D ? 55 : camera.pitch
            target.altitude = MLNAltitudeForZoomLevel(camera.zoom, target.pitch, camera.center.lat, v.bounds.size == .zero ? CGSize(width: 390, height: 844) : v.bounds.size)
            let reduceMotion = UIAccessibility.isReduceMotionEnabled
            v.setCamera(target, withDuration: animated && !reduceMotion ? 0.7 : 0, animationTimingFunction: CAMediaTimingFunction(name: .easeOut))
        }
    }
}

extension MapLibreBasemap.Coordinator: @preconcurrency MLNMapViewDelegate {
    func mapView(_ mapView: MLNMapView, regionWillChangeWith reason: MLNCameraChangeReason, animated: Bool) {
        let gestures: MLNCameraChangeReason = [.gesturePan, .gesturePinch, .gestureRotate, .gestureZoomIn, .gestureZoomOut, .gestureOneFingerZoom, .gestureTilt]
        if !reason.intersection(gestures).isEmpty { viewport.onUserGesture?() }
    }
    func mapViewRegionIsChanging(_ mapView: MLNMapView) { viewport.cameraChanged() }
    func mapView(_ mapView: MLNMapView, regionDidChangeAnimated animated: Bool) { viewport.cameraChanged() }
    func mapView(_ mapView: MLNMapView, didFinishLoading style: MLNStyle) { viewport.cameraChanged() }
}

/// Loads the bundled style JSON and fills in tile and glyph URLs from build config.
enum NightStyle {
    static var glyphsURL: String? {
        let s = Bundle.main.object(forInfoDictionaryKey: "SquelchGlyphsURL") as? String
        return (s?.isEmpty == false && s?.contains("$(") == false) ? s : nil
    }

    static func write(tilesURL: String, glyphsURL: String?) -> URL? {
        guard let src = Bundle.main.url(forResource: "night-style", withExtension: "json"),
              let data = try? Data(contentsOf: src),
              var style = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else { return nil }
        if var sources = style["sources"] as? [String: Any], var airport = sources["airport"] as? [String: Any] {
            airport["tiles"] = [tilesURL]
            sources["airport"] = airport
            style["sources"] = sources
        }
        if let glyphsURL {
            style["glyphs"] = glyphsURL
        } else {
            // No glyph server: drop label layers rather than fail to render.
            style["glyphs"] = nil
            style["layers"] = (style["layers"] as? [[String: Any]])?.filter { ($0["type"] as? String) != "symbol" }
        }
        let out = FileManager.default.temporaryDirectory.appendingPathComponent("night-style.json")
        guard let json = try? JSONSerialization.data(withJSONObject: style) else { return nil }
        try? json.write(to: out, options: .atomic)
        return out
    }
}
