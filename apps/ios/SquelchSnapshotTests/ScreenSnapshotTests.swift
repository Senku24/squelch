import XCTest
import SwiftUI
import SnapshotTesting
@testable import SquelchUI
@testable import SquelchCore

/// Pixel snapshots of key screens with fixture data on the iOS simulator (iPhone 15 size).
/// References are NOT recorded in the repo yet: run once with `SNAPSHOT_RECORD=1` set in the scheme
/// environment, review the PNGs in __Snapshots__/, then commit them.
@MainActor
final class ScreenSnapshotTests: XCTestCase {
    override func invokeTest() {
        withSnapshotTesting(record: ProcessInfo.processInfo.environment["SNAPSHOT_RECORD"] == "1" ? .all : .missing) { super.invokeTest() }
    }

    private func host<V: View>(_ view: V, app: AppModel, dynamicType: DynamicTypeSize = .large) -> UIViewController {
        let vc = UIHostingController(rootView: view.environment(app).environment(\.dynamicTypeSize, dynamicType))
        vc.overrideUserInterfaceStyle = .dark
        return vc
    }

    func testPaywallFree() {
        let app = AppModel(deps: .preview(tier: .free))
        let vm = PaywallViewModel(app: app, trigger: .goLive(feedLabel: "JFK Tower"))
        assertSnapshot(of: host(PaywallView(model: vm), app: app), as: .image(on: .iPhone13))
    }

    func testHomePremium() {
        let app = AppModel(deps: .preview(tier: .premium))
        assertSnapshot(of: host(HomeView(model: HomeViewModel(app: app)), app: app), as: .image(on: .iPhone13))
    }

    func testIndiaEditionHome() {
        let app = AppModel(deps: .preview(edition: .IN))
        assertSnapshot(of: host(EditionHomeView(model: EditionHomeViewModel(app: app)), app: app), as: .image(on: .iPhone13))
    }

    func testBalloonAccessibilitySize() {
        let app = AppModel(deps: .preview())
        let view = SpeechBalloonView(speaker: "SFO Tower", text: "United 574, runway 28L, cleared to land.", dot: Theme.C.cyan)
            .padding().background(Theme.C.base)
        assertSnapshot(of: host(view, app: app, dynamicType: .accessibility3), as: .image(on: .iPhone13))
    }
}
