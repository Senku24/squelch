import XCTest
@testable import SquelchCore

final class BackoffTests: XCTestCase {
    func testSequenceCapsAt30() {
        var b = Backoff()
        XCTAssertEqual((0..<7).map { _ in b.next() }, [1, 2, 4, 8, 16, 30, 30])
        b.reset(); XCTAssertEqual(b.next(), 1)
    }
}

final class DeepLinkTests: XCTestCase {
    let host = "squelch.example"
    func testSchemeLinks() {
        XCTAssertEqual(DeepLink.parse(URL(string: "squelch://feed/abc-123")!, webHost: host), .feed("abc-123"))
        XCTAssertEqual(DeepLink.parse(URL(string: "squelch://event/e1")!, webHost: host), .event("e1"))
        XCTAssertEqual(DeepLink.parse(URL(string: "squelch://clip/xyz")!, webHost: host), .clip("xyz"))
        XCTAssertEqual(DeepLink.parse(URL(string: "squelch://airport/ksfo")!, webHost: host), .airport("KSFO"))
        XCTAssertEqual(DeepLink.parse(URL(string: "squelch://aircraft/A0B1C2")!, webHost: host), .aircraft("a0b1c2"))
    }
    func testUniversalLinks() {
        XCTAssertEqual(DeepLink.parse(URL(string: "https://squelch.example/c/xyz")!, webHost: host), .clip("xyz"))
        XCTAssertEqual(DeepLink.parse(URL(string: "https://squelch.example/e/e1")!, webHost: host), .event("e1"))
        XCTAssertEqual(DeepLink.parse(URL(string: "https://squelch.example/a/KJFK")!, webHost: host), .airport("KJFK"))
        XCTAssertNil(DeepLink.parse(URL(string: "https://evil.example/c/xyz")!, webHost: host))
        XCTAssertNil(DeepLink.parse(URL(string: "squelch://feed/../../x")!, webHost: host))
        XCTAssertNil(DeepLink.parse(URL(string: "squelch://airport/TOOLONG")!, webHost: host))
    }
    func testRoundTrip() {
        for l in [DeepLink.feed("f1"), .event("e1"), .clip("c1"), .airport("KSFO")] {
            XCTAssertEqual(DeepLink.parse(l.url(scheme: false, webHost: host), webHost: host), l)
            XCTAssertEqual(DeepLink.parse(l.url(), webHost: host), l)
        }
    }
}

final class FollowLogicTests: XCTestCase {
    func testGapMessage() {
        let d = FollowPresenter.display(state: "gap", feedID: nil, nextFeedID: "n", etaSeconds: 360, toLabel: "Oakland Center", callsign: "UAL 574")
        XCTAssertEqual(d, .gap(message: "No coverage on this leg. We'll pick it up at Oakland Center in about 6 min.", nextFeedID: "n"))
    }

    func testHandoffCaption() {
        XCTAssertEqual(FollowPresenter.handoffCaption(from: "NorCal Approach", to: "SFO Tower 120.5", callsign: "UAL 574"),
                       "NorCal Approach handed UAL 574 to SFO Tower 120.5. We switched with it.")
    }

    func testAutoSwitchNeverMidTransmissionAndWaits2s() {
        var g = AutoSwitchGate()
        let t = Date()
        g.request("tower")
        XCTAssertNil(g.poll(currentFeedID: "app", transmitting: true, now: t))
        XCTAssertNil(g.poll(currentFeedID: "app", transmitting: false, now: t.addingTimeInterval(1)))
        XCTAssertNil(g.poll(currentFeedID: "app", transmitting: false, now: t.addingTimeInterval(2.5)))
        XCTAssertEqual(g.poll(currentFeedID: "app", transmitting: false, now: t.addingTimeInterval(3.1)), "tower")
        XCTAssertNil(g.poll(currentFeedID: "tower", transmitting: false, now: t.addingTimeInterval(4)))
    }

    func testFreeFollowTimerFiresOnceAfter120s() {
        let t = Date()
        var timer = FreeFollowTimer(limitSeconds: 120, startedAt: t)
        XCTAssertFalse(timer.shouldShowPaywall(now: t.addingTimeInterval(119)))
        XCTAssertTrue(timer.shouldShowPaywall(now: t.addingTimeInterval(120)))
        XCTAssertFalse(timer.shouldShowPaywall(now: t.addingTimeInterval(200)))
        var premium = FreeFollowTimer(limitSeconds: nil, startedAt: t)
        XCTAssertFalse(premium.shouldShowPaywall(now: t.addingTimeInterval(9999)))
    }
}

