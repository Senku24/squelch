import CoreLocation
import UIKit
import UserNotifications
import SquelchCore
#if canImport(ActivityKit)
@preconcurrency import ActivityKit
#endif

// MARK: notifications

struct UserNotificationService: NotificationScheduling {
    func requestAuthorization() async -> Bool {
        (try? await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound, .badge])) ?? false
    }

    /// The day-5 trial reminder. Scheduled at purchase; never skipped.
    func scheduleTrialReminder(at date: Date, body: String) async {
        let content = UNMutableNotificationContent()
        content.title = "\(APP_NAME) trial"
        content.body = body
        content.sound = .default
        let comps = Calendar.current.dateComponents([.year, .month, .day, .hour, .minute], from: date)
        let request = UNNotificationRequest(identifier: TrialReminder.identifier, content: content,
                                            trigger: UNCalendarNotificationTrigger(dateMatching: comps, repeats: false))
        try? await UNUserNotificationCenter.current().add(request)
    }

    func cancelTrialReminder() async {
        UNUserNotificationCenter.current().removePendingNotificationRequests(withIdentifiers: [TrialReminder.identifier])
    }

    func registerForRemoteNotifications() async {
        await MainActor.run { UIApplication.shared.registerForRemoteNotifications() }
    }
}

// MARK: location

@MainActor
final class LocationController: NSObject, CLLocationManagerDelegate {
    private let manager = CLLocationManager()
    private var authWaiters: [CheckedContinuation<Void, Never>] = []
    private var fixWaiters: [CheckedContinuation<Coordinate?, Never>] = []

    override init() {
        super.init()
        manager.delegate = self
        manager.desiredAccuracy = kCLLocationAccuracyKilometer
    }

    var isDenied: Bool { [.denied, .restricted].contains(manager.authorizationStatus) }

    func currentLocation() async -> Coordinate? {
        if manager.authorizationStatus == .notDetermined {
            await withCheckedContinuation { c in authWaiters.append(c); manager.requestWhenInUseAuthorization() }
        }
        guard [.authorizedWhenInUse, .authorizedAlways].contains(manager.authorizationStatus) else { return nil }
        return await withCheckedContinuation { c in
            fixWaiters.append(c)
            manager.requestLocation()
        }
    }

    nonisolated func locationManagerDidChangeAuthorization(_ manager: CLLocationManager) {
        let status = manager.authorizationStatus
        guard status != .notDetermined else { return }
        Task { @MainActor in self.authWaiters.forEach { $0.resume() }; self.authWaiters = [] }
    }

    nonisolated func locationManager(_ manager: CLLocationManager, didUpdateLocations locations: [CLLocation]) {
        let c = locations.last.map { Coordinate(lat: $0.coordinate.latitude, lon: $0.coordinate.longitude) }
        Task { @MainActor in self.fixWaiters.forEach { $0.resume(returning: c) }; self.fixWaiters = [] }
    }

    nonisolated func locationManager(_ manager: CLLocationManager, didFailWithError error: Error) {
        Task { @MainActor in self.fixWaiters.forEach { $0.resume(returning: nil) }; self.fixWaiters = [] }
    }
}

final class CoreLocationService: LocationProviding {
    private let controller: LocationController
    @MainActor init() { controller = LocationController() }
    func currentLocation() async -> Coordinate? { await controller.currentLocation() }
    var isDenied: Bool { get async { await controller.isDenied } }
}

// MARK: haptics

struct UIKitHaptics: Haptics {
    func light() { Task { @MainActor in UIImpactFeedbackGenerator(style: .light).impactOccurred() } }
    func success() { Task { @MainActor in UINotificationFeedbackGenerator().notificationOccurred(.success) } }
    func warning() { Task { @MainActor in UINotificationFeedbackGenerator().notificationOccurred(.warning) } }
}

// MARK: Live Activity

@MainActor
final class LiveActivityController: FollowActivityPublishing {
    #if canImport(ActivityKit)
    private var activity: Activity<FollowActivityAttributes>?
    #endif

    func start(callsign: String, route: String, altitudeFt: Int?, controller: String, lastLine: String?) {
        #if canImport(ActivityKit)
        guard ActivityAuthorizationInfo().areActivitiesEnabled else { return }
        end()
        let state = FollowActivityAttributes.ContentState(altitudeFt: altitudeFt, controller: controller, lastLine: lastLine, updatedAt: .now)
        activity = try? Activity.request(attributes: FollowActivityAttributes(callsign: callsign, route: route),
                                         content: ActivityContent(state: state, staleDate: .now.addingTimeInterval(600)))
        #endif
    }

    func update(altitudeFt: Int?, controller: String, lastLine: String?) {
        #if canImport(ActivityKit)
        guard let activity else { return }
        let state = FollowActivityAttributes.ContentState(altitudeFt: altitudeFt, controller: controller, lastLine: lastLine, updatedAt: .now)
        Task { await activity.update(ActivityContent(state: state, staleDate: .now.addingTimeInterval(600))) }
        #endif
    }

    func end() {
        #if canImport(ActivityKit)
        guard let activity else { return }
        self.activity = nil
        Task { await activity.end(nil, dismissalPolicy: .immediate) }
        #endif
    }
}
