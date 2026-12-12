import SwiftUI
import SquelchCore

/// Airport card: 96 px panel, code (Bangers 34), city, live dot + listener count.
public struct AirportCard: View {
    let code: String
    let city: String
    let count: Int
    let countSuffix: String
    let live: Bool
    public init(code: String, city: String, count: Int, countSuffix: String = "", live: Bool) {
        self.code = code; self.city = city; self.count = count; self.countSuffix = countSuffix; self.live = live
    }
    public var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(code).font(.sqCodeLg).foregroundStyle(Theme.C.ink).lineLimit(1).minimumScaleFactor(0.6)
            Text(city).font(.inter(11, .semibold)).foregroundStyle(Theme.C.muted).lineLimit(1)
            HStack(spacing: 4) {
                LiveDot(live: live)
                RollingNumber(count, font: .inter(12, .heavy), color: Theme.C.ink)
                if !countSuffix.isEmpty { Text(countSuffix).font(.inter(11, .semibold)).foregroundStyle(Theme.C.muted) }
            }
        }
        .padding(10)
        .frame(width: 96, alignment: .leading)
        .frame(minHeight: 96)
        .panel()
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(code), \(city), \(live ? "on air" : "off air"), \(count) \(countSuffix.isEmpty ? "listeners" : countSuffix)")
    }
}

/// Event card: map thumbnail (136 px) with a quoted balloon and optional burst; metadata; headline.
public struct EventCard: View {
    let event: Event
    let compact: Bool
    public init(_ event: Event, compact: Bool = false) { self.event = event; self.compact = compact }
    public var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            if compact {
                VStack(alignment: .leading, spacing: 6) {
                    Text(event.eventType?.displayName ?? "Event").font(.sqCodeMd).foregroundStyle(Theme.C.ink)
                    Text(event.metadataLine()).font(.inter(11, .bold)).foregroundStyle(Theme.C.muted).lineLimit(1)
                    if let q = event.quote { Text("\u{201C}\(q)\u{201D}").font(.inter(13, .bold)).foregroundStyle(Theme.C.ink).lineLimit(4) }
                }
                .padding(12)
            } else {
                ZStack(alignment: .topLeading) {
                    MapThumbnail(emergency: event.isEmergency).frame(height: 136)
                    if let q = event.quote {
                        SpeechBalloonView(speaker: event.airportCode, text: "\u{201C}\(q)\u{201D}", dot: event.isEmergency ? Theme.C.red : Theme.C.cyan, tail: .downLeft, tailX: 40)
                            .padding(10).padding(.trailing, 50)
                    }
                    if event.isEmergency { BurstSticker().scaleEffect(0.8).frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .bottomTrailing).padding(6) }
                }
                .frame(height: 136)
                .clipShape(UnevenRoundedRectangle(topLeadingRadius: Theme.Radius.panel - 2, topTrailingRadius: Theme.Radius.panel - 2))
                .overlay(alignment: .bottom) { Rectangle().fill(Theme.C.ink).frame(height: 2.5) }
                VStack(alignment: .leading, spacing: 4) {
                    Text(event.metadataLine()).font(.sqMeta).foregroundStyle(Theme.C.muted)
                    Text(event.title ?? "").font(.inter(17, .heavy, relativeTo: .headline)).foregroundStyle(Theme.C.ink).fixedSize(horizontal: false, vertical: true)
                }
                .padding(12)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .panel()
        .accessibilityElement(children: .ignore)
        .accessibilityLabel([event.eventType?.displayName, event.title, event.metadataLine(), event.quote].compactMap { $0 }.joined(separator: ". "))
        .accessibilityAddTraits(.isButton)
    }
}

