import SwiftUI
import SquelchCore

/// Recessed "well" segmented switch with a raised paper knob that slides on a critically damped spring.
public struct WellSwitch<T: Hashable>: View {
    let options: [T]
    @Binding var selection: T
    let label: (T) -> String
    let badge: (T) -> Int
    @Namespace private var ns
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    public init(_ options: [T], selection: Binding<T>, label: @escaping (T) -> String, badge: @escaping (T) -> Int = { _ in 0 }) {
        self.options = options; self._selection = selection; self.label = label; self.badge = badge
    }

    public var body: some View {
        HStack(spacing: 2) {
            ForEach(options, id: \.self) { o in
                Button {
                    withAnimation(reduceMotion ? nil : Theme.Motion.spring) { selection = o }
                } label: {
                    HStack(spacing: 4) {
                        Text(label(o)).font(.inter(13, .heavy)).lineLimit(1).minimumScaleFactor(0.8)
                        if badge(o) > 0 {
                            Text("\(badge(o))").font(.inter(10, .heavy)).foregroundStyle(.white)
                                .padding(.horizontal, 5).background(Capsule().fill(Theme.C.red))
                        }
                    }
                    .foregroundStyle(selection == o ? Theme.C.ink : Theme.C.onBaseMuted)
                    .padding(.horizontal, 12)
                    .frame(maxWidth: .infinity, minHeight: 36)
                    .background {
                        if selection == o {
                            RoundedRectangle(cornerRadius: 9).fill(Theme.C.paper)
                                .overlay(RoundedRectangle(cornerRadius: 9).strokeBorder(Theme.C.ink, lineWidth: 2))
                                .background(RoundedRectangle(cornerRadius: 9).fill(Theme.C.inkShadow).offset(x: 2, y: 2))
                                .matchedGeometryEffect(id: "knob", in: ns)
                        }
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityAddTraits(selection == o ? .isSelected : [])
                .accessibilityLabel(badge(o) > 0 ? "\(label(o)), \(badge(o)) new" : label(o))
            }
        }
        .padding(4)
        .frame(minHeight: Theme.Space.touch)
        .background(RoundedRectangle(cornerRadius: 12).fill(Theme.C.wellTrack))
        .overlay(RoundedRectangle(cornerRadius: 12).strokeBorder(Theme.C.ink, lineWidth: 2))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.black.opacity(0.5), lineWidth: 3).blur(radius: 1).mask(RoundedRectangle(cornerRadius: 12)))
    }
}

/// Horizontally scrollable well for more than 4 channels.
public struct ScrollingWell<T: Hashable>: View {
    let options: [T]
    @Binding var selection: T
    let label: (T) -> String
    public init(_ options: [T], selection: Binding<T>, label: @escaping (T) -> String) { self.options = options; self._selection = selection; self.label = label }
    public var body: some View {
        if options.count <= 4 {
            WellSwitch(options, selection: $selection, label: label)
        } else {
            ScrollView(.horizontal, showsIndicators: false) {
                WellSwitch(options, selection: $selection, label: label).frame(minWidth: CGFloat(options.count) * 92)
            }
        }
    }
}

public struct SectionHeader: View {
    let title: String
    public init(_ title: String) { self.title = title }
    public var body: some View {
        Text(title).font(.sqSection).foregroundStyle(Theme.C.onBase).inkTextShadow(2)
            .frame(maxWidth: .infinity, alignment: .leading)
            .accessibilityAddTraits(.isHeader)
    }
}

/// Loading skeleton: paper with 40% ink lines.
public struct SkeletonPanel: View {
    let height: CGFloat
    public init(height: CGFloat = 120) { self.height = height }
    public var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            ForEach(0..<3, id: \.self) { i in
                RoundedRectangle(cornerRadius: 4).fill(Theme.C.ink.opacity(0.4)).frame(height: 10).frame(maxWidth: i == 2 ? 140 : .infinity)
            }
        }
        .padding(14)
        .frame(maxWidth: .infinity, minHeight: height, alignment: .topLeading)
        .panel()
        .accessibilityLabel("Loading")
    }
}

/// Error / offline panel with a retry button.
public struct RetryPanel: View {
    let state: LoadState
    let retry: () -> Void
    public init(_ state: LoadState, retry: @escaping () -> Void) { self.state = state; self.retry = retry }
    public var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            CaptionBox("Heads up…", message)
            Button("Try again", action: retry).buttonStyle(ComicButtonStyle(.secondary))
        }
    }
    var message: String {
        switch state {
        case .offline: "You're offline. We'll keep trying."
        case .failed(let m): m
        default: "Something went wrong."
        }
    }
}

public struct ToastView: View {
    let toast: Toast
    public init(_ toast: Toast) { self.toast = toast }
    public var body: some View {
        HStack(spacing: 10) {
            if toast.style == .stamp {
                Image(systemName: "seal.fill").font(.system(size: 22)).foregroundStyle(Theme.C.red)
            }
            VStack(alignment: .leading, spacing: 2) {
                Text(toast.title).font(.bangers(20, relativeTo: .headline)).foregroundStyle(Theme.C.ink)
                if let m = toast.message { Text(m).font(.sqBody).foregroundStyle(Theme.C.ink) }
            }
            Spacer(minLength: 0)
        }
        .padding(12)
        .panel(fill: toast.style == .warning ? Theme.C.goldTint : Theme.C.paper, radius: toast.style == .stamp ? 14 : 4)
        .rotationEffect(.degrees(toast.style == .stamp ? -2 : 0))
        .padding(.horizontal, Theme.Space.gutter)
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(.updatesFrequently)
    }
}

/// Bottom sheet: paper, 2.5 px ink top border, 22 px top radius, padding 14/16/28.
public struct SheetContainer<Content: View>: View {
    let content: Content
    public init(@ViewBuilder _ content: () -> Content) { self.content = content() }
    public var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Capsule().fill(Theme.C.ink.opacity(0.25)).frame(width: 40, height: 5).frame(maxWidth: .infinity).accessibilityHidden(true)
            content
        }
        .padding(.top, 10).padding(.horizontal, 16).padding(.bottom, 28)
        .background(UnevenRoundedRectangle(topLeadingRadius: Theme.Radius.sheet, topTrailingRadius: Theme.Radius.sheet).fill(Theme.C.paper))
        .overlay(UnevenRoundedRectangle(topLeadingRadius: Theme.Radius.sheet, topTrailingRadius: Theme.Radius.sheet).stroke(Theme.C.ink, lineWidth: Theme.Stroke.panel))
    }
}

public struct ScreenHeader: View {
    let title: String
    let back: (() -> Void)?
    public init(_ title: String, back: (() -> Void)? = nil) { self.title = title; self.back = back }
    public var body: some View {
        HStack(spacing: 12) {
            if let back { IconButton(.back, label: "Back", action: back) }
            Text(title).font(.sqTitle).foregroundStyle(Theme.C.onBase).inkTextShadow(3).lineLimit(1).minimumScaleFactor(0.6)
                .accessibilityAddTraits(.isHeader)
            Spacer()
        }
    }
}
