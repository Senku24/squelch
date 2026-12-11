import SwiftUI
import SquelchCore

/// Top-down aircraft silhouette (white, 1.6 px ink outline), rotated to track.
public struct AircraftShape: Shape {
    public func path(in r: CGRect) -> Path {
        let w = r.width, h = r.height
        func pt(_ x: CGFloat, _ y: CGFloat) -> CGPoint { CGPoint(x: r.minX + x * w, y: r.minY + y * h) }
        var p = Path()
        p.move(to: pt(0.5, 0.0))
        p.addQuadCurve(to: pt(0.56, 0.18), control: pt(0.57, 0.04))
        p.addLine(to: pt(0.56, 0.38)); p.addLine(to: pt(0.98, 0.58)); p.addLine(to: pt(0.98, 0.66)); p.addLine(to: pt(0.56, 0.56))
        p.addLine(to: pt(0.55, 0.80)); p.addLine(to: pt(0.70, 0.92)); p.addLine(to: pt(0.70, 0.98)); p.addLine(to: pt(0.5, 0.93))
        p.addLine(to: pt(0.30, 0.98)); p.addLine(to: pt(0.30, 0.92)); p.addLine(to: pt(0.45, 0.80)); p.addLine(to: pt(0.44, 0.56))
        p.addLine(to: pt(0.02, 0.66)); p.addLine(to: pt(0.02, 0.58)); p.addLine(to: pt(0.44, 0.38)); p.addLine(to: pt(0.44, 0.18))
        p.addQuadCurve(to: pt(0.5, 0.0), control: pt(0.43, 0.04))
        p.closeSubpath()
        return p
    }
}

public struct AircraftGlyph: View {
    let heading: Double
    let fill: Color
    public init(heading: Double, fill: Color = .white) { self.heading = heading; self.fill = fill }
    public var body: some View {
        ZStack {
            AircraftShape().fill(fill)
            AircraftShape().stroke(Theme.C.ink, lineWidth: Theme.Stroke.aircraft)
        }
        .rotationEffect(.degrees(heading))
    }
}

/// Tower glyph with a cyan cab: anchor for ATC balloons.
public struct TowerGlyph: View {
    public init() {}
    public var body: some View {
        VStack(spacing: 0) {
            RoundedRectangle(cornerRadius: 2).fill(Theme.C.cyan).frame(width: 16, height: 8)
                .overlay(RoundedRectangle(cornerRadius: 2).stroke(Theme.C.ink, lineWidth: 1.6))
            Rectangle().fill(Theme.C.paper).frame(width: 6, height: 14).overlay(Rectangle().stroke(Theme.C.ink, lineWidth: 1.6))
        }
        .accessibilityLabel("Control tower")
    }
}
