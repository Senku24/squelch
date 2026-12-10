import Foundation
import XCTest
@testable import SquelchContracts

/// Decodes every sample payload in contracts/examples with the generated Swift types.
final class ExamplesDecodeTests: XCTestCase {
    private let examples = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .appendingPathComponent("../../../../../contracts/examples")
        .standardizedFileURL

    private func files(_ sub: String = "") throws -> [URL] {
        let dir = sub.isEmpty ? examples : examples.appendingPathComponent(sub)
        return try FileManager.default.contentsOfDirectory(at: dir, includingPropertiesForKeys: nil)
            .filter { $0.pathExtension == "json" }
            .sorted { $0.lastPathComponent < $1.lastPathComponent }
    }

    func testServerExamplesDecodeToKnownCases() throws {
        let urls = try files()
        XCTAssertFalse(urls.isEmpty)
        for url in urls {
            let msg = try JSONDecoder().decode(WsServerMessage.self, from: Data(contentsOf: url))
            if case .unknown(let type) = msg { XCTFail("\(url.lastPathComponent) decoded as unknown type \(type)") }
        }
    }

    func testClientExamplesRoundTrip() throws {
        for url in try files("client") {
            let msg = try JSONDecoder().decode(WsClientMessage.self, from: Data(contentsOf: url))
            let again = try JSONDecoder().decode(WsClientMessage.self, from: JSONEncoder().encode(msg))
            XCTAssertEqual(msg, again, url.lastPathComponent)
        }
    }

    func testHighlightWithoutAnchor() throws {
        let json = #"{"type":"highlight","transmission_id":"t","feed_id":"f","icao24":null,"score":0.4,"state":"ended"}"#
        guard case .highlight(let h) = try JSONDecoder().decode(WsServerMessage.self, from: Data(json.utf8)) else {
            return XCTFail("expected highlight")
        }
        XCTAssertNil(h.icao24)
    }

    func testUnknownTypeIsTolerated() throws {
        let msg = try JSONDecoder().decode(WsServerMessage.self, from: Data(#"{"type":"from_the_future"}"#.utf8))
        XCTAssertEqual(msg, .unknown(type: "from_the_future"))
    }
}
