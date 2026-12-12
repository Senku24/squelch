import SwiftUI
import SquelchCore

/// Live player (and the map-only player for UK/India editions).
public struct PlayerView: View {
    @State var model: PlayerViewModel
    @State private var sheetHeight: CGFloat = 220
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    public init(model: PlayerViewModel) { _model = State(initialValue: model) }

    public var body: some View {
        ZStack(alignment: .top) {
            NightMapView(scene: model.map, balloons: model.audioAvailable ? model.anchoredBalloons() : [], haloICAO: model.haloICAO,
                         playbackDate: model.nowPlaying.player.playbackDate, bottomInset: sheetHeight,
                         showsCaptionText: model.showsCaptionText, catchingUp: model.captionsLagging,
                         onTapAircraft: { model.tapAircraft($0) },
                         onTick: { model.tick(sheetHeight: sheetHeight, now: $0) })
            header
        }
        .overlay(alignment: .bottom) {
            sheet
                .background(GeometryReader { g in Color.clear.onAppear { sheetHeight = g.size.height }.onChange(of: g.size.height) { _, h in sheetHeight = h } })
        }
        .background(Theme.C.Map.water.ignoresSafeArea())
        .task { await model.load() }
        .onDisappear { model.onDisappear() }
    }

    var header: some View {
        VStack(spacing: 10) {
            HStack(spacing: 10) {
                IconButton(.back, label: "Back") { model.app.router.pop() }
                Text(model.title).font(.inter(14, .heavy)).foregroundStyle(Theme.C.ink).lineLimit(1)
                    .padding(.horizontal, 12).frame(minHeight: 36).panel(radius: 10, shadow: 2)
                if model.audioAvailable { OnAirPill(model.feedState) }
                Spacer()
                VStack(spacing: 8) {
                    IconButton(.cube, label: model.map.is3D ? "Switch to 2D" : "Switch to 3D", fill: model.map.is3D ? Theme.C.cyanTint : Theme.C.paper) { model.map.is3D.toggle() }
                    if model.map.showsRecenter() {
                        IconButton(.recenter, label: "Recenter on speaker") { model.map.recenter(on: model.haloICAO, sheetHeight: sheetHeight) }
                    }
                }
            }
            if model.audioAvailable && model.feedState == .degraded {
                CaptionBox("Heads up…", "The receiver is noisy right now.")
            }
            if model.state == .offline || model.app.isOffline {
                CaptionBox("Heads up…", "You're offline. Audio and the map will come back when you reconnect.")
            }
        }
        .padding(.horizontal, Theme.Space.gutter).padding(.top, 8)
    }

    @ViewBuilder var sheet: some View {
        SheetContainer {
            if !model.audioAvailable {
                mapOnlySheet
            } else if case .failed(let m) = model.state {
                RetryPanel(.failed(m)) { Task { await model.load() } }
            } else {
                liveSheet
            }
        }
    }

    @ViewBuilder var liveSheet: some View {
        let np = model.nowPlaying
        if model.feedState == .offline {
            Text(model.offAirLine).font(.inter(15, .heavy)).foregroundStyle(Theme.C.ink)
        }
        HStack(spacing: 12) {
            PlayButton(playing: model.isCurrentFeed && np.isPlaying) {
                if model.isCurrentFeed { np.togglePlayPause() } else if let f = model.feed { Task { await np.play(f) } }
            }
            .disabled(model.feedState == .offline)
            VStack(alignment: .leading, spacing: 2) {
                Text(model.feed?.label ?? "").font(.sqCodeMd).foregroundStyle(Theme.C.ink).lineLimit(1)
                HStack(spacing: 6) {
                    Text(model.feed?.shortFrequency ?? "").font(.inter(12, .heavy)).foregroundStyle(Theme.C.muted)
                    Text("·").foregroundStyle(Theme.C.muted)
                    RollingNumber(model.listeners, font: .inter(12, .heavy), color: Theme.C.muted)
                    Text("listening").font(.inter(12, .semibold)).foregroundStyle(Theme.C.muted)
                }
            }
            Spacer(minLength: 4)
            Button { model.openTranscript() } label: { Label("Transcript", systemImage: "text.bubble").labelStyle(.titleOnly) }
                .buttonStyle(ComicButtonStyle(.secondary))
        }
        if model.showsGoLive {
            Button { model.goLive() } label: {
                HStack(spacing: 6) {
                    Text("\(np.delaySeconds > 0 ? np.delaySeconds : model.app.policy.freeDelaySeconds) s behind").font(.inter(13, .heavy))
                    Text("·")
                    Text("Go live").font(.inter(13, .heavy)).underline()
                }
                .foregroundStyle(Theme.C.ink).padding(.horizontal, 12).frame(minHeight: 34)
                .background(Capsule().fill(Theme.C.goldTint)).overlay(Capsule().strokeBorder(Theme.C.ink, lineWidth: 2))
            }
            .buttonStyle(.plain)
            .accessibilityLabel("Listening \(model.app.policy.freeDelaySeconds) seconds behind. Go live")
        }
        if model.channels.count > 1, let current = model.feed {
            ScrollingWell(model.channels.map(\.id), selection: Binding(get: { current.id }, set: { id in
                if let f = model.channels.first(where: { $0.id == id }) { Task { await model.select(channel: f) } }
            }), label: { id in model.channels.first { $0.id == id }?.kindLabel ?? "" })
        }
    }

