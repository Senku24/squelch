import SwiftUI
import CoreText
import SquelchCore

public extension Color {
    /// "#RRGGBB"
    init(hex: String) {
        let s = hex.trimmingCharacters(in: CharacterSet(charactersIn: "#"))
        let v = UInt64(s, radix: 16) ?? 0
        self.init(.sRGB, red: Double((v >> 16) & 0xFF) / 255, green: Double((v >> 8) & 0xFF) / 255, blue: Double(v & 0xFF) / 255, opacity: 1)
    }
}

/// Design tokens from design/tokens.json. Change values there first, then mirror here.
public enum Theme {
    public enum C {
        public static let base = Color(hex: "#1C2440")
        public static let paper = Color(hex: "#FBF8F1")
        public static let ink = Color(hex: "#11131B")
        public static let inkShadow = Color(hex: "#070910")
        public static let muted = Color(hex: "#5D6475")
        public static let onBase = Color(hex: "#FBF8F1")
        public static let onBaseMuted = Color(hex: "#AAB2C4")
        public static let cyan = Color(hex: "#33DCCB")
        public static let cyanTint = Color(hex: "#E4FBF7")
        public static let violet = Color(hex: "#8E7CFF")
        public static let violetTint = Color(hex: "#D9D3FF")
        public static let red = Color(hex: "#FF4A3D")
        public static let redTint = Color(hex: "#FFB4AC")
        public static let goldTint = Color(hex: "#FFE7A8")
        public static let lock = Color(hex: "#2A3248")
        public static let wellTrack = Color(hex: "#0E1326")
        public enum Map {
            public static let water = Color(hex: "#0E1524")
            public static let land = Color(hex: "#161F31")
            public static let apron = Color(hex: "#1B2638")
            public static let infield = Color(hex: "#2E5546")
            public static let runway = Color(hex: "#2A3142")
            public static let runwayMarking = Color(hex: "#E9EEF7")
            public static let taxiline = Color(hex: "#D9A441")
            public static let label = Color(hex: "#AEB8C8")
            public static let building = Color(hex: "#252E40")
        }
    }

    public enum Stroke {
        public static let panel: CGFloat = 2.5
        public static let small: CGFloat = 2
        public static let aircraft: CGFloat = 1.6
    }

    public enum Radius {
        public static let panel: CGFloat = 14
        public static let balloon: CGFloat = 18
        public static let button: CGFloat = 12
        public static let sheet: CGFloat = 22
        public static let caption: CGFloat = 4
        public static let tag: CGFloat = 5
    }

    public enum Space {
        public static let xs: CGFloat = 4, s: CGFloat = 8, m: CGFloat = 12, l: CGFloat = 16, xl: CGFloat = 22
        public static let gutter: CGFloat = 16
        public static let touch: CGFloat = 44
    }

    public enum Motion {
        /// Critically damped spring (stiffness 300, damping 2√300 ≈ 34.6): no overshoot.
        public static let spring = Animation.interpolatingSpring(stiffness: 300, damping: 34.6)
        public static let pop = Animation.easeOut(duration: 0.32)
        public static let camera: TimeInterval = 0.7
        public static let halo: TimeInterval = 1.4
        public static let breathe: TimeInterval = 2.0
        public static let digitRoll = Animation.interpolatingSpring(stiffness: 300, damping: 34.6)
        public static let handoffHold: TimeInterval = 4
    }
}

// MARK: fonts

/// Bangers (display) and Inter (text) are SIL OFL fonts. They are not vendored in design/ (the previews load them from
/// Google Fonts), so the app registers any .ttf/.otf found in its bundle's Fonts folder at launch and falls back to
/// system fonts with similar weight and width when absent. See apps/ios/Squelch/Resources/Fonts/README.md.
public enum FontRegistry {
    public static func registerFonts(in bundle: Bundle) {
        let urls = (bundle.urls(forResourcesWithExtension: "ttf", subdirectory: nil) ?? [])
            + (bundle.urls(forResourcesWithExtension: "otf", subdirectory: nil) ?? [])
            + (bundle.urls(forResourcesWithExtension: "ttf", subdirectory: "Fonts") ?? [])
            + (bundle.urls(forResourcesWithExtension: "otf", subdirectory: "Fonts") ?? [])
        for url in Set(urls) { CTFontManagerRegisterFontsForURL(url as CFURL, .process, nil) }
        cache.removeAll()
    }

