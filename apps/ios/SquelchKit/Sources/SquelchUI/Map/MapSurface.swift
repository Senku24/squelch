import SwiftUI
import SquelchCore

/// Converts coordinates to points in the map view. MapLibre implements it in the app; the canvas fallback uses Mercator math.
@MainActor
public protocol MapProjector: AnyObject {
    func point(for c: Coordinate) -> CGPoint?
    var bearing: Double { get }
    var zoom: Double { get }
}

/// Glue between a basemap renderer and the SwiftUI overlays drawn on top of it.
@MainActor @Observable
public final class MapViewport {
    public var projector: (any MapProjector)?
    /// Bumped by the renderer on every camera change so overlays re-project.
    public var revision = 0
    public var size: CGSize = .zero
    public var onUserGesture: (() -> Void)?
    public init() {}
    public func cameraChanged() { revision &+= 1 }
}

/// Builds the basemap view. The app injects a MapLibre factory through the environment.
public struct BasemapFactory: Sendable {
    public let make: @MainActor @Sendable (_ camera: CameraTarget, _ is3D: Bool, _ viewport: MapViewport) -> AnyView
    public init(make: @escaping @MainActor @Sendable (_ camera: CameraTarget, _ is3D: Bool, _ viewport: MapViewport) -> AnyView) { self.make = make }

    public static let canvas = BasemapFactory { camera, _, viewport in AnyView(CanvasBasemap(camera: camera, viewport: viewport)) }
}

private struct BasemapKey: EnvironmentKey { static let defaultValue = BasemapFactory.canvas }
public extension EnvironmentValues {
    var basemap: BasemapFactory {
        get { self[BasemapKey.self] }
        set { self[BasemapKey.self] = newValue }
    }
}

/// Canvas night-airport basemap: used in previews, snapshot tests and when MapLibre is unavailable.
@MainActor
final class MercatorProjector: MapProjector {
    var camera: MercatorCamera
    init(camera: MercatorCamera) { self.camera = camera }
    func point(for c: Coordinate) -> CGPoint? { camera.point(for: c) }
    var bearing: Double { camera.bearing }
    var zoom: Double { camera.zoom }
}

struct CanvasBasemap: View {
    let camera: CameraTarget
    let viewport: MapViewport
    @State private var projector = MercatorProjector(camera: MercatorCamera(center: Coordinate(lat: 0, lon: 0), zoom: 12, size: .zero))
    @State private var dragStart: Coordinate?
    @State private var center: Coordinate?
    @State private var zoom: Double?

    var body: some View {
        GeometryReader { g in
            let cam = MercatorCamera(center: center ?? camera.center, zoom: zoom ?? camera.zoom, bearing: camera.bearing, size: g.size)
            Canvas { ctx, size in
                ctx.fill(Path(CGRect(origin: .zero, size: size)), with: .color(Theme.C.Map.water))
                let c = cam.point(for: camera.center)
                let scale = pow(2, cam.zoom - 12.5)
                // Land, aerodrome, infield
                ctx.fill(Path(ellipseIn: CGRect(x: c.x - 900 * scale, y: c.y - 700 * scale, width: 1800 * scale, height: 1400 * scale)), with: .color(Theme.C.Map.land))
                ctx.fill(Path(roundedRect: CGRect(x: c.x - 260 * scale, y: c.y - 170 * scale, width: 520 * scale, height: 340 * scale), cornerRadius: 30 * scale), with: .color(Theme.C.Map.apron))
                ctx.fill(Path(roundedRect: CGRect(x: c.x - 200 * scale, y: c.y - 90 * scale, width: 400 * scale, height: 120 * scale), cornerRadius: 12 * scale), with: .color(Theme.C.Map.infield))
                // Two parallel runways (28L/28R) and a crossing pair
                for (dy, label) in [(-60.0, ("28R", "10L")), (40.0, ("28L", "10R"))] {
                    let a = CGPoint(x: c.x - 230 * scale, y: c.y + (dy + 40) * scale), b = CGPoint(x: c.x + 230 * scale, y: c.y + (dy - 40) * scale)
                    let rw = Path { p in p.move(to: a); p.addLine(to: b) }
                    ctx.stroke(rw, with: .color(Theme.C.Map.runway), lineWidth: max(4, 14 * scale))
                    ctx.stroke(rw, with: .color(Theme.C.Map.runwayMarking), style: StrokeStyle(lineWidth: 1.5, dash: [14, 12]))
                    if scale > 0.6 {
                        ctx.draw(Text(label.0).font(.system(size: 10, weight: .bold)).foregroundColor(Theme.C.Map.label), at: CGPoint(x: b.x + 14, y: b.y))
                        ctx.draw(Text(label.1).font(.system(size: 10, weight: .bold)).foregroundColor(Theme.C.Map.label), at: CGPoint(x: a.x - 14, y: a.y))
                    }
                }
                let taxi = Path { p in p.move(to: CGPoint(x: c.x - 220 * scale, y: c.y + 120 * scale)); p.addQuadCurve(to: CGPoint(x: c.x + 220 * scale, y: c.y + 20 * scale), control: CGPoint(x: c.x, y: c.y + 150 * scale)) }
                ctx.stroke(taxi, with: .color(Theme.C.Map.taxiline), lineWidth: 1.4)
                ctx.fill(Path(roundedRect: CGRect(x: c.x - 60 * scale, y: c.y + 110 * scale, width: 120 * scale, height: 40 * scale), cornerRadius: 4), with: .color(Theme.C.Map.building))
            }
            .contentShape(Rectangle())
            .gesture(DragGesture(minimumDistance: 4).onChanged { v in
                viewport.onUserGesture?()
                let start = dragStart ?? cam.center
                if dragStart == nil { dragStart = start }
                let base = MercatorCamera(center: start, zoom: cam.zoom, size: g.size)
                center = base.coordinate(for: CGPoint(x: g.size.width / 2 - v.translation.width, y: g.size.height / 2 - v.translation.height))
                projector.camera = MercatorCamera(center: center!, zoom: cam.zoom, bearing: cam.bearing, size: g.size)
                viewport.cameraChanged()
            }.onEnded { _ in dragStart = nil })
            .simultaneousGesture(MagnifyGesture().onChanged { v in
                viewport.onUserGesture?()
                zoom = min(17, max(8, camera.zoom + log2(v.magnification)))
                viewport.cameraChanged()
            })
            .onAppear { sync(cam, g.size) }
            .onChange(of: camera) { _, _ in center = nil; zoom = nil; sync(MercatorCamera(center: camera.center, zoom: camera.zoom, bearing: camera.bearing, size: g.size), g.size) }
            .onChange(of: g.size) { _, s in sync(MercatorCamera(center: cam.center, zoom: cam.zoom, bearing: cam.bearing, size: s), s) }
        }
    }

    private func sync(_ cam: MercatorCamera, _ size: CGSize) {
        var c = cam
        // Keep the subject in the upper-middle third: shift the camera centre down by the sheet offset.
        if camera.verticalOffset > 0 && center == nil {
            c.center = cam.coordinate(for: CGPoint(x: size.width / 2, y: size.height / 2 + camera.verticalOffset))
        }
        projector.camera = c
        viewport.projector = projector
        viewport.size = size
        viewport.cameraChanged()
    }
}
