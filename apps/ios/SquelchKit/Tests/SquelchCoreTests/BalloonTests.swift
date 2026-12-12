import XCTest
import CoreGraphics
@testable import SquelchCore

final class HighlightRulesTests: XCTestCase {
    let h = Fixtures.pilotHighlight

    func testAnchorsOnlyToNamedVisibleAircraftForSameTransmission() {
        XCTAssertEqual(HighlightRules.anchor(role: .pilot, highlight: h, transmissionID: "tx-pilot-1", visibleAircraft: ["a0b1c2"]), .aircraft("a0b1c2"))
        XCTAssertEqual(HighlightRules.anchor(role: .pilot, highlight: h, transmissionID: "tx-other", visibleAircraft: ["a0b1c2"]), .floating)
        XCTAssertEqual(HighlightRules.anchor(role: .pilot, highlight: h, transmissionID: "tx-pilot-1", visibleAircraft: []), .floating)
        XCTAssertEqual(HighlightRules.anchor(role: .atc, highlight: h, transmissionID: "tx-pilot-1", visibleAircraft: ["a0b1c2"]), .tower)
        var ended = h; ended.state = "ended"
        XCTAssertEqual(HighlightRules.anchor(role: .pilot, highlight: ended, transmissionID: "tx-pilot-1", visibleAircraft: ["a0b1c2"]), .floating)
        XCTAssertNil(HighlightRules.haloAircraft(ended, visibleAircraft: ["a0b1c2"]))
    }
}

final class BalloonBoardTests: XCTestCase {
    func testOneAtcAndOnePilotPreviousFades() {
        var b = BalloonBoard()
        b.apply(caption: Fixtures.atcCaption)
        b.apply(caption: Fixtures.pilotCaption)
        XCTAssertEqual(b.visible.count, 2)
        var next = Fixtures.atcCaption; next.transmissionId = "tx-atc-2"
        b.apply(caption: next)
        XCTAssertEqual(b.atc?.transmissionID, "tx-atc-2")
        XCTAssertEqual(b.fading.map(\.transmissionID), ["tx-atc-1"])
    }

    func testFinalReplacesPartialAndLatePartialIgnored() {
        var b = BalloonBoard()
        var p = Fixtures.pilotCaption
        b.apply(caption: p)
        p.final = true; p.words = Fixtures.words("Cleared to land 28L United 574")
        b.apply(caption: p)
        XCTAssertEqual(b.pilot?.text, "Cleared to land 28L United 574")
        var late = Fixtures.pilotCaption; late.words = Fixtures.words("garbage")
        b.apply(caption: late)
        XCTAssertEqual(b.pilot?.text, "Cleared to land 28L United 574")
    }

    func testWordRevealFollowsPlaybackClock() {
        var b = BalloonBoard(); b.apply(caption: Fixtures.atcCaption)
        let balloon = b.atc!
        XCTAssertEqual(balloon.visibleWordCount(playbackDate: balloon.startTs.addingTimeInterval(0.3), reduceMotion: false), 2)
        XCTAssertEqual(balloon.visibleWordCount(playbackDate: balloon.startTs.addingTimeInterval(0.3), reduceMotion: true), balloon.words.count)
    }

    func testCaptionsLaggingAndTransmitting() {
        var b = BalloonBoard()
        let t0 = Date()
        b.apply(highlight: WsHighlight(transmissionId: "x", feedId: "f", icao24: nil, score: 0.2, state: "transmitting"), now: t0)
        XCTAssertTrue(b.isTransmitting(now: t0))
        XCTAssertFalse(b.captionsLagging(now: t0.addingTimeInterval(1)))
        XCTAssertTrue(b.captionsLagging(now: t0.addingTimeInterval(3)))
    }

    func testFreePlaceholderShowsDots() {
        var b = BalloonBoard()
        b.applyPlaceholder(highlight: Fixtures.pilotHighlight, speakerLabel: "UAL 574", role: .pilot)
        XCTAssertEqual(b.pilot?.visibleText(playbackDate: nil, reduceMotion: false), "· · ·")
    }
}

final class BalloonLayoutTests: XCTestCase {
    let safe = CGRect(x: 0, y: 70, width: 390, height: 500)
    let size = CGSize(width: 220, height: 70)

    func testFloatingHasNoTailAndSitsAtBottom() {
        let p = BalloonLayout.place(size: size, anchor: nil, in: safe)
        XCTAssertEqual(p.tail, .none)
        XCTAssertEqual(p.origin.y + size.height, safe.maxY - 8, accuracy: 0.5)
    }

    func testStaysInsideSafeArea() {
        for anchor in [CGPoint(x: 5, y: 75), CGPoint(x: 385, y: 560), CGPoint(x: 200, y: 300)] {
            let p = BalloonLayout.place(size: size, anchor: anchor, in: safe)
            XCTAssertTrue(safe.insetBy(dx: 7, dy: 7).contains(CGRect(origin: p.origin, size: size)), "\(anchor)")
        }
    }

    func testTailDirection() {
        XCTAssertEqual(BalloonLayout.place(size: size, anchor: CGPoint(x: 80, y: 400), in: safe).tail, .downLeft)
        XCTAssertEqual(BalloonLayout.place(size: size, anchor: CGPoint(x: 300, y: 400), in: safe).tail, .downRight)
        XCTAssertEqual(BalloonLayout.place(size: size, anchor: CGPoint(x: 100, y: 90), in: safe).tail, .upLeft)
    }
}
