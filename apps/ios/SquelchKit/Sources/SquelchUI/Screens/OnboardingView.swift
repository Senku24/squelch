import SwiftUI
import SquelchCore

public struct OnboardingView: View {
    @State var model: OnboardingViewModel
    @State private var askedLocation = false

    public init(model: OnboardingViewModel) { _model = State(initialValue: model) }

    public var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                HStack {
                    Text(model.step == .intro ? "Step 1 of 2" : "Step 2 of 2").font(.inter(12, .heavy)).foregroundStyle(Theme.C.ink)
                        .padding(.horizontal, 10).padding(.vertical, 5).background(Capsule().fill(Theme.C.paper))
                        .overlay(Capsule().strokeBorder(Theme.C.ink, lineWidth: 2))
                    Spacer()
                    Button("Skip") { Task { await model.skip() } }.buttonStyle(ComicButtonStyle(.secondary))
                }
                if model.step == .intro { intro } else { notifications }
            }
            .padding(Theme.Space.gutter)
        }
        .screenBackground()
        .hideSystemNavBar()
        .task { await model.load() }
    }

    @ViewBuilder var intro: some View {
        Text(model.headline).font(.sqDisplay).foregroundStyle(Theme.C.onBase).inkTextShadow()
            .fixedSize(horizontal: false, vertical: true).accessibilityAddTraits(.isHeader)
        HStack(spacing: 8) {
            strip("Tower talks", "Live from the airport", tower: true)
            strip("Plane answers", "It lights up on the map", tower: false)
            strip("You hear it", "About 3 s behind real life", tower: nil)
        }
        coverage
        if model.isAudioEdition {
            Button { Task { await model.startListening() } } label: {
                HStack { if model.starting { ProgressView().tint(Theme.C.ink) }; Text(model.primaryCTA) }
            }
            .buttonStyle(ComicButtonStyle(.primary, fullWidth: true))
            .disabled(model.feeds.isEmpty || model.starting)
            Button("Pick another airport") { model.pickAnother() }.buttonStyle(ComicButtonStyle(.secondary, fullWidth: true))
        } else {
            Button(model.primaryCTA) { model.openMap() }.buttonStyle(ComicButtonStyle(.primary, fullWidth: true))
        }
    }

    func strip(_ title: String, _ sub: String, tower: Bool?) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            ZStack {
                MapThumbnail()
                if tower == true { TowerGlyph() }
                if tower == false { HaloRings().scaleEffect(0.6) }
                if tower == nil { Waveform(playing: true, color: Theme.C.cyan) }
            }
            .frame(height: 70).clipShape(RoundedRectangle(cornerRadius: 8))
            Text(title).font(.bangers(17, relativeTo: .headline)).foregroundStyle(Theme.C.ink)
            Text(sub).font(.inter(11, .semibold)).foregroundStyle(Theme.C.muted).fixedSize(horizontal: false, vertical: true)
        }
        .padding(8).frame(maxWidth: .infinity, alignment: .topLeading).panel(shadow: 3)
        .accessibilityElement(children: .combine)
    }

    @ViewBuilder var coverage: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text(model.coverageTitle).font(.bangers(22, relativeTo: .title3)).foregroundStyle(Theme.C.ink)
            switch model.state {
            case .loading: ProgressView().tint(Theme.C.ink)
            case .offline, .failed:
                RetryPanel(model.state) { Task { await model.load() } }
            default:
                if model.isAudioEdition {
                    ForEach(model.feeds, id: \.id) { f in
                        Button { Task { await model.startListening(f) } } label: {
                            HStack(spacing: 10) {
                                Text(f.airportCode).font(.sqCodeMd).foregroundStyle(Theme.C.ink).frame(width: 56, alignment: .leading)
                                VStack(alignment: .leading, spacing: 1) {
                                    Text(f.facility?.name ?? f.label).font(.inter(14, .heavy)).foregroundStyle(Theme.C.ink).lineLimit(1)
                                    if let d = f.distanceKm, model.coverage == .nearby { Text(Formatters.distance(km: d)).font(.inter(12, .semibold)).foregroundStyle(Theme.C.muted) }
                                }
                                Spacer()
                                LiveDot(live: f.state == .live)
                            }
                            .frame(minHeight: Theme.Space.touch)
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel("\(f.airportCode), \(f.label), listen")
                    }
                    if model.coverage == .unknown {
                        Button("Find live airports near you") { Task { await model.useLocation() } }.buttonStyle(ComicButtonStyle(.secondary, fullWidth: true))
                    }
                    if model.coverage == .none {
                        Button("Request your airport") { model.app.completeOnboarding(); model.app.router.push(.airportRequest(prefill: nil)) }
                            .buttonStyle(ComicButtonStyle(.secondary, fullWidth: true))
                    }
                } else {
                    ForEach(model.trafficAirports, id: \.icao) { a in
                        HStack {
                            Text(a.code).font(.sqCodeMd).foregroundStyle(Theme.C.ink).frame(width: 56, alignment: .leading)
                            Text(a.city ?? a.name ?? "").font(.inter(14, .heavy)).foregroundStyle(Theme.C.ink)
                            Spacer()
                            RollingNumber(a.aircraftInAir ?? 0, font: .inter(13, .heavy))
                            Text("flying").font(.inter(12, .semibold)).foregroundStyle(Theme.C.muted)
                        }
                        .frame(minHeight: Theme.Space.touch)
                    }
                }
            }
        }
        .padding(14).panel()
    }

    @ViewBuilder var notifications: some View {
        Text(model.notificationsTitle).font(.sqDisplay).foregroundStyle(Theme.C.onBase).inkTextShadow().fixedSize(horizontal: false, vertical: true)
        CaptionBox("Heads up…", "We only send alerts for real events, like a Mayday, at the airports you choose. Never more than 5 a day.")
        Button("Allow") { Task { await model.allowNotifications() } }.buttonStyle(ComicButtonStyle(.primary, fullWidth: true))
        Button("Not now") { model.finish() }.buttonStyle(ComicButtonStyle(.secondary, fullWidth: true))
    }
}
