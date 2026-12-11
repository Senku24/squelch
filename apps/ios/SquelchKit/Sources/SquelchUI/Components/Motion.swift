import SwiftUI
import SquelchCore

/// Rolling digits per column (300 ms, tabular figures). Reduced motion swaps without animation.
public struct RollingNumber: View {
    let text: String
    let font: Font
    let color: Color
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    public init(_ text: String, font: Font = .sqTitle, color: Color = Theme.C.ink) { self.text = text; self.font = font; self.color = color }
    public init(_ value: Int, font: Font = .sqTitle, color: Color = Theme.C.ink) { self.init(Formatters.count(value), font: font, color: color) }

    public var body: some View {
        HStack(spacing: 0) {
            ForEach(Array(RollingDigits.columns(text).enumerated()), id: \.offset) { _, col in
                switch col {
                case .digit(let d):
                    Text("\(d)").contentTransition(.numericText()).id(reduceMotion ? 0 : d)
                case .literal(let c):
                    Text(String(c))
                }
            }
        }
        .font(font).monospacedDigit().foregroundStyle(color)
        .animation(reduceMotion ? nil : Theme.Motion.digitRoll, value: text)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(text)
    }
}

/// 14 bars, 3 px wide, scaleY animation while audio plays.
public struct Waveform: View {
    let playing: Bool
    let color: Color
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    public init(playing: Bool, color: Color = Theme.C.ink) { self.playing = playing; self.color = color }
    public var body: some View {
        TimelineView(.animation(minimumInterval: 1 / 30, paused: !playing || reduceMotion)) { ctx in
            let t = ctx.date.timeIntervalSinceReferenceDate
            HStack(alignment: .bottom, spacing: 2) {
                ForEach(0..<14, id: \.self) { i in
                    let phase = sin(t * 7 + Double(i) * 0.9) * 0.5 + 0.5
                    let h = playing && !reduceMotion ? 0.35 + 0.65 * phase : 0.35
                    Capsule().fill(color).frame(width: 3, height: 18 * h)
                }
            }
            .frame(height: 18, alignment: .bottom)
        }
        .accessibilityHidden(true)
    }
}

/// Two stroke rings expanding r=18 → 2.1×, 1.4 s loop, second delayed 0.7 s. Off with reduced motion.
public struct HaloRings: View {
    let color: Color
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    public init(color: Color = Theme.C.cyan) { self.color = color }
    public var body: some View {
        if reduceMotion {
            Circle().stroke(color, lineWidth: 2).frame(width: 36, height: 36)
        } else {
            TimelineView(.animation) { ctx in
                let t = ctx.date.timeIntervalSinceReferenceDate
                ZStack {
                    ForEach(0..<2, id: \.self) { i in
                        let p = ((t + Double(i) * 0.7).truncatingRemainder(dividingBy: Theme.Motion.halo)) / Theme.Motion.halo
                        Circle().stroke(color, lineWidth: 2)
                            .frame(width: 36, height: 36)
                            .scaleEffect(0.6 + 1.5 * p)
                            .opacity(0.9 * (1 - p))
                    }
                }
            }
            .frame(width: 80, height: 80)
            .allowsHitTesting(false)
        }
    }
}

public struct Sparkline: View {
    let values: [Double]
    let color: Color
    public init(_ values: [Double], color: Color = Theme.C.violet) { self.values = values; self.color = color }
    public var body: some View {
        GeometryReader { g in
            Path { p in
                guard values.count > 1, let lo = values.min(), let hi = values.max() else { return }
                let span = max(hi - lo, 1)
                for (i, v) in values.enumerated() {
                    let pt = CGPoint(x: g.size.width * CGFloat(i) / CGFloat(values.count - 1), y: g.size.height * (1 - CGFloat((v - lo) / span)))
                    i == 0 ? p.move(to: pt) : p.addLine(to: pt)
                }
            }
            .stroke(color, style: StrokeStyle(lineWidth: 2, lineCap: .round, lineJoin: .round))
        }
        .frame(height: 22)
        .accessibilityHidden(true)
    }
}

/// Pop-in for new balloons (scale 0.92 → 1, opacity, 320 ms). Off with reduced motion.
public struct PopIn: ViewModifier {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var shown = false
    public func body(content: Content) -> some View {
        content.scaleEffect(shown || reduceMotion ? 1 : 0.92, anchor: .bottomLeading).opacity(shown || reduceMotion ? 1 : 0)
            .onAppear { withAnimation(reduceMotion ? nil : Theme.Motion.pop) { shown = true } }
    }
}

public extension View { func popIn() -> some View { modifier(PopIn()) } }
