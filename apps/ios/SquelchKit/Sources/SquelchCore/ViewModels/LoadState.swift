import Foundation

public enum LoadState: Sendable, Equatable {
    case idle, loading, loaded, empty, offline, failed(String)

    public static func from(_ e: Error) -> LoadState {
        if let a = e as? APIError { return a.isOffline ? .offline : .failed(a.userMessage) }
        return .failed("Something went wrong. Try again.")
    }
    public var isLoading: Bool { self == .loading }
}

/// Airports shown on the UK/India edition home and onboarding (no audio; live traffic counts).
public enum EditionAirports {
    public static func icaos(for edition: Market) -> [String] {
        switch edition {
        case .UK: ["EGLL", "EGKK", "EGCC", "EGPH"]
        case .IN: ["VIDP", "VABB", "VOBL", "VOHS"]
        case .US, .CA: []
        }
    }
    /// North American airports "on air" shown at the bottom of edition homes.
    public static let northAmerica = ["KJFK", "CYYZ", "KSFO"]
}
