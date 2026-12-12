import XCTest
@testable import SquelchCore

final class PaywallRulesTests: XCTestCase {
    let us = Locale(identifier: "en_US")

    func testNoWeeklyPlanAndOrder() {
        let o = PaywallRules.options(from: Fixtures.products, locale: us)
        XCTAssertEqual(o.map(\.product.kind), [.annual, .monthly, .flightPass])
        XCTAssertFalse(o.contains { $0.product.kind == .weekly })
    }

    func testAnnualPreselectedWithPerMonth() {
        let o = PaywallRules.options(from: Fixtures.products, locale: us)
        let sel = PaywallRules.preselected(o)
        XCTAssertEqual(sel?.product.kind, .annual)
        XCTAssertEqual(sel?.subtitle, "Works out to $4.17 a month")
        XCTAssertEqual(sel?.badge, "Best value")
    }

    func testTrialTimelineTodayDay5Day7WithPrice() {
        let t = PaywallRules.trialTimeline(for: Fixtures.products[0])!
        XCTAssertEqual(t.map(\.title), ["Today", "Day 5", "Day 7"])
        XCTAssertEqual(t[2].detail, "$49.99 billed unless you cancel")
        XCTAssertEqual(PaywallRules.ctaTitle(for: Fixtures.products[0]), "Start my free week")
    }

    func testFlightPassHasNoTimeline() {
        XCTAssertNil(PaywallRules.trialTimeline(for: Fixtures.products[2]))
        XCTAssertEqual(PaywallRules.ctaTitle(for: Fixtures.products[2]), "Buy flight pass for $1.99")
        XCTAssertTrue(PaywallRules.flightPassNote.contains("Nothing renews"))
    }

    func testNeverBeforeOnboardingOrOnLaunch() {
        XCTAssertFalse(PaywallRules.canPresent(onboardingComplete: false))
        XCTAssertFalse(PaywallRules.canPresent(onboardingComplete: true, isLaunch: true))
        XCTAssertTrue(PaywallRules.canPresent(onboardingComplete: true))
    }

    func testDay5Reminder() {
        let start = Date(timeIntervalSince1970: 1_800_000_000)
        let d = TrialReminder.fireDate(purchaseDate: start, trialDays: 7, calendar: Calendar(identifier: .gregorian))
        XCTAssertEqual(d.timeIntervalSince(start), 5 * 86_400, accuracy: 3600)
    }

    func testCopyHasNoExclamationMarks() {
        let all = [PaywallRules.headline, PaywallRules.flightPassNote] + PaywallRules.options(from: Fixtures.products, locale: us).map(\.subtitle)
        XCTAssertFalse(all.contains { $0.contains("!") })
    }
}

final class TierPolicyTests: XCTestCase {
    func testFreeRealtimeOnlyOnHomeFeed() {
        let p = TierPolicy(tier: .free, homeFeedID: "home")
        XCTAssertTrue(p.isRealtime(feedID: "home"))
        XCTAssertFalse(p.isRealtime(feedID: "other"))
        XCTAssertFalse(p.showsCaptionText)
        XCTAssertEqual(p.followLimitSeconds, 120)
        XCTAssertTrue(p.canOpenLesson(LessonSummary(ordinal: 2, free: false)))
        XCTAssertFalse(p.canOpenLesson(LessonSummary(ordinal: 3, free: false)))
    }

    func testPremium() {
        let p = TierPolicy(tier: .premium, product: "annual")
        XCTAssertTrue(p.isRealtime(feedID: "x"))
        XCTAssertNil(p.followLimitSeconds)
        XCTAssertEqual(p.rewindDays, 30)
    }

    func testUKAndIndiaNeverGetAudioEvenIfFlagSaysSo() {
        XCTAssertFalse(EditionPolicy(edition: .UK, localAudioAvailable: true).localAudioAvailable)
        XCTAssertFalse(EditionPolicy(edition: .IN, localAudioAvailable: true).localAudioAvailable)
        XCTAssertTrue(EditionPolicy(edition: .US).localAudioAvailable)
        XCTAssertTrue(EditionPolicy(edition: .IN).lawNotice.contains("no live Indian audio"))
    }
}
