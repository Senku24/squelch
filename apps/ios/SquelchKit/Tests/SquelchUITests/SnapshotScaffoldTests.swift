import XCTest
import SwiftUI
@testable import SquelchUI
@testable import SquelchCore

/// Render smoke tests on macOS: every screen builds its view tree with fixture data in free and premium states.
/// Pixel snapshot tests (swift-snapshot-testing) live in apps/ios/SquelchSnapshotTests and run on the iOS simulator.
@MainActor
final class ScreenRenderTests: XCTestCase {
    func render<V: View>(_ v: V, size: CGSize = CGSize(width: 390, height: 844)) {
        let r = ImageRenderer(content: v.frame(width: size.width, height: size.height))
        r.scale = 1
        XCTAssertNotNil(r.cgImage)
    }

    func testScreensRender() {
        for tier in [Tier.free, .premium] {
            let app = AppModel(deps: .preview(tier: tier))
            render(HomeView(model: HomeViewModel(app: app)).environment(app))
            render(PaywallView(model: PaywallViewModel(app: app, trigger: .follow(callsign: "UAL 574"))).environment(app))
            render(SearchView(model: SearchViewModel(app: app)).environment(app))
            render(LogbookView(model: LogbookViewModel(app: app)).environment(app))
            render(PlayerView(model: PlayerViewModel(app: app, feedID: Fixtures.sfoTower.id)).environment(app))
        }
        let uk = AppModel(deps: .preview(edition: .IN))
        render(EditionHomeView(model: EditionHomeViewModel(app: uk)).environment(uk))
    }

    func testComponentsRender() {
        render(VStack {
            SpeechBalloonView(speaker: "SFO Tower", text: "United 574, cleared to land.", dot: Theme.C.cyan)
            CaptionBox("Meanwhile…", "NorCal Approach handed UAL 574 to SFO Tower 120.5.")
            BurstSticker()
            OnAirPill(.live); OnAirPill(.degraded); OnAirPill(.offline)
            PlanCard(PaywallRules.options(from: Fixtures.products)[0], selected: true)
            TrialTimelineView(PaywallRules.trialTimeline(for: Fixtures.products[0])!)
        }.padding().background(Theme.C.base))
    }
}
