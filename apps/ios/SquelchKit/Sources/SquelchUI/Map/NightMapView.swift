import SwiftUI
import SquelchCore

private struct BalloonSizeKey: PreferenceKey {
    static let defaultValue: [String: CGSize] = [:]
    static func reduce(value: inout [String: CGSize], nextValue: () -> [String: CGSize]) { value.merge(nextValue()) { $1 } }
}

/// Night map with runtime layers drawn in SwiftUI over any basemap: trails, aircraft (60 fps interpolation),
/// halos, tags, tower and anchored speech balloons kept inside the safe area above the sheet.
public struct NightMapView: View {
    let scene: MapSceneModel
    let balloons: [(Balloon, BalloonAnchor)]
    let haloICAO: String?
    let playbackDate: Date?
    let bottomInset: CGFloat
    let topInset: CGFloat
    let showsCaptionText: Bool
    let catchingUp: Bool
    let onTapAircraft: (String) -> Void
    let onTick: (Date) -> Void
    @State private var viewport = MapViewport()
    @State private var sizes: [String: CGSize] = [:]
    @Environment(\.basemap) private var basemap
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    public init(scene: MapSceneModel, balloons: [(Balloon, BalloonAnchor)], haloICAO: String?, playbackDate: Date?,
                bottomInset: CGFloat, topInset: CGFloat = 70, showsCaptionText: Bool, catchingUp: Bool = false,
                onTapAircraft: @escaping (String) -> Void, onTick: @escaping (Date) -> Void = { _ in }) {
        self.scene = scene; self.balloons = balloons; self.haloICAO = haloICAO; self.playbackDate = playbackDate
        self.bottomInset = bottomInset; self.topInset = topInset; self.showsCaptionText = showsCaptionText; self.catchingUp = catchingUp
        self.onTapAircraft = onTapAircraft; self.onTick = onTick
    }

    public var body: some View {
        ZStack {
            basemap.make(scene.camera, scene.is3D, viewport)
                .ignoresSafeArea()
                .onAppear { viewport.onUserGesture = { [scene] in scene.userInteracted() } }
            TimelineView(.animation(minimumInterval: 1 / 60, paused: false)) { ctx in
                overlay(now: ctx.date)
            }
        }
        .overlay(alignment: .bottomLeading) {
            Text(AppInfo.mapAttribution)
                .font(.system(size: 9, weight: .medium)).foregroundStyle(Theme.C.onBaseMuted)
                .padding(.horizontal, 6).padding(.vertical, 2)
                .background(Theme.C.Map.water.opacity(0.7))
                .padding(.leading, 6).padding(.bottom, bottomInset + 4)
                .accessibilityLabel(AppInfo.mapAttribution)
        }
        .onPreferenceChange(BalloonSizeKey.self) { sizes = $0 }
    }

