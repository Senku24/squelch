import SwiftUI
import SquelchCore

/// Rounded balloon body with a 22×16 tail whose two slanted edges are stroked; the tail hides the border beneath it.
struct BalloonShape: Shape {
    var tail: TailDirection
    var tailX: CGFloat
    var radius: CGFloat = Theme.Radius.balloon

    func path(in r: CGRect) -> Path {
        let tw = BalloonLayout.tailSize.width, th = BalloonLayout.tailSize.height
        let body = CGRect(x: r.minX, y: r.minY + (tail == .upLeft ? th : 0), width: r.width, height: r.height - (tail == .none ? 0 : th))
        var p = Path(roundedRect: body, cornerRadius: radius)
        let x = min(max(tailX, radius + 2), r.width - radius - 2)
        switch tail {
        case .downLeft:
            p.move(to: CGPoint(x: x, y: body.maxY - 1)); p.addLine(to: CGPoint(x: x - 4, y: body.maxY + th)); p.addLine(to: CGPoint(x: x + tw - 4, y: body.maxY - 1))
        case .downRight:
            p.move(to: CGPoint(x: x - tw + 4, y: body.maxY - 1)); p.addLine(to: CGPoint(x: x + 4, y: body.maxY + th)); p.addLine(to: CGPoint(x: x, y: body.maxY - 1))
        case .upLeft:
            p.move(to: CGPoint(x: x, y: body.minY + 1)); p.addLine(to: CGPoint(x: x - 4, y: r.minY)); p.addLine(to: CGPoint(x: x + tw - 4, y: body.minY + 1))
        case .none: break
        }
        return p
    }
}

public struct BalloonDotColor {
    public static func color(role: SpeakerRole, followed: Bool, emergency: Bool) -> Color {
        if emergency { return Theme.C.red }
        if followed { return Theme.C.violet }
        return role == .atc ? Theme.C.cyan : Theme.C.ink.opacity(0.7)
    }
}

/// Speech balloon: dot + speaker label header, Inter 700 text that reveals word by word.
public struct SpeechBalloonView: View {
    let speaker: String
    let text: String
    let dot: Color
    let tail: TailDirection
    let tailX: CGFloat
    let catchingUp: Bool
    @Environment(\.captionScale) private var captionScale

    public init(speaker: String, text: String, dot: Color, tail: TailDirection = .downLeft, tailX: CGFloat = 30, catchingUp: Bool = false) {
        self.speaker = speaker; self.text = text; self.dot = dot; self.tail = tail; self.tailX = tailX; self.catchingUp = catchingUp
    }

    public var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 6) {
                Circle().fill(dot).overlay(Circle().stroke(Theme.C.ink, lineWidth: 1)).frame(width: 8, height: 8)
                Text(speaker).font(.sqLabel).foregroundStyle(Theme.C.muted)
                if catchingUp { Text("Words catching up").font(.inter(10, .bold)).foregroundStyle(Theme.C.muted).italic() }
            }
            Text(text.isEmpty ? " " : text)
                .font(.inter(15 * captionScale, .bold, relativeTo: .body))
                .foregroundStyle(Theme.C.ink)
                .fixedSize(horizontal: false, vertical: true)
                .lineSpacing(2)
        }
        .padding(.horizontal, 12).padding(.vertical, 10)
        .padding(.top, tail == .upLeft ? BalloonLayout.tailSize.height : 0)
        .padding(.bottom, tail == .downLeft || tail == .downRight ? BalloonLayout.tailSize.height : 0)
        .frame(maxWidth: BalloonLayout.maxWidth, alignment: .leading)
        .background(BalloonShape(tail: tail, tailX: tailX).fill(Theme.C.paper))
        .overlay(BalloonShape(tail: tail, tailX: tailX).stroke(Theme.C.ink, lineWidth: Theme.Stroke.panel))
        .background(BalloonShape(tail: tail, tailX: tailX).fill(Theme.C.inkShadow).offset(x: 3, y: 3))
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(speaker): \(text == "· · ·" ? "transmitting" : text)")
    }
}

/// Comic caption box: "Meanwhile…" / "Heads up…" label + text.
public struct CaptionBox: View {
    let label: String
    let text: String
    public init(_ label: String = "Heads up…", _ text: String) { self.label = label; self.text = text }
    public var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(label).font(.bangers(18, relativeTo: .headline)).foregroundStyle(Theme.C.ink)
            Text(text).font(.inter(13, .semibold, relativeTo: .footnote)).foregroundStyle(Theme.C.ink).fixedSize(horizontal: false, vertical: true)
        }
        .padding(10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .panel(fill: Theme.C.goldTint, radius: Theme.Radius.caption, shadow: 3)
        .accessibilityElement(children: .combine)
    }
}
