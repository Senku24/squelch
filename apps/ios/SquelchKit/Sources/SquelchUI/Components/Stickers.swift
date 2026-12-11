import SwiftUI
import SquelchCore

/// 14-point star burst, red fill, Bangers white text. Never more than one per screen.
public struct BurstSticker: View {
    let text: String
    let rotation: Double
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var appeared = false
    public init(_ text: String = "MAYDAY", rotation: Double = -10) { self.text = text; self.rotation = rotation }

    struct Star: Shape {
        func path(in r: CGRect) -> Path {
            var p = Path()
            let c = CGPoint(x: r.midX, y: r.midY), n = 14
            for i in 0..<(n * 2) {
                let rad = (i % 2 == 0 ? 1.0 : 0.72) * min(r.width, r.height) / 2
                let a = Double(i) * .pi / Double(n) - .pi / 2
                let pt = CGPoint(x: c.x + rad * cos(a) * r.width / min(r.width, r.height), y: c.y + rad * sin(a))
                i == 0 ? p.move(to: pt) : p.addLine(to: pt)
            }
            p.closeSubpath()
            return p
        }
    }

    public var body: some View {
        Text(text)
            .font(.bangers(20, relativeTo: .headline))
            .foregroundStyle(.white)
            .shadow(color: Theme.C.ink, radius: 0, x: 1, y: 1)
            .padding(.horizontal, 22).padding(.vertical, 18)
            .background(Star().fill(Theme.C.red))
            .overlay(Star().stroke(Theme.C.ink, lineWidth: 3))
            .rotationEffect(.degrees(rotation + (appeared || reduceMotion ? 0 : 4)))
            .scaleEffect(appeared || reduceMotion ? 1 : 0.8)
            .onAppear { withAnimation(reduceMotion ? nil : Theme.Motion.spring) { appeared = true } }
            .accessibilityLabel(text.capitalized)
    }
}

/// ON AIR / STATIC / OFF AIR pill. Breathes (2 s) only when live and motion allowed.
public struct OnAirPill: View {
    let state: FeedState
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var dim = false
    public init(_ state: FeedState) { self.state = state }
    public var body: some View {
        Text(state.pillText)
            .font(.bangers(16, relativeTo: .headline))
            .foregroundStyle(.white)
            .padding(.horizontal, 10).padding(.vertical, 4)
            .background(RoundedRectangle(cornerRadius: 8).fill(state == .live ? Theme.C.red : Theme.C.muted))
            .overlay(RoundedRectangle(cornerRadius: 8).strokeBorder(Theme.C.ink, lineWidth: Theme.Stroke.small))
            .opacity(state == .live && dim ? 0.55 : 1)
            .onAppear {
                guard state == .live, !reduceMotion else { return }
                withAnimation(.easeInOut(duration: Theme.Motion.breathe / 2).repeatForever(autoreverses: true)) { dim = true }
            }
            .accessibilityLabel(state == .live ? "On air" : state == .degraded ? "Static, receiver is noisy" : "Off air")
    }
}

public struct LiveDot: View {
    let live: Bool
    public init(live: Bool = true) { self.live = live }
    public var body: some View {
        Circle().fill(live ? Theme.C.red : Theme.C.muted).overlay(Circle().stroke(Theme.C.ink, lineWidth: 1)).frame(width: 8, height: 8)
            .accessibilityHidden(true)
    }
}

/// "Best value" sticker rotated 3°.
public struct Sticker: View {
    let text: String
    let fill: Color
    public init(_ text: String, fill: Color = Theme.C.red) { self.text = text; self.fill = fill }
    public var body: some View {
        Text(text).font(.inter(11, .heavy)).foregroundStyle(.white)
            .padding(.horizontal, 8).padding(.vertical, 3)
            .background(RoundedRectangle(cornerRadius: 6).fill(fill))
            .overlay(RoundedRectangle(cornerRadius: 6).strokeBorder(Theme.C.ink, lineWidth: Theme.Stroke.small))
            .rotationEffect(.degrees(3))
    }
}

/// Stamp: 86 px circle, 3 px ink, tinted, rotated; locked at 45% with a lock.
public struct StampView: View {
    let title: String
    let locked: Bool
    let index: Int
    public init(title: String, locked: Bool, index: Int) { self.title = title; self.locked = locked; self.index = index }
    var tint: Color { [Theme.C.redTint, Theme.C.goldTint, Theme.C.cyanTint, Theme.C.violetTint][index % 4] }
    var rotation: Double { [-6, 4, -2, 5, -4, 2][index % 6] }
    public var body: some View {
        VStack(spacing: 2) {
            Image(systemName: locked ? "lock.fill" : "star.fill").font(.system(size: 16, weight: .bold))
            Text(title).font(.bangers(15, relativeTo: .footnote)).multilineTextAlignment(.center).lineLimit(2).minimumScaleFactor(0.7)
        }
        .foregroundStyle(Theme.C.ink)
        .padding(8)
        .frame(width: 86, height: 86)
        .background(Circle().fill(tint))
        .overlay(Circle().strokeBorder(Theme.C.ink, lineWidth: 3))
        .rotationEffect(.degrees(rotation))
        .opacity(locked ? 0.45 : 1)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(title), \(locked ? "locked" : "collected")")
    }
}

/// Aircraft tag: paper rect, 2 px ink, Inter 800 11; cyan talking, violet followed, red emergency.
public struct AircraftTag: View {
    public enum Mode { case normal, talking, followed, emergency }
    let callsign: String
    let mode: Mode
    public init(_ callsign: String, mode: Mode) { self.callsign = callsign; self.mode = mode }
    var fill: Color {
        switch mode { case .normal: Theme.C.paper; case .talking: Theme.C.cyan; case .followed: Theme.C.violet; case .emergency: Theme.C.red }
    }
    public var body: some View {
        Text(callsign).font(.inter(11, .heavy)).foregroundStyle(mode == .emergency ? .white : Theme.C.ink)
            .padding(.horizontal, 5).frame(height: 20)
            .background(RoundedRectangle(cornerRadius: Theme.Radius.tag).fill(fill))
            .overlay(RoundedRectangle(cornerRadius: Theme.Radius.tag).strokeBorder(Theme.C.ink, lineWidth: Theme.Stroke.small))
            .fixedSize()
    }
}