    nonisolated(unsafe) static var cache: [String: Bool] = [:]

    public static func isAvailable(_ postScriptName: String) -> Bool {
        if let v = cache[postScriptName] { return v }
        let f = CTFontCreateWithName(postScriptName as CFString, 12, nil)
        let ok = (CTFontCopyPostScriptName(f) as String) == postScriptName
        cache[postScriptName] = ok
        return ok
    }
}

public extension Font {
    /// Bangers display face with Dynamic Type scaling (`relativeTo`). Never for long sentences or below 15 pt.
    static func bangers(_ size: CGFloat, relativeTo style: Font.TextStyle = .title) -> Font {
        if FontRegistry.isAvailable("Bangers-Regular") { return .custom("Bangers-Regular", size: size, relativeTo: style) }
        return .system(size: size, weight: .black, design: .default).width(.condensed)
    }

    /// Inter with weight, scaled with Dynamic Type.
    static func inter(_ size: CGFloat, _ weight: Font.Weight = .semibold, relativeTo style: Font.TextStyle = .body) -> Font {
        if FontRegistry.isAvailable("Inter-Regular") || FontRegistry.isAvailable("Inter") {
            return .custom("Inter", size: size, relativeTo: style).weight(weight)
        }
        return .system(size: size, weight: weight, design: .default)
    }

    static let sqDisplay = Font.bangers(50, relativeTo: .largeTitle)
    static let sqTitle = Font.bangers(34, relativeTo: .title)
    static let sqSection = Font.bangers(24, relativeTo: .title2)
    static let sqCodeLg = Font.bangers(34, relativeTo: .title)
    static let sqCodeMd = Font.bangers(24, relativeTo: .title3)
    static let sqBalloon = Font.inter(15, .bold, relativeTo: .body)
    static let sqBody = Font.inter(14, .semibold, relativeTo: .callout)
    static let sqLabel = Font.inter(11, .heavy, relativeTo: .caption)
    static let sqButton = Font.inter(15, .heavy, relativeTo: .headline)
    static let sqMeta = Font.inter(12, .bold, relativeTo: .footnote)
}

// MARK: material

/// Hard offset comic shadow (no blur, no glow).
public struct ComicShadow: ViewModifier {
    var offset: CGFloat
    var radius: CGFloat
    public func body(content: Content) -> some View {
        content.background(RoundedRectangle(cornerRadius: radius).fill(Theme.C.inkShadow).offset(x: offset, y: offset))
    }
}

public struct PanelStyle: ViewModifier {
    var fill: Color
    var radius: CGFloat
    var shadow: CGFloat
    var stroke: CGFloat
    @Environment(\.highContrast) private var highContrast
    public func body(content: Content) -> some View {
        content
            .background(RoundedRectangle(cornerRadius: radius).fill(fill))
            .overlay(RoundedRectangle(cornerRadius: radius).strokeBorder(Theme.C.ink, lineWidth: highContrast ? 3 : stroke))
            .modifier(ComicShadow(offset: shadow, radius: radius))
    }
}

public extension View {
    /// Paper panel: 2.5 px ink, 14 px radius, 4/4/0 shadow.
    func panel(fill: Color = Theme.C.paper, radius: CGFloat = Theme.Radius.panel, shadow: CGFloat = 4, stroke: CGFloat = Theme.Stroke.panel) -> some View {
        modifier(PanelStyle(fill: fill, radius: radius, shadow: shadow, stroke: stroke))
    }

    func comicShadow(_ offset: CGFloat = 3, radius: CGFloat = Theme.Radius.button) -> some View {
        modifier(ComicShadow(offset: offset, radius: radius))
    }

    /// Bangers headline on navy with a 4 px ink text shadow.
    func inkTextShadow(_ d: CGFloat = 4) -> some View { shadow(color: Theme.C.inkShadow, radius: 0, x: d, y: d) }
}

private struct HighContrastKey: EnvironmentKey { static let defaultValue = false }
public extension EnvironmentValues {
    /// High-contrast mode thickens strokes to 3 px (Settings).
    var highContrast: Bool {
        get { self[HighContrastKey.self] }
        set { self[HighContrastKey.self] = newValue }
    }
}

private struct CaptionScaleKey: EnvironmentKey { static let defaultValue: Double = 1 }
public extension EnvironmentValues {
    var captionScale: Double {
        get { self[CaptionScaleKey.self] }
        set { self[CaptionScaleKey.self] = newValue }
    }
}
