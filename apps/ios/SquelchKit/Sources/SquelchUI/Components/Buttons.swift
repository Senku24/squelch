import SwiftUI
import SquelchCore

public enum ComicButtonKind { case primary, secondary, violet, danger }

/// Primary (cyan) and secondary (white) comic buttons; pressed moves 2 px and shrinks the shadow.
public struct ComicButtonStyle: ButtonStyle {
    var kind: ComicButtonKind
    var fullWidth: Bool
    public init(_ kind: ComicButtonKind = .primary, fullWidth: Bool = false) { self.kind = kind; self.fullWidth = fullWidth }

    public func makeBody(configuration: Configuration) -> some View {
        let fill: Color = switch kind {
        case .primary: Theme.C.cyan
        case .secondary: .white
        case .violet: Theme.C.violet
        case .danger: Theme.C.red
        }
        let pressed = configuration.isPressed
        return configuration.label
            .font(.sqButton)
            .foregroundStyle(kind == .danger ? Color.white : Theme.C.ink)
            .padding(.horizontal, 16)
            .frame(minHeight: Theme.Space.touch)
            .frame(maxWidth: fullWidth ? .infinity : nil)
            .background(RoundedRectangle(cornerRadius: Theme.Radius.button).fill(fill))
            .overlay(RoundedRectangle(cornerRadius: Theme.Radius.button).strokeBorder(Theme.C.ink, lineWidth: Theme.Stroke.panel))
            .background(RoundedRectangle(cornerRadius: Theme.Radius.button).fill(Theme.C.inkShadow).offset(x: pressed ? 1 : 3, y: pressed ? 1 : 3))
            .offset(x: pressed ? 2 : 0, y: pressed ? 2 : 0)
            .animation(Theme.Motion.spring, value: pressed)
            .contentShape(Rectangle())
    }
}

public enum IconGlyph: String {
    case search = "magnifyingglass", logbook = "book.closed", cube = "cube", recenter = "scope", back = "chevron.left",
         close = "xmark", download = "arrow.down.to.line", share = "square.and.arrow.up", settings = "gearshape",
         play = "play.fill", pause = "pause.fill", back15 = "gobackward.15", fwd15 = "goforward.15", transcript = "text.bubble",
         lock = "lock.fill", plus = "plus", bell = "bell", learn = "graduationcap"
}

/// 44×44 paper icon button with outline. Always carries an accessibility label.
public struct IconButton: View {
    let glyph: IconGlyph
    let label: String
    let fill: Color
    let action: () -> Void
    public init(_ glyph: IconGlyph, label: String, fill: Color = Theme.C.paper, action: @escaping () -> Void) {
        self.glyph = glyph; self.label = label; self.fill = fill; self.action = action
    }
    public var body: some View {
        Button(action: action) {
            Image(systemName: glyph.rawValue)
                .font(.system(size: 18, weight: .bold))
                .foregroundStyle(Theme.C.ink)
                .frame(width: Theme.Space.touch, height: Theme.Space.touch)
                .background(RoundedRectangle(cornerRadius: Theme.Radius.button).fill(fill))
                .overlay(RoundedRectangle(cornerRadius: Theme.Radius.button).strokeBorder(Theme.C.ink, lineWidth: Theme.Stroke.small))
                .comicShadow(2)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
    }
}

/// Round cyan play/pause.
public struct PlayButton: View {
    let playing: Bool
    let size: CGFloat
    let action: () -> Void
    public init(playing: Bool, size: CGFloat = 48, action: @escaping () -> Void) { self.playing = playing; self.size = size; self.action = action }
    public var body: some View {
        Button(action: action) {
            Image(systemName: playing ? "pause.fill" : "play.fill")
                .font(.system(size: size * 0.4, weight: .black))
                .foregroundStyle(Theme.C.ink)
                .frame(width: size, height: size)
                .background(Circle().fill(Theme.C.cyan))
                .overlay(Circle().strokeBorder(Theme.C.ink, lineWidth: Theme.Stroke.panel))
                .background(Circle().fill(Theme.C.inkShadow).offset(x: 3, y: 3))
        }
        .buttonStyle(.plain)
        .accessibilityLabel(playing ? "Pause" : "Play")
    }
}

/// Small tinted action chip ("Follow" violet tint, "Listen" cyan tint).
public struct ActionChip: View {
    let title: String
    let tint: Color
    let action: () -> Void
    public init(_ title: String, tint: Color, action: @escaping () -> Void) { self.title = title; self.tint = tint; self.action = action }
    public var body: some View {
        Button(action: action) {
            Text(title).font(.sqLabel).foregroundStyle(Theme.C.ink)
                .padding(.horizontal, 12).frame(minHeight: 32)
                .background(Capsule().fill(tint))
                .overlay(Capsule().strokeBorder(Theme.C.ink, lineWidth: Theme.Stroke.small))
        }
        .buttonStyle(.plain)
        .frame(minHeight: Theme.Space.touch)
        .contentShape(Rectangle())
    }
}