final class TrackAndReplayTests: XCTestCase {
    func testInterpolatesBetweenFixesWithShortestHeading() {
        var s = TrackStore(); s.renderDelay = 0
        let t0 = Date()
        s.ingest(WsPositions(subId: "s", t: "", aircraft: [WsPositionAircraft(icao24: "a", lat: 0, lon: 0, trackDeg: 350, onGround: false)]), receivedAt: t0)
        s.ingest(WsPositions(subId: "s", t: "", aircraft: [WsPositionAircraft(icao24: "a", lat: 1, lon: 1, trackDeg: 10, onGround: false)]), receivedAt: t0.addingTimeInterval(1))
        let r = s.render("a", at: t0.addingTimeInterval(0.5))!
        XCTAssertEqual(r.coordinate.lat, 0.5, accuracy: 1e-9)
        XCTAssertTrue(r.heading < 1 || r.heading > 359, "heading \(r.heading)")
    }

    func testDropsStaleAircraft() {
        var s = TrackStore()
        let t0 = Date()
        s.ingest(WsPositions(subId: "s", t: "", aircraft: [WsPositionAircraft(icao24: "a", lat: 0, lon: 0, onGround: true)]), receivedAt: t0)
        s.ingest(WsPositions(subId: "s", t: "", aircraft: [WsPositionAircraft(icao24: "b", lat: 0, lon: 0, onGround: true)]), receivedAt: t0.addingTimeInterval(31))
        XCTAssertEqual(s.icaos, ["b"])
    }

    func testReplayAlignment() {
        let from = Fixtures.now.addingTimeInterval(-600), to = Fixtures.now.addingTimeInterval(-300)
        let tracks = [PositionTrack(icao24: "a1b2c3", callsign: "SKW5512", points: (0..<30).map { i in
            Position(t: ISO8601.string(from.addingTimeInterval(Double(i * 10))), lat: Double(i), lon: 0, trackDeg: 90, onGround: false) })]
        let tl = ReplayTimeline(from: from, to: to, transmissions: Fixtures.history().transmissions!, tracks: tracks)
        XCTAssertEqual(tl.capsules.count, 3)
        XCTAssertEqual(tl.activeTransmission(at: 21)?.id, "r1")
        XCTAssertNil(tl.activeTransmission(at: 26))
        XCTAssertEqual(tl.aircraft(at: 25).first!.lat, 2.5, accuracy: 1e-6)
        XCTAssertEqual(tl.balloons(at: 26).map(\.id), ["r1"])   // lingers after it ends
        XCTAssertEqual(tl.balloons(at: 31).map(\.id), ["r2"])
        XCTAssertEqual(tl.balloons(at: 41).map(\.id), ["r3"])
    }
}

final class FormatterTests: XCTestCase {
    func testFormats() {
        XCTAssertEqual(Formatters.frequency("120.500"), "120.5")
        XCTAssertEqual(Formatters.frequency("121.775"), "121.775")
        XCTAssertEqual(Formatters.airportCode("KSFO"), "SFO")
        XCTAssertEqual(Formatters.airportCode("CYYZ"), "YYZ")
        XCTAssertEqual(Formatters.airportCode("VABB"), "VABB")
        XCTAssertEqual(Formatters.callsign("UAL574"), "UAL 574")
        XCTAssertEqual(Formatters.callsign("N37513"), "N37513")
        XCTAssertEqual(Formatters.count(12408), "12,408")
        XCTAssertEqual(Fixtures.birdStrike.metadataLine(now: Fixtures.now), "SFO · 8 min ago · 12,408 views")
    }

    func testRollingDigitsAlignRight() {
        let (o, n) = RollingDigits.aligned(old: "999", new: "1,000")
        XCTAssertEqual(n.count, 5); XCTAssertEqual(o.count, 5)
        XCTAssertNil(o[0])
    }

    func testQuietHoursCrossMidnight() {
        let w = QuietWindow(start: "22:00", end: "07:00")!
        var cal = Calendar(identifier: .gregorian); cal.timeZone = TimeZone(identifier: "UTC")!
        func at(_ h: Int) -> Date { cal.date(from: DateComponents(year: 2026, month: 12, day: 11, hour: h))! }
        XCTAssertTrue(w.contains(at(23), calendar: cal))
        XCTAssertTrue(w.contains(at(3), calendar: cal))
        XCTAssertFalse(w.contains(at(12), calendar: cal))
    }

    func testCarRule() {
        XCTAssertFalse(CarPlaybackPolicy.mayAutoResume(routeIsCar: true, startedInCar: false, userInitiated: false))
        XCTAssertTrue(CarPlaybackPolicy.mayAutoResume(routeIsCar: true, startedInCar: true, userInitiated: false))
        XCTAssertTrue(CarPlaybackPolicy.mayAutoResume(routeIsCar: true, startedInCar: false, userInitiated: true))
    }

    func testRecentSearches() {
        XCTAssertEqual(RecentSearches.adding("sfo", to: ["SFO", "JFK"]), ["sfo", "JFK"])
    }

    func testListeningTrackerSkipsShortSessions() {
        var t = ListeningTracker(); let d = Date()
        t.start(feedID: "f", at: d); t.stop(at: d.addingTimeInterval(3))
        XCTAssertTrue(t.pending.isEmpty)
        t.start(feedID: "f", at: d); t.stop(at: d.addingTimeInterval(300))
        XCTAssertEqual(t.pending.count, 1)
    }
}
