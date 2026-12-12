import SwiftUI
import SquelchCore

extension View {
    /// Hides the system navigation bar (screens draw their own comic headers).
    @ViewBuilder func hideSystemNavBar() -> some View {
        #if os(iOS)
        self.toolbar(.hidden, for: .navigationBar)
        #else
        self
        #endif
    }

    func screenBackground() -> some View {
        background(Theme.C.base.ignoresSafeArea())
    }
}

/// App root: Home feed (or the UK/IN edition home) with pushed screens, modal sheets, paywall and the persistent mini player.
public struct RootView: View {
    @Bindable var app: AppModel
    @Environment(\.scenePhase) private var scenePhase

    public init(app: AppModel) { self.app = app }

    public var body: some View {
        Group {
            if !app.isBootstrapped {
                SplashView()
            } else if !app.prefs.onboardingComplete {
                NavigationStack(path: Bindable(app.router).path) {
                    OnboardingView(model: OnboardingViewModel(app: app))
                        .navigationDestination(for: Route.self) { destination($0) }
                }
            } else {
                NavigationStack(path: Bindable(app.router).path) {
                    Group {
                        if app.edition.isAudioEdition { HomeView(model: HomeViewModel(app: app)) }
                        else { EditionHomeView(model: EditionHomeViewModel(app: app)) }
                    }
                    .navigationDestination(for: Route.self) { destination($0) }
                }
            }
        }
        .environment(app)
        .environment(\.captionScale, app.prefs.captionTextSize.scale)
        .environment(\.highContrast, app.prefs.highContrast)
        .safeAreaInset(edge: .bottom, spacing: 0) {
            if showsMiniPlayer { MiniPlayerBar(app: app).transition(.move(edge: .bottom)) }
        }
        .overlay(alignment: .top) {
            VStack(spacing: 8) {
                if app.isOffline { CaptionBox("Heads up…", "You're offline. We'll reconnect when you're back.").padding(.horizontal, Theme.Space.gutter) }
                if let t = app.toast {
                    ToastView(t).transition(.move(edge: .top).combined(with: .opacity))
                        .task(id: t.id) { try? await Task.sleep(nanoseconds: 3_000_000_000); if app.toast?.id == t.id { app.toast = nil } }
                        .onTapGesture { app.toast = nil }
                }
            }
            .animation(Theme.Motion.spring, value: app.toast)
        }
        .sheet(item: Bindable(app.router).sheet) { sheet in
            sheetView(sheet).environment(app)
        }
        .sheet(item: Bindable(app.router).paywall) { req in
            PaywallView(model: PaywallViewModel(app: app, trigger: req.trigger))
                .environment(app)
                .interactiveDismissDisabled(false)
        }
        .onOpenURL { app.open(url: $0) }
        .preferredColorScheme(.dark)
        .tint(Theme.C.cyan)
    }

    private var showsMiniPlayer: Bool {
        guard app.nowPlaying.isActive else { return false }
        if case .player = app.router.path.last { return false }
        if case .follow = app.router.path.last { return false }
        if case .replay = app.router.path.last { return false }
        return app.prefs.onboardingComplete
    }

    @ViewBuilder
    func destination(_ r: Route) -> some View {
        Group {
            switch r {
            case .player(let id): PlayerView(model: PlayerViewModel(app: app, feedID: id))
            case .mapOnly(let icao): PlayerView(model: PlayerViewModel(app: app, feedID: nil, airportICAO: icao))
            case .follow(let icao): FollowView(model: FollowViewModel(app: app, icao24: icao))
            case .replay(let t): ReplayView(model: ReplayViewModel(app: app, target: t))
            case .logbook: LogbookView(model: LogbookViewModel(app: app))
            case .lessons: LessonsView(model: LessonsViewModel(app: app))
            case .lesson(let id): LessonPlayerView(model: LessonPlayerViewModel(app: app, lessonID: id))
            case .flightLog(let icao, let cs): TranscriptView(model: TranscriptViewModel(app: app, source: .aircraft(icao)), title: "Flight log · \(cs)")
            case .alertHistory: AlertHistoryView(model: HomeViewModel(app: app))
            case .airportRequest(let q): AirportRequestView(model: AirportRequestViewModel(app: app, prefill: q))
            case .about: AboutView()
            }
        }
        .hideSystemNavBar()
        .environment(app)
    }

    @ViewBuilder
    func sheetView(_ s: Sheet) -> some View {
        switch s {
        case .search: SearchView(model: SearchViewModel(app: app))
        case .settings: SettingsView(model: SettingsViewModel(app: app))
        case .aircraft(let icao): AircraftSheet(model: AircraftSheetViewModel(app: app, icao24: icao)).presentationDetents([.medium, .large])
        case .transcript(let f): TranscriptView(model: TranscriptViewModel(app: app, source: .feed(f)), title: "Transcript").presentationDetents([.large])
        case .stamp(let id): StampDetailSheet(stampID: id).presentationDetents([.medium])
        case .clip(let slug): ClipView(model: ClipViewModel(app: app, slug: slug)).presentationDetents([.medium])
        }
    }
}

struct SplashView: View {
    var body: some View {
        VStack(spacing: 12) {
            Text(APP_NAME.uppercased()).font(.sqDisplay).foregroundStyle(Theme.C.onBase).inkTextShadow()
            ProgressView().tint(Theme.C.cyan)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .screenBackground()
        .accessibilityElement(children: .combine)
        .accessibilityLabel("\(APP_NAME), loading")
    }
}

/// Paper mini player shown on every screen while audio plays.
public struct MiniPlayerBar: View {
    let app: AppModel
    public init(app: AppModel) { self.app = app }
    public var body: some View {
        let np = app.nowPlaying
        HStack(spacing: 12) {
            PlayButton(playing: np.isPlaying, size: 40) { np.togglePlayPause() }
            VStack(alignment: .leading, spacing: 2) {
                Text(np.feed?.displayTitle ?? "").font(.inter(14, .heavy)).foregroundStyle(Theme.C.ink).lineLimit(1)
                Text(np.miniPlayerLine).font(.inter(12, .semibold)).foregroundStyle(Theme.C.muted).lineLimit(1)
            }
            Spacer(minLength: 4)
            Waveform(playing: np.playback == .playing)
        }
        .padding(.horizontal, 12).padding(.vertical, 8)
        .panel()
        .padding(.horizontal, Theme.Space.gutter).padding(.bottom, 6)
        .contentShape(Rectangle())
        .onTapGesture { if let f = np.feed { app.router.push(.player(feedID: f.id)) } }
        .accessibilityElement(children: .contain)
        .accessibilityLabel("Now playing \(np.feed?.displayTitle ?? "")")
    }
}
