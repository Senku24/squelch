import SwiftUI
import SquelchCore

/// Paywall (BUSINESS_LOGIC §6): close always visible, price before any card entry, trial timeline, restore, no weekly plan.
public struct PaywallView: View {
    @State var model: PaywallViewModel
    @Environment(\.openURL) private var openURL
    public init(model: PaywallViewModel) { _model = State(initialValue: model) }

    public var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                Text(model.headline).font(.sqDisplay).foregroundStyle(Theme.C.onBase).inkTextShadow()
                    .fixedSize(horizontal: false, vertical: true).padding(.trailing, 50).accessibilityAddTraits(.isHeader)
                if let c = model.contextLine { Text(c).font(.inter(15, .heavy)).foregroundStyle(Theme.C.cyan) }
                comparison
                benefits
                switch model.phase {
                case .alreadySubscribed(let plan):
                    CaptionBox("Heads up…", "You're on \(plan). Everything is unlocked.")
                    Button("Manage in App Store") { openURL(AppInfo.manageSubscriptionsURL) }.buttonStyle(ComicButtonStyle(.secondary, fullWidth: true))
                case .loading:
                    SkeletonPanel(height: 70); SkeletonPanel(height: 70)
                case .unavailable:
                    CaptionBox("Heads up…", "Plans aren't available right now. Try again later.")
                default:
                    plans
                }
                links
            }
            .padding(Theme.Space.gutter)
            .padding(.top, 8)
        }
        .screenBackground()
        .overlay(alignment: .topTrailing) {
            IconButton(.close, label: "Close") { model.finish() }.padding(Theme.Space.gutter)
        }
        .task { await model.load() }
        .onChange(of: model.phase) { _, p in
            if p == .success { Task { try? await Task.sleep(nanoseconds: 900_000_000); model.finish() } }
        }
    }

    var comparison: some View {
        HStack(spacing: 12) {
            VStack(spacing: 8) {
                ZStack {
                    RoundedRectangle(cornerRadius: 10).fill(Theme.C.lock)
                    AircraftGlyph(heading: 45, fill: Color.gray).frame(width: 30, height: 30)
                    SpeechBalloonView(speaker: "Free", text: "· · ·", dot: Theme.C.muted, tail: .downLeft, tailX: 24).scaleEffect(0.75).offset(y: -34)
                }.frame(height: 110)
                Text("Free").font(.bangers(20)).foregroundStyle(Theme.C.ink)
                Text("60 s behind, no words").font(.inter(12, .semibold)).foregroundStyle(Theme.C.muted).multilineTextAlignment(.center)
            }
            .padding(10).frame(maxWidth: .infinity).panel(shadow: 3)
            VStack(spacing: 8) {
                ZStack {
                    RoundedRectangle(cornerRadius: 10).fill(Theme.C.Map.water)
                    HaloRings()
                    AircraftGlyph(heading: 45).frame(width: 30, height: 30)
                    SpeechBalloonView(speaker: "Tower", text: "Cleared", dot: Theme.C.cyan, tail: .downLeft, tailX: 24).scaleEffect(0.75).offset(y: -34)
                    OnAirPill(.live).scaleEffect(0.7).frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .bottomTrailing).padding(4)
                }.frame(height: 110).clipShape(RoundedRectangle(cornerRadius: 10))
                Text("Premium").font(.bangers(20)).foregroundStyle(Theme.C.ink)
                Text("Live, every word").font(.inter(12, .semibold)).foregroundStyle(Theme.C.muted)
            }
            .padding(10).frame(maxWidth: .infinity).panel(fill: Theme.C.cyanTint, shadow: 3)
        }
    }

    var benefits: some View {
        VStack(alignment: .leading, spacing: 12) {
            benefit("dot.radiowaves.left.and.right", "Live, not 60 seconds late", "Hear the call as the pilot hears it")
            benefit("airplane", "Follow any flight", "We switch channels with it, gate to gate")
            benefit("clock.arrow.circlepath", "Rewind 30 days", "Map, audio and words stay in sync")
            benefit("bell.badge", "Mayday alerts", "Know before the news does")
        }
        .padding(14).panel()
    }

    func benefit(_ icon: String, _ title: String, _ sub: String) -> some View {
        HStack(spacing: 12) {
            Image(systemName: icon).font(.system(size: 18, weight: .bold)).foregroundStyle(Theme.C.ink)
                .frame(width: 36, height: 36).background(Circle().fill(Theme.C.cyanTint)).overlay(Circle().strokeBorder(Theme.C.ink, lineWidth: 2))
            VStack(alignment: .leading, spacing: 1) {
                Text(title).font(.inter(14, .heavy)).foregroundStyle(Theme.C.ink)
                Text(sub).font(.inter(12, .semibold)).foregroundStyle(Theme.C.muted)
            }
        }
        .accessibilityElement(children: .combine)
    }

    @ViewBuilder var plans: some View {
        VStack(spacing: 14) {
            ForEach(model.options) { o in
                Button { model.select(o) } label: { PlanCard(o, selected: model.selected == o) }.buttonStyle(.plain)
            }
        }
        if let steps = model.timeline {
            VStack(alignment: .leading, spacing: 10) {
                Text("How your free week works").font(.bangers(20)).foregroundStyle(Theme.C.ink)
                TrialTimelineView(steps)
            }
            .padding(14).frame(maxWidth: .infinity, alignment: .leading).panel()
        } else if model.showsFlightPassNote {
            CaptionBox("Heads up…", PaywallRules.flightPassNote)
        }
        if case .failed(let m) = model.phase { CaptionBox("Heads up…", m) }
        Button { Task { await model.purchase() } } label: {
            HStack(spacing: 8) {
                if model.phase == .purchasing { ProgressView().tint(Theme.C.ink) }
                Text({ if case .failed = model.phase { return "Retry" }; return model.ctaTitle }()).contentTransition(.numericText())
            }
        }
        .buttonStyle(ComicButtonStyle(.primary, fullWidth: true))
        .disabled(model.selected == nil || model.phase == .purchasing || model.phase == .success)
        .animation(Theme.Motion.spring, value: model.ctaTitle)
        if model.phase == .success {
            Text("You're live").font(.bangers(28)).foregroundStyle(Theme.C.red).padding(8)
                .overlay(RoundedRectangle(cornerRadius: 6).strokeBorder(Theme.C.red, lineWidth: 3)).rotationEffect(.degrees(-4))
                .frame(maxWidth: .infinity)
        }
    }

    var links: some View {
        VStack(spacing: 12) {
            Button("Keep listening free") { model.finish() }.font(.inter(15, .heavy)).foregroundStyle(Theme.C.onBase).underline()
                .frame(maxWidth: .infinity, minHeight: Theme.Space.touch)
            HStack(spacing: 18) {
                Button(model.restoring ? "Restoring…" : "Restore purchase") { Task { await model.restore() } }
                Button("Terms") { openURL(AppInfo.termsURL) }
                Button("Privacy") { openURL(AppInfo.privacyURL) }
            }
            .font(.inter(13, .bold)).foregroundStyle(Theme.C.onBaseMuted)
            .frame(maxWidth: .infinity)
        }
    }
}
