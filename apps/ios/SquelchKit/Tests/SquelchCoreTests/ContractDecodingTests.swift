import XCTest
@testable import SquelchCore

final class ContractDecodingTests: XCTestCase {
    static let examples = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
        .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
        .appendingPathComponent("contracts/examples")

    func testEveryServerExampleDecodesToAKnownMessage() throws {
        let files = try FileManager.default.contentsOfDirectory(at: Self.examples, includingPropertiesForKeys: nil).filter { $0.pathExtension == "json" }
        XCTAssertFalse(files.isEmpty)
        for f in files {
            let msg = try JSONDecoder().decode(WsServerMessage.self, from: Data(contentsOf: f))
            if case .unknown(let t) = msg { XCTFail("\(f.lastPathComponent) decoded as unknown type \(t)") }
        }
    }

    func testHighlightNullIcaoMeansNoAnchor() throws {
        let json = #"{"type":"highlight","transmission_id":"t1","feed_id":"f","icao24":null,"score":0.5,"state":"transmitting"}"#
        guard case .highlight(let h) = try JSONDecoder().decode(WsServerMessage.self, from: Data(json.utf8)) else { return XCTFail() }
        XCTAssertNil(h.icao24)
        XCTAssertEqual(HighlightRules.anchor(role: .pilot, highlight: h, transmissionID: "t1", visibleAircraft: ["abc123"]), .floating)
    }

    func testUnknownTypeIsTolerated() throws {
        let m = try JSONDecoder().decode(WsServerMessage.self, from: Data(#"{"type":"future_thing","x":1}"#.utf8))
        XCTAssertEqual(m, .unknown(type: "future_thing"))
    }

    func testClientSubscribeEncodesContractShape() throws {
        let s = RealtimeClient.encode(.subscribe(Subscription.bbox(BoundingBox(west: -122.6, south: 37.4, east: -122.1, north: 37.8)).message(since: nil)))
        XCTAssertTrue(s.contains(#""channel":"bbox""#))
        XCTAssertTrue(s.contains(#""type":"subscribe""#))
    }
}
