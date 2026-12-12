import XCTest

/// XCUITest skeletons for docs/ACCEPTANCE.md app scenarios. They run against the app launched with
/// `-UITestFixtures` (fixture API, no network; add `-FreshInstall` to start at onboarding).
/// Skipped until the element labels are checked on a simulator run; then delete the XCTSkip lines.
final class AcceptanceUITests: XCTestCase {
    private func launch() throws -> XCUIApplication {
        let app = XCUIApplication()
        app.launchArguments = ["-UITestFixtures", "-FreshInstall", "-AppleLanguages", "(en)"]
        app.launch()
        return app
    }

    /// B1: first launch → onboarding → "Start listening" plays the nearest tower with no paywall.
    func testB1_FirstListenWithoutPaywall() throws {
        throw XCTSkip("Labels unverified on a simulator yet")
        // let app = try launch()
        // app.buttons["Start listening"].tap()
        // XCTAssertTrue(app.staticTexts["ON AIR"].waitForExistence(timeout: 5))
        // XCTAssertFalse(app.buttons["Close"].exists)
    }

    /// B8: paywall always has a close button, shows price before purchase, shows trial timeline.
    func testB8_PaywallIsFair() throws {
        throw XCTSkip("Labels unverified on a simulator yet")
        // let app = try launch()
        // app.buttons["Go live"].tap()
        // XCTAssertTrue(app.buttons["Close"].exists)
        // XCTAssertTrue(app.staticTexts["Day 5"].exists)
        // XCTAssertTrue(app.staticTexts["Day 7"].exists)
        // XCTAssertFalse(app.staticTexts.containing(NSPredicate(format: "label CONTAINS[c] 'week' AND label CONTAINS[c] '/'")).firstMatch.exists)
    }
}
