import SwiftUI
import UIKit
import StoreKit
import SquelchCore
import SquelchUI

@main
struct SquelchApp: App {
    @UIApplicationDelegateAdaptor(AppDelegate.self) private var delegate
    @State private var app: AppModel
    @State private var intents = IntentRouter.shared
    private let basemap: BasemapFactory

    init() {
        FontRegistry.registerFonts(in: .main)
        let env = AppEnvironment.fromBundle(.main)
        // `-UITestFixtures` runs on fixture data with no network (XCUITest acceptance skeletons).
        let args = ProcessInfo.processInfo.arguments
        let deps = args.contains("-UITestFixtures")
            ? Dependencies.preview(prefs: { var p = UserPreferences(); p.onboardingComplete = !args.contains("-FreshInstall"); return p }())
            : AppContainer.makeDependencies(environment: env)
        let model = AppModel(deps: deps)
        _app = State(initialValue: model)
        basemap = MapLibreBasemap.factory(environment: env)
        let api = deps.api
        AppDelegate.onPushToken = { token in Task { try? await api.registerPushToken(token) } }
    }

    var body: some Scene {
        WindowGroup {
            RootView(app: app)
                .environment(\.basemap, basemap)
                .task { if !app.isBootstrapped { await app.bootstrap() } }
                .onChange(of: intents.pending) { _, link in
                    guard let link else { return }
                    intents.pending = nil
                    app.open(link)
                }
        }
    }
}

final class AppDelegate: NSObject, UIApplicationDelegate {
    nonisolated(unsafe) static var onPushToken: (@Sendable (String) -> Void)?

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data) {
        let hex = deviceToken.map { String(format: "%02x", $0) }.joined()
        Self.onPushToken?(hex)
    }

    func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: Error) {
        // Push is optional; the app keeps working without it.
    }
}

/// Builds the production dependency graph. Everything here is replaceable in tests via `Dependencies.preview`.
@MainActor
enum AppContainer {
    static func makeDependencies(environment env: AppEnvironment) -> Dependencies {
        let fetch = HTTPAPIClient.urlSessionFetch()
        let session = SessionManager(baseURL: env.apiBaseURL, store: KeychainTokenStore(), storefront: { await currentStorefront() }, fetch: fetch)
        let api = HTTPAPIClient(baseURL: env.apiBaseURL, session: session, fetch: fetch)
        let realtime = RealtimeClient(url: env.webSocketURL, token: { force in try await session.accessToken(forceRefresh: force) })
        let entitlement = Bundle.main.object(forInfoDictionaryKey: "RevenueCatEntitlement") as? String
        let purchases: PurchasesService? = env.revenueCatAPIKey.map {
            RevenueCatPurchases(apiKey: $0, entitlement: (entitlement?.isEmpty == false ? entitlement! : "premium"))
        }
        var deps = Dependencies(
            environment: env, api: api, realtime: realtime, player: AVAudioPlayerService(),
            purchases: purchases, notifications: UserNotificationService(), location: CoreLocationService(),
            followActivity: LiveActivityController(), widgets: AppGroupWidgetBridge(appGroup: env.appGroup),
            haptics: UIKitHaptics(), preferences: UserDefaultsPreferencesStore())
        deps.resetSession = { await session.signOut() }
        return deps
    }

    /// App Store storefront mapped to our market code (US, CA, GB, IN); the server decides the edition.
    static func currentStorefront() async -> String {
        if let sf = await Storefront.current { return StorefrontMapper.alpha2(sf.countryCode) }
        return Locale.current.region?.identifier ?? "US"
    }
}