    @ViewBuilder
    private func overlay(now: Date) -> some View {
        let _ = viewport.revision
        let aircraft = scene.tracks.render(at: now)
        let proj = viewport.projector
        let size = viewport.size
        let safe = CGRect(x: 0, y: topInset, width: size.width, height: max(0, size.height - topInset - bottomInset))
        let points = Dictionary(uniqueKeysWithValues: aircraft.compactMap { a in proj?.point(for: a.coordinate).map { (a.icao24, $0) } })
        let towerPt = scene.tower.flatMap { proj?.point(for: $0) }
        let zoom = proj?.zoom ?? 12
        ZStack(alignment: .topLeading) {
            Canvas { ctx, _ in
                for icao in [scene.followedICAO, scene.emergencyICAO].compactMap({ $0 }) {
                    let coords = scene.tracks.trail(for: icao)
                    guard coords.count > 1, let proj else { continue }
                    var p = Path()
                    for (i, c) in coords.enumerated() { if let pt = proj.point(for: c) { i == 0 ? p.move(to: pt) : p.addLine(to: pt) } }
                    if let live = points[icao] { p.addLine(to: live) }
                    ctx.stroke(p, with: .color(icao == scene.emergencyICAO ? Theme.C.red : Theme.C.violet), style: StrokeStyle(lineWidth: 3.5, lineCap: .round, lineJoin: .round))
                }
            }
            .allowsHitTesting(false)

            if let t = towerPt {
                TowerGlyph().position(t)
            }

            ForEach(aircraft) { a in
                if let pt = points[a.icao24] {
                    let mode = tagMode(a.icao24)
                    ZStack {
                        if a.icao24 == haloICAO || a.icao24 == scene.followedICAO {
                            HaloRings(color: a.icao24 == scene.emergencyICAO ? Theme.C.red : (a.icao24 == scene.followedICAO ? Theme.C.violet : Theme.C.cyan))
                        }
                        AircraftGlyph(heading: a.heading - (proj?.bearing ?? 0), fill: .white)
                            .frame(width: 26 * a.scale, height: 26 * a.scale)
                        if zoom >= 13 || mode != .normal {
                            AircraftTag(a.callsign, mode: mode).offset(x: 0, y: -26)
                        }
                    }
                    .frame(width: Theme.Space.touch, height: Theme.Space.touch)
                    .contentShape(Rectangle())
                    .position(pt)
                    .onTapGesture { onTapAircraft(a.icao24) }
                    .accessibilityElement(children: .ignore)
                    .accessibilityLabel(accessibilityText(a, mode: mode))
                    .accessibilityAddTraits(.isButton)
                    .accessibilityAction { onTapAircraft(a.icao24) }
                }
            }

            ForEach(balloons, id: \.0.id) { pair in
                let (b, anchor) = pair
                let anchorPt: CGPoint? = switch anchor {
                case .tower: towerPt
                case .aircraft(let i): points[i].map { CGPoint(x: $0.x, y: $0.y - 14) }
                case .floating: nil
                }
                let sz = sizes[b.id] ?? CGSize(width: 220, height: 70)
                let place = BalloonLayout.place(size: sz, anchor: anchorPt, in: safe)
                SpeechBalloonView(speaker: b.speakerLabel,
                                  text: showsCaptionText || !b.isPlaceholder ? b.visibleText(playbackDate: playbackDate, reduceMotion: reduceMotion) : "· · ·",
                                  dot: BalloonDotColor.color(role: b.role, followed: anchor == .aircraft(scene.followedICAO ?? "-"), emergency: anchor == .aircraft(scene.emergencyICAO ?? "-")),
                                  tail: place.tail, tailX: place.tailX, catchingUp: catchingUp && !b.isFinal)
                    .fixedSize(horizontal: false, vertical: true)
                    .frame(maxWidth: BalloonLayout.maxWidth)
                    .background(GeometryReader { g in Color.clear.preference(key: BalloonSizeKey.self, value: [b.id: g.size]) })
                    .offset(x: place.origin.x, y: place.origin.y)
                    .popIn()
                    .transition(.asymmetric(insertion: .identity, removal: .scale(scale: 0.85).combined(with: .opacity)))
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .onChange(of: Int(now.timeIntervalSinceReferenceDate * 10)) { _, _ in onTick(now) }
    }

    private func tagMode(_ icao: String) -> AircraftTag.Mode {
        if icao == scene.emergencyICAO { return .emergency }
        if icao == scene.followedICAO { return .followed }
        if icao == haloICAO { return .talking }
        return .normal
    }

    private func accessibilityText(_ a: RenderedAircraft, mode: AircraftTag.Mode) -> String {
        var s = a.callsign
        switch mode { case .talking: s += ", talking"; case .followed: s += ", following"; case .emergency: s += ", emergency"; case .normal: break }
        if let alt = a.altitudeFt { s += a.onGround ? ", on the ground" : ", \(Formatters.count(alt)) feet" }
        return s
    }
}