    @ViewBuilder var mapOnlySheet: some View {
        Text("Live traffic").font(.sqCodeMd).foregroundStyle(Theme.C.ink)
        Text(model.app.edition.isAudioEdition ? "No live audio for this airport yet." : model.app.edition.lawNotice)
            .font(.sqBody).foregroundStyle(Theme.C.muted).fixedSize(horizontal: false, vertical: true)
        HStack(spacing: 10) {
            Button("Lessons for this airport") { model.app.router.push(.lessons) }.buttonStyle(ComicButtonStyle(.secondary))
            Button("Listen to a North American airport") { model.app.router.present(.search) }.buttonStyle(ComicButtonStyle(.primary))
        }
    }
}

/// Aircraft sheet from tapping a plane: callsign, type, route, live stats, Follow, Flight log (premium).
public struct AircraftSheet: View {
    @State var model: AircraftSheetViewModel
    public init(model: AircraftSheetViewModel) { _model = State(initialValue: model) }
    public var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            if let a = model.aircraft {
                HStack(spacing: 12) {
                    Text(String((a.operatorIcao ?? a.callsign ?? "??").prefix(2))).font(.bangers(22)).foregroundStyle(Theme.C.ink)
                        .frame(width: 48, height: 48).panel(fill: Theme.C.cyanTint, radius: 10, shadow: 2)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(a.displayCallsign).font(.bangers(30)).foregroundStyle(Theme.C.ink)
                        Text(a.routeLine).font(.sqBody).foregroundStyle(Theme.C.muted)
                    }
                }
                HStack(spacing: 12) {
                    StatBox(title: "Ground speed", value: Formatters.count(Int(a.position?.gsKt ?? 0)), unit: "kt")
                    StatBox(title: "Altitude", value: Formatters.count(a.position?.altFt ?? 0), unit: "ft")
                }
                if let s = a.summary { Text(s).font(.sqBody).foregroundStyle(Theme.C.ink) }
                Button("Follow \(a.displayCallsign)") { model.follow() }.buttonStyle(ComicButtonStyle(.violet, fullWidth: true))
                Button { model.flightLog() } label: {
                    HStack { if !model.isPremium { Image(systemName: "lock.fill") }; Text("Flight log") }
                }
                .buttonStyle(ComicButtonStyle(.secondary, fullWidth: true))
                .accessibilityHint(model.isPremium ? "" : "Premium")
            } else if model.state == .loading || model.state == .idle {
                SkeletonPanel()
            } else {
                RetryPanel(model.state) { Task { await model.load() } }
            }
        }
        .padding(Theme.Space.gutter)
        .frame(maxHeight: .infinity, alignment: .top)
        .background(Theme.C.paper.ignoresSafeArea())
        .task { await model.load() }
    }
}

struct StatBox: View {
    let title: String
    let value: String
    let unit: String
    var spark: [Double] = []
    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(title).font(.sqLabel).foregroundStyle(Theme.C.muted)
            HStack(alignment: .firstTextBaseline, spacing: 3) {
                RollingNumber(value, font: .bangers(28, relativeTo: .title2))
                Text(unit).font(.inter(12, .heavy)).foregroundStyle(Theme.C.muted)
            }
            if !spark.isEmpty { Sparkline(spark) }
        }
        .padding(12).frame(maxWidth: .infinity, alignment: .leading).panel(shadow: 3)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(title) \(value) \(unit == "kt" ? "knots" : "feet")")
    }
}
