import AppIntents
import Observation
import SquelchCore

/// Hands deep links from App Intents (Siri, Shortcuts, Spotlight) to the running app.
@MainActor @Observable
final class IntentRouter {
    static let shared = IntentRouter()
    var pending: DeepLink?
}

struct ListenToAirportIntent: AppIntent {
    static let title: LocalizedStringResource = "Listen to an airport"
    static let description = IntentDescription("Opens the live tower channel for an airport. In the UK and India, opens the live traffic map instead.")
    static let openAppWhenRun = true

    @Parameter(title: "Airport code", description: "ICAO code, for example KSFO or CYYZ")
    var airport: String

    @MainActor
    func perform() async throws -> some IntentResult {
        let code = airport.trimmingCharacters(in: .whitespaces).uppercased()
        if code.count == 4, code.allSatisfy({ $0.isLetter || $0.isNumber }) { IntentRouter.shared.pending = .airport(code) }
        return .result()
    }
}

struct OpenLearnIntent: AppIntent {
    static let title: LocalizedStringResource = "Open ATC lessons"
    static let openAppWhenRun = true
    @MainActor
    func perform() async throws -> some IntentResult { .result() }
}

struct SquelchShortcuts: AppShortcutsProvider {
    static var appShortcuts: [AppShortcut] {
        AppShortcut(intent: ListenToAirportIntent(), phrases: ["Listen to an airport in \(.applicationName)", "Play the tower in \(.applicationName)"],
                    shortTitle: "Listen to an airport", systemImageName: "antenna.radiowaves.left.and.right")
        AppShortcut(intent: OpenLearnIntent(), phrases: ["Learn ATC with \(.applicationName)"],
                    shortTitle: "ATC lessons", systemImageName: "graduationcap")
    }
}
