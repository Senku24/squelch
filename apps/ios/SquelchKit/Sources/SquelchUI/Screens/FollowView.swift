import SwiftUI
import SquelchCore

public struct FollowView: View {
    @State var model: FollowViewModel
    @State private var sheetHeight: CGFloat = 300
    public init(model: FollowViewModel) { _model = State(initialValue: model) }

    public var body: some View {
        ZStack(alignment: .top) {
            NightMapView(scene: model.map, balloons: balloons, haloICAO: model.icao24, playbackDate: model.app.nowPlaying.player.playbackDate,
                         bottomInset: sheetHeight, topInset: 120, showsCaptionText: model.app.policy.showsCaptionText,
                         onTapAircraft: { icao in if icao != model.icao24 { model.app.router.present(.aircraft(icao24: icao)) } },
                         onTick: { model.tick(sheetHeight: sheetHeight, now: $0) })
            header
        }
        .overlay(alignment: .bottom) {
            sheet.background(GeometryReader { g in Color.clear.onAppear { sheetHeight = g.size.height }.onChange(of: g.size.height) { _, h in sheetHeight = h } })
        }
        .background(Theme.C.Map.water.ignoresSafeArea())
        .task { await model.start() }
        .onDisappear { model.stop() }
    }

    /// Balloons from the followed aircraft (violet dot) and ATC balloons addressed to it.
    var balloons: [(Balloon, BalloonAnchor)] {
        let np = model.app.nowPlaying
        return np.board.visible.map { b in
            (b, HighlightRules.anchor(role: b.role, highlight: np.board.highlight, transmissionID: b.transmissionID, visibleAircraft: model.map.visibleICAOs))
        }
    }

    var header: some View {
        VStack(spacing: 10) {
            HStack(spacing: 10) {
                IconButton(.back, label: "Back") { model.app.router.pop() }
                Text("Following \(model.callsign)").font(.inter(14, .heavy)).foregroundStyle(Theme.C.ink).lineLimit(1)
                    .padding(.horizontal, 12).frame(minHeight: 36).panel(fill: Theme.C.violetTint, radius: 10, shadow: 2)
                if model.app.edition.isAudioEdition { OnAirPill(model.app.nowPlaying.feedState) }
                Spacer()
            }
            if model.map.userPannedAt != nil {
                Button("Back to \(model.callsign)") { model.returnToAircraft(sheetHeight: sheetHeight) }.buttonStyle(ComicButtonStyle(.violet))
            }
            if let h = model.handoffCaption {
                CaptionBox("Meanwhile…", h).transition(.move(edge: .top).combined(with: .opacity))
            }
            switch model.display {
            case .gap(let m, _): CaptionBox("Heads up…", m)
            case .lost(let m): CaptionBox("Heads up…", m)
            default: EmptyView()
            }
        }
        .animation(Theme.Motion.spring, value: model.handoffCaption)
        .padding(.horizontal, Theme.Space.gutter).padding(.top, 8)
    }

    var sheet: some View {
        SheetContainer {
            if case .landed(let m) = model.display {
                CaptionBox("Meanwhile…", m)
                Button("Keep following on Ground") { Task { await model.keepFollowingOnGround() } }.buttonStyle(ComicButtonStyle(.violet))
            }
            HStack(spacing: 12) {
                Text(model.airlineCode.isEmpty ? "✈︎" : model.airlineCode).font(.bangers(22)).foregroundStyle(Theme.C.ink)
                    .frame(width: 48, height: 48).panel(fill: Theme.C.violetTint, radius: 10, shadow: 2).accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 1) {
                    Text(model.callsign).font(.bangers(30)).foregroundStyle(Theme.C.ink)
                    Text(model.aircraft?.routeLine ?? "").font(.inter(12, .semibold)).foregroundStyle(Theme.C.muted).lineLimit(1)
                }
                Spacer()
                Toggle("Following", isOn: Binding(get: { model.isFollowing }, set: { v in Task { await model.setFollowing(v) } }))
                    .labelsHidden().tint(Theme.C.violet)
                    .accessibilityLabel("Following")
            }
            HStack(spacing: 12) {
                StatBox(title: "Ground speed", value: Formatters.count(model.groundSpeed), unit: "kt", spark: model.groundSpeeds)
                StatBox(title: "Altitude", value: Formatters.count(model.altitude), unit: "ft", spark: model.altitudes)
            }
            if let s = model.summaryLine {
                HStack(alignment: .firstTextBaseline) {
                    Text(s).font(.sqBody).foregroundStyle(Theme.C.ink)
                    Spacer()
                    if let age = model.summaryAge { Text(age).font(.sqMeta).foregroundStyle(Theme.C.muted) }
                }
            }
            HStack(spacing: 10) {
                if let label = model.app.nowPlaying.feed?.displayTitle {
                    Text(label).font(.inter(14, .heavy)).foregroundStyle(Theme.C.ink)
                    Waveform(playing: model.app.nowPlaying.playback == .playing)
                } else if !model.app.edition.isAudioEdition {
                    Text("Follow without audio in your edition").font(.inter(13, .semibold)).foregroundStyle(Theme.C.muted)
                }
                Spacer()
                Button { model.openFlightLog() } label: {
                    HStack { if !model.app.policy.isPremium { Image(systemName: "lock.fill") }; Text("Flight log") }
                }.buttonStyle(ComicButtonStyle(.secondary))
            }
            if case .failed(let m) = model.state { RetryPanel(.failed(m)) { Task { await model.start() } } }
        }
    }
}
