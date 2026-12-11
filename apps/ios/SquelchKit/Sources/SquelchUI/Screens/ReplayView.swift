import SwiftUI
import SquelchCore

public struct ReplayView: View {
    @State var model: ReplayViewModel
    @State private var sheetHeight: CGFloat = 230
    public init(model: ReplayViewModel) { _model = State(initialValue: model) }

    public var body: some View {
        ZStack(alignment: .top) {
            NightMapView(scene: model.map, balloons: model.balloons(), haloICAO: model.haloICAO, playbackDate: model.playbackDate,
                         bottomInset: sheetHeight, topInset: 150, showsCaptionText: true,
                         onTapAircraft: { model.app.router.present(.aircraft(icao24: $0)) },
                         onTick: { model.tick(now: $0) })
            VStack(alignment: .leading, spacing: 10) {
                HStack(alignment: .top) {
                    IconButton(.back, label: "Back") { model.app.router.pop() }
                    if model.isEmergency { BurstSticker() }
                    Spacer()
                }
                topPanel
            }
            .padding(.horizontal, Theme.Space.gutter).padding(.top, 8)
        }
        .overlay(alignment: .bottom) {
            sheet.background(GeometryReader { g in Color.clear.onAppear { sheetHeight = g.size.height }.onChange(of: g.size.height) { _, h in sheetHeight = h } })
        }
        .background(Theme.C.Map.water.ignoresSafeArea())
        .task { await model.load() }
        .onDisappear { model.onDisappear() }
    }

    var topPanel: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(model.headerLine).font(.sqMeta).foregroundStyle(Theme.C.muted)
            if let t = model.event?.title { Text(t).font(.inter(16, .heavy)).foregroundStyle(Theme.C.ink).fixedSize(horizontal: false, vertical: true) }
            HStack {
                if let q = model.quotaChip {
                    Text(q).font(.inter(11, .heavy)).foregroundStyle(Theme.C.ink).padding(.horizontal, 8).padding(.vertical, 3)
                        .background(Capsule().fill(Theme.C.goldTint)).overlay(Capsule().strokeBorder(Theme.C.ink, lineWidth: 1.5))
                }
                Spacer()
                Button("Back to live") { model.backToLive() }.buttonStyle(ComicButtonStyle(.secondary))
            }
        }
        .padding(12).panel()
    }

    @ViewBuilder var sheet: some View {
        SheetContainer {
            switch model.problem {
            case .quotaUsed:
                CaptionBox("Heads up…", "You've used today's 3 free replays.")
                Button("See Premium") { model.app.presentPaywall(.replayQuota) }.buttonStyle(ComicButtonStyle(.primary))
            case .outsideWindow:
                CaptionBox("Heads up…", "Annual members can rewind 30 days.")
                Button("See Premium") { model.app.presentPaywall(.tierWindow) }.buttonStyle(ComicButtonStyle(.primary))
            case .audioExpired:
                CaptionBox("Heads up…", "This clip is older than 30 days.")
            case .none:
                if let tl = model.timeline { controls(tl) }
                else if model.state == .loading || model.state == .idle { SkeletonPanel(height: 80) }
                else { RetryPanel(model.state) { Task { await model.load() } } }
            }
        }
    }

    @ViewBuilder func controls(_ tl: ReplayTimeline) -> some View {
        TimelineStrip(timeline: tl, playhead: model.playhead,
                      onScrub: { model.beginScrub(); model.playhead = $0 }, onEnd: { model.endScrub(at: $0) }, onTap: { model.jump(to: $0) })
        HStack {
            Text(Formatters.clock(0)).font(.inter(11, .heavy)).monospacedDigit()
            Spacer()
            RollingNumber(Formatters.clock(model.playhead), font: .inter(12, .heavy), color: Theme.C.red)
            Spacer()
            Text(Formatters.clock(tl.duration)).font(.inter(11, .heavy)).monospacedDigit()
        }
        .foregroundStyle(Theme.C.muted)
        HStack(spacing: 12) {
            IconButton(.back15, label: "Back 15 seconds") { model.skip(-15) }
            PlayButton(playing: model.isPlaying) { model.togglePlay() }
            IconButton(.fwd15, label: "Forward 15 seconds") { model.skip(15) }
            Spacer()
            IconButton(.download, label: model.app.policy.canDownloadClips ? "Download clip" : "Download clip, premium") { model.download() }
            if let url = model.shareURL {
                ShareLink(item: url) { Image(systemName: "square.and.arrow.up").font(.system(size: 18, weight: .bold)).foregroundStyle(Theme.C.ink)
                    .frame(width: 44, height: 44).panel(radius: 12, shadow: 2) }
                    .accessibilityLabel("Share link")
            } else {
                IconButton(.share, label: "Share this moment") { Task { await model.share() } }
            }
        }
    }
}

/// Transmission capsules (ink = ATC, white = pilot) with a red playhead; drag to scrub, tap to jump.
struct TimelineStrip: View {
    let timeline: ReplayTimeline
    let playhead: TimeInterval
    let onScrub: (TimeInterval) -> Void
    let onEnd: (TimeInterval) -> Void
    let onTap: (TimelineCapsule) -> Void

    var body: some View {
        GeometryReader { g in
            let w = g.size.width
            let x: (TimeInterval) -> CGFloat = { CGFloat($0 / timeline.duration) * w }
            ZStack(alignment: .leading) {
                RoundedRectangle(cornerRadius: 8).fill(Theme.C.wellTrack)
                ForEach(timeline.capsules) { c in
                    Capsule().fill(c.role == .atc ? Theme.C.ink : .white)
                        .overlay(Capsule().strokeBorder(Theme.C.ink, lineWidth: 1.5))
                        .frame(width: max(6, x(c.end) - x(c.start)), height: 18)
                        .offset(x: x(c.start))
                        .onTapGesture { onTap(c) }
                }
                Rectangle().fill(Theme.C.red).frame(width: 3, height: 40).offset(x: x(playhead) - 1.5)
            }
            .contentShape(Rectangle())
            .gesture(DragGesture(minimumDistance: 0)
                .onChanged { onScrub(timeline.clamp(Double($0.location.x / w) * timeline.duration)) }
                .onEnded { onEnd(timeline.clamp(Double($0.location.x / w) * timeline.duration)) })
        }
        .frame(height: 40)
        .accessibilityElement()
        .accessibilityLabel("Timeline")
        .accessibilityValue(Formatters.clock(playhead))
        .accessibilityAdjustableAction { dir in
            switch dir {
            case .increment: onEnd(timeline.clamp(playhead + 15))
            case .decrement: onEnd(timeline.clamp(playhead - 15))
            @unknown default: break
            }
        }
    }
}

public struct ClipView: View {
    @State var model: ClipViewModel
    public init(model: ClipViewModel) { _model = State(initialValue: model) }
    public var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("Shared clip").font(.sqTitle).foregroundStyle(Theme.C.ink)
            if model.state == .loading { ProgressView() }
            else if model.expired { CaptionBox("Heads up…", "This clip has expired.") }
            else if model.clip != nil {
                HStack {
                    PlayButton(playing: model.playing) { model.togglePlay() }
                    Waveform(playing: model.playing)
                    Spacer()
                    if let s = model.clip?.shareUrl, let u = URL(string: s) { ShareLink(item: u).font(.sqButton) }
                }
            } else { RetryPanel(model.state) { Task { await model.load() } } }
        }
        .padding(Theme.Space.gutter)
        .frame(maxHeight: .infinity, alignment: .top)
        .background(Theme.C.paper.ignoresSafeArea())
        .task { await model.load() }
    }
}