/// Small static night-airport drawing used in cards and the paywall.
public struct MapThumbnail: View {
    let emergency: Bool
    public init(emergency: Bool = false) { self.emergency = emergency }
    public var body: some View {
        Canvas { ctx, size in
            ctx.fill(Path(CGRect(origin: .zero, size: size)), with: .color(Theme.C.Map.water))
            ctx.fill(Path(roundedRect: CGRect(x: -20, y: size.height * 0.2, width: size.width + 40, height: size.height * 0.7), cornerRadius: 30), with: .color(Theme.C.Map.land))
            let rw = Path { p in p.move(to: CGPoint(x: size.width * 0.1, y: size.height * 0.75)); p.addLine(to: CGPoint(x: size.width * 0.95, y: size.height * 0.45)) }
            ctx.stroke(rw, with: .color(Theme.C.Map.runway), lineWidth: 12)
            ctx.stroke(rw, with: .color(Theme.C.Map.runwayMarking), style: StrokeStyle(lineWidth: 1.5, dash: [8, 7]))
            let tw = Path { p in p.move(to: CGPoint(x: size.width * 0.2, y: size.height * 0.9)); p.addQuadCurve(to: CGPoint(x: size.width * 0.8, y: size.height * 0.6), control: CGPoint(x: size.width * 0.5, y: size.height * 0.95)) }
            ctx.stroke(tw, with: .color(Theme.C.Map.taxiline), lineWidth: 1.4)
            let trail = Path { p in p.move(to: CGPoint(x: size.width * 0.35, y: size.height * 0.7)); p.addCurve(to: CGPoint(x: size.width * 0.75, y: size.height * 0.35), control1: CGPoint(x: size.width * 0.55, y: size.height * 0.62), control2: CGPoint(x: size.width * 0.6, y: size.height * 0.3)) }
            ctx.stroke(trail, with: .color(emergency ? Theme.C.red : Theme.C.violet), lineWidth: 3)
        }
        .overlay(alignment: .topTrailing) {
            AircraftGlyph(heading: 60, fill: .white).frame(width: 22, height: 22).padding(.top, 34).padding(.trailing, 70)
        }
        .accessibilityHidden(true)
    }
}

/// Plan card: radio ring + dot, name, sub line, price (Bangers 24) + period; selected = cyan tint + 4/4/0 shadow.
public struct PlanCard: View {
    let option: PlanOption
    let selected: Bool
    public init(_ option: PlanOption, selected: Bool) { self.option = option; self.selected = selected }
    public var body: some View {
        HStack(spacing: 12) {
            ZStack {
                Circle().strokeBorder(Theme.C.ink, lineWidth: 2.5).frame(width: 22, height: 22)
                if selected { Circle().fill(Theme.C.ink).frame(width: 10, height: 10) }
            }
            VStack(alignment: .leading, spacing: 2) {
                Text(option.title).font(.inter(16, .heavy, relativeTo: .headline)).foregroundStyle(Theme.C.ink)
                Text(option.subtitle).font(.inter(12, .semibold)).foregroundStyle(Theme.C.muted)
            }
            Spacer(minLength: 4)
            VStack(alignment: .trailing, spacing: 0) {
                Text(option.priceText).font(.bangers(24, relativeTo: .title3)).foregroundStyle(Theme.C.ink)
                Text(option.periodText).font(.inter(11, .bold)).foregroundStyle(Theme.C.muted)
            }
        }
        .padding(14)
        .panel(fill: selected ? Theme.C.cyanTint : Theme.C.paper, shadow: selected ? 4 : 2)
        .overlay(alignment: .topTrailing) { if let b = option.badge { Sticker(b).offset(x: -10, y: -10) } }
        .animation(Theme.Motion.spring, value: selected)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(option.title), \(option.priceText) \(option.periodText), \(option.subtitle)")
        .accessibilityAddTraits(selected ? [.isButton, .isSelected] : .isButton)
    }
}

/// Trial timeline: three nodes on a dashed ink line (Today cyan, Day 5, Day 7 with price).
public struct TrialTimelineView: View {
    let steps: [TrialStep]
    public init(_ steps: [TrialStep]) { self.steps = steps }
    public var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            ForEach(Array(steps.enumerated()), id: \.offset) { i, s in
                HStack(alignment: .top, spacing: 12) {
                    VStack(spacing: 0) {
                        Circle().fill(i == 0 ? Theme.C.cyan : Theme.C.paper).overlay(Circle().strokeBorder(Theme.C.ink, lineWidth: 2.5)).frame(width: 20, height: 20)
                        if i < steps.count - 1 {
                            Rectangle().fill(.clear).frame(width: 2, height: 30)
                                .overlay(Path { p in p.move(to: CGPoint(x: 1, y: 0)); p.addLine(to: CGPoint(x: 1, y: 30)) }.stroke(Theme.C.ink, style: StrokeStyle(lineWidth: 2, dash: [4, 3])))
                        }
                    }
                    VStack(alignment: .leading, spacing: 1) {
                        Text(s.title).font(.inter(14, .heavy)).foregroundStyle(Theme.C.ink)
                        Text(s.detail).font(.inter(13, .semibold)).foregroundStyle(Theme.C.muted)
                    }
                }
            }
        }
        .accessibilityElement(children: .combine)
    }
}
