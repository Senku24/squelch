import Foundation
import Observation

/// Camera intent for the map: the renderer (MapLibre or the canvas fallback) animates to it.
public struct CameraTarget: Sendable, Equatable {
    public var center: Coordinate
    public var zoom: Double
    public var pitch: Double
    public var bearing: Double
    /// Upward offset in points so the subject sits in the upper-middle third above the sheet.
    public var verticalOffset: Double
    public var animated: Bool
    public init(center: Coordinate, zoom: Double = 12.5, pitch: Double = 0, bearing: Double = 0, verticalOffset: Double = 0, animated: Bool = true) {
        self.center = center; self.zoom = zoom; self.pitch = pitch; self.bearing = bearing; self.verticalOffset = verticalOffset; self.animated = animated
    }
}

/// Shared live-map state: positions for a bbox, interpolation, talking aircraft, camera rules.
@MainActor @Observable
public final class MapSceneModel {
    public let app: AppModel
    public var tracks = TrackStore()
    public private(set) var center: Coordinate
    public private(set) var tower: Coordinate?
    public var camera: CameraTarget
    public var is3D = false { didSet { camera.pitch = is3D ? 55 : 0 } }
    public private(set) var userPannedAt: Date?
    public var followedICAO: String?
    public var emergencyICAO: String?
    public private(set) var positionsDelay = 0
    private var handler: UUID?
    private var box: BoundingBox?
    private var lastFocusAt: Date?

    public init(app: AppModel, center: Coordinate, tower: Coordinate? = nil, zoom: Double = 12.5) {
        self.app = app; self.center = center; self.tower = tower ?? center
        self.camera = CameraTarget(center: center, zoom: zoom, animated: false)
    }

    public func setAirport(_ c: Coordinate) {
        center = c; tower = c
        camera = CameraTarget(center: c, zoom: camera.zoom, pitch: camera.pitch, animated: false)
        Task { await subscribe(BoundingBox.around(c, radiusKm: 80)) }
    }

    public func start() {
        if handler == nil { handler = app.addRealtimeHandler { [weak self] m in self?.handle(m) } }
        Task { await subscribe(BoundingBox.around(center, radiusKm: 80)) }
    }

    public func stop() {
        app.removeRealtimeHandler(handler); handler = nil
        if let box { let rt = app.realtime; Task { await rt.unsubscribe(.bbox(box)) } }
        box = nil
    }

    private func subscribe(_ b: BoundingBox) async {
        guard b.isValidForServer, b != box else { return }
        box = b
        await app.realtime.replaceBBox(b)
    }

    func handle(_ m: WsServerMessage) {
        switch m {
        case .positions(let p):
            tracks.ingest(p)
            for a in p.aircraft where a.callsign != nil { app.nowPlaying.registerAircraftName(a.icao24, callsign: Formatters.callsign(a.callsign!)) }
        case .subscribed(let s) where s.channel == "bbox":
            positionsDelay = s.delaySeconds
        default: break
        }
    }

    // MARK: camera rules (DESIGN_SYSTEM motion: speaker focus)

    /// User dragged the map: auto-follow pauses 10 s and the recenter button appears.
    public func userInteracted(now: Date = Date()) { userPannedAt = now }

    public func showsRecenter(now: Date = Date()) -> Bool {
        userPannedAt != nil
    }

    public func autoCameraAllowed(now: Date = Date()) -> Bool {
        guard app.prefs.autoCamera else { return false }
        guard let t = userPannedAt else { return true }
        return now.timeIntervalSince(t) >= 10
    }

    /// Ease to keep `icao` in the upper-middle third (offset by the sheet height).
    public func focus(on icao: String, sheetHeight: Double, now: Date = Date()) {
        guard autoCameraAllowed(now: now), let a = tracks.render(icao, at: now) else { return }
        if let t = lastFocusAt, now.timeIntervalSince(t) < 1 { return }
        lastFocusAt = now
        camera = CameraTarget(center: a.coordinate, zoom: camera.zoom, pitch: camera.pitch, bearing: camera.bearing,
                              verticalOffset: sheetHeight / 2, animated: true)
    }

    public func recenter(on icao: String?, sheetHeight: Double) {
        userPannedAt = nil
        if let icao, let a = tracks.render(icao) {
            camera = CameraTarget(center: a.coordinate, zoom: camera.zoom, pitch: camera.pitch, verticalOffset: sheetHeight / 2)
        } else {
            camera = CameraTarget(center: center, zoom: camera.zoom, pitch: camera.pitch, verticalOffset: sheetHeight / 2)
        }
    }

    public var visibleICAOs: Set<String> { tracks.icaos }
}
