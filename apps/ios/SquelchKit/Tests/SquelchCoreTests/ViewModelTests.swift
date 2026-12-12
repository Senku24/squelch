import XCTest
@testable import SquelchCore

@MainActor
final class ViewModelTests: XCTestCase {
    func testPurchaseUnlocksAndSchedulesDay5Reminder() async {
        let notes = RecordingNotifications()
        let purchases = MockPurchases()
        let app = AppModel(deps: .preview(tier: .free, purchases: purchases, notifications: notes))
        await app.bootstrap()
        XCTAssertFalse(app.policy.isPremium)
        let vm = PaywallViewModel(app: app, trigger: .goLive(feedLabel: "JFK Tower"))
        await vm.load()
        XCTAssertEqual(vm.selected?.product.kind, .annual)
        XCTAssertEqual(vm.timeline?.map(\.title), ["Today", "Day 5", "Day 7"])
        await vm.purchase()
        XCTAssertEqual(vm.phase, .success)
        XCTAssertTrue(app.policy.isPremium)
        XCTAssertEqual(notes.scheduled.count, 1)
    }

    func testPaywallNotShownBeforeOnboardingEnds() async {
        var prefs = UserPreferences(); prefs.onboardingComplete = false
        let app = AppModel(deps: .preview(prefs: prefs))
        app.presentPaywall(.download)
        XCTAssertNil(app.router.paywall)
        app.completeOnboarding()
        app.presentPaywall(.download)
        XCTAssertNotNil(app.router.paywall)
    }

    func testOnboardingStartListeningPlaysWithoutPaywall() async {
        var prefs = UserPreferences(); prefs.onboardingComplete = false
        let app = AppModel(deps: .preview(prefs: prefs))
        await app.bootstrap()
        let vm = OnboardingViewModel(app: app)
        await vm.load()
        await vm.startListening()
        XCTAssertEqual(app.nowPlaying.feed?.id, Fixtures.sfoTower.id)
        XCTAssertNil(app.router.paywall)
        XCTAssertEqual(vm.step, .notifications)
    }

    func testSearchDebounces() async throws {
        let api = MockAPIClient()
        let app = AppModel(deps: .preview(api: api))
        let vm = SearchViewModel(app: app)
        vm.debounce = 0.05
        vm.query = "SF"; vm.query = "SFO"
        try await Task.sleep(nanoseconds: 200_000_000)
        XCTAssertEqual(api.calls.filter { $0.hasPrefix("search:") }, ["search:SFO"])
        XCTAssertEqual(vm.state, .loaded)
    }

    func testFreeTierBalloonsAreDotsAndHighlightNullHasNoAnchor() async {
        let app = AppModel(deps: .preview(tier: .free))
        await app.bootstrap()
        await app.nowPlaying.play(Fixtures.sfoTower)
        app.dispatch(.highlight(WsHighlight(transmissionId: "t9", feedId: Fixtures.sfoTower.id, icao24: nil, score: 0.3, state: "transmitting")))
        let b = app.nowPlaying.board.visible.first
        XCTAssertEqual(b?.isPlaceholder, true)
        let vm = PlayerViewModel(app: app, feedID: Fixtures.sfoTower.id)
        XCTAssertEqual(vm.anchoredBalloons().first?.1, .floating)
        XCTAssertNil(vm.haloICAO)
    }

    func testUKEditionHasNoAudio() async {
        let app = AppModel(deps: .preview(edition: .UK))
        await app.bootstrap()
        XCTAssertFalse(app.edition.isAudioEdition)
        XCTAssertFalse(PlayerViewModel(app: app, feedID: "x").audioAvailable)
    }
}
