import SwiftUI
import WidgetKit
import ActivityKit
import SquelchCore

@main
struct SquelchWidgetBundle: WidgetBundle {
    var body: some Widget {
        PinnedAirportsWidget()
        FollowLiveActivity()
    }
}

// MARK: palette (subset of design/tokens.json; the widget does not link SquelchUI)

enum WidgetPalette {
    static let base = Color(red: 0x1C / 255, green: 0x24 / 255, blue: 0x40 / 255)
    static let paper = Color(red: 0xFB / 255, green: 0xF8 / 255, blue: 0xF1 / 255)
    static let ink = Color(red: 0x11 / 255, green: 0x13 / 255, blue: 0x1B / 255)
    static let cyan = Color(red: 0x33 / 255, green: 0xDC / 255, blue: 0xCB / 255)
    static let violet = Color(red: 0x8E / 255, green: 0x7C / 255, blue: 0xFF / 255)
    static let red = Color(red: 0xFF / 255, green: 0x4A / 255, blue: 0x3D / 255)
}

// MARK: pinned airports (home screen + lock screen)

struct PinnedEntry: TimelineEntry {
    let date: Date
    let airports: [WidgetAirport]
}

struct PinnedProvider: TimelineProvider {
    static var appGroup: String {
        let s = Bundle.main.object(forInfoDictionaryKey: "SquelchAppGroup") as? String
        return (s?.isEmpty == false && s?.contains("$(") == false) ? s! : "group.com.example.squelch"
    }

    static func load() -> [WidgetAirport] {
        guard let d = UserDefaults(suiteName: appGroup)?.data(forKey: WidgetAirport.defaultsKey),
              let items = try? JSONDecoder().decode([WidgetAirport].self, from: d) else { return [] }
        return items
    }

    static let sample = [WidgetAirport(code: "SFO", feedID: "sample", label: "SFO Tower", listeners: 412, live: true),
                         WidgetAirport(code: "JFK", feedID: "sample2", label: "JFK Tower", listeners: 1203, live: true)]

    func placeholder(in context: Context) -> PinnedEntry { PinnedEntry(date: .now, airports: Self.sample) }
    func getSnapshot(in context: Context, completion: @escaping (PinnedEntry) -> Void) {
        let items = Self.load()
        completion(PinnedEntry(date: .now, airports: items.isEmpty && context.isPreview ? Self.sample : items))
    }
    func getTimeline(in context: Context, completion: @escaping (Timeline<PinnedEntry>) -> Void) {
        completion(Timeline(entries: [PinnedEntry(date: .now, airports: Self.load())], policy: .after(.now.addingTimeInterval(15 * 60))))
    }
}

struct PinnedAirportsWidget: Widget {
    var body: some WidgetConfiguration {
        StaticConfiguration(kind: "PinnedAirports", provider: PinnedProvider()) { entry in
            PinnedAirportsView(entry: entry)
                .containerBackground(WidgetPalette.base, for: .widget)
        }
        .configurationDisplayName("Pinned airports")
        .description("Tap an airport to start listening.")
        .supportedFamilies([.systemSmall, .systemMedium, .accessoryRectangular, .accessoryInline])
    }
}

struct PinnedAirportsView: View {
    let entry: PinnedEntry
    @Environment(\.widgetFamily) private var family

    var body: some View {
        switch family {
        case .accessoryInline:
            if let a = entry.airports.first { Text("\(a.code) \(a.live ? "on air" : "quiet")") } else { Text(APP_NAME) }
        case .accessoryRectangular:
            VStack(alignment: .leading, spacing: 2) {
                Text(APP_NAME).font(.caption2.weight(.heavy))
                ForEach(entry.airports.prefix(2), id: \.feedID) { a in
                    Text("\(a.code) · \(a.live ? "ON AIR" : "OFF AIR")").font(.caption.weight(.semibold))
                }
                if entry.airports.isEmpty { Text("Pin an airport in the app").font(.caption) }
            }
            .widgetURL(entry.airports.first.map { URL(string: "squelch://feed/\($0.feedID)")! })
        default:
            if entry.airports.isEmpty {
                VStack(spacing: 6) {
                    Text(APP_NAME.uppercased()).font(.system(size: 18, weight: .black)).foregroundStyle(WidgetPalette.paper)
                    Text("Pin an airport in the app to see it here.").font(.caption).foregroundStyle(WidgetPalette.paper.opacity(0.8)).multilineTextAlignment(.center)
                }
            } else {
                VStack(alignment: .leading, spacing: 8) {
                    ForEach(entry.airports.prefix(family == .systemSmall ? 2 : 4), id: \.feedID) { a in
                        Link(destination: URL(string: "squelch://feed/\(a.feedID)")!) { row(a) }
                    }
                    Spacer(minLength: 0)
                }
            }
        }
    }

    private func row(_ a: WidgetAirport) -> some View {
        HStack(spacing: 8) {
            Text(a.code).font(.system(size: 20, weight: .black)).foregroundStyle(WidgetPalette.paper)
            VStack(alignment: .leading, spacing: 0) {
                Text(a.live ? "ON AIR" : "OFF AIR").font(.system(size: 10, weight: .heavy))
                    .foregroundStyle(a.live ? WidgetPalette.red : WidgetPalette.paper.opacity(0.6))
                Text("\(a.listeners) listening").font(.system(size: 11, weight: .semibold)).foregroundStyle(WidgetPalette.paper.opacity(0.8))
            }
            Spacer(minLength: 0)
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel("\(a.label), \(a.live ? "on air" : "off air"), \(a.listeners) listening")
    }
}

// MARK: followed flight Live Activity

struct FollowLiveActivity: Widget {
    var body: some WidgetConfiguration {
        ActivityConfiguration(for: FollowActivityAttributes.self) { context in
            VStack(alignment: .leading, spacing: 6) {
                HStack {
                    Text(context.attributes.callsign).font(.system(size: 22, weight: .black)).foregroundStyle(WidgetPalette.paper)
                    Spacer()
                    if let alt = context.state.altitudeFt { Text("\(alt.formatted()) ft").font(.headline.monospacedDigit()).foregroundStyle(WidgetPalette.cyan) }
                }
                Text(context.attributes.route).font(.caption.weight(.semibold)).foregroundStyle(WidgetPalette.paper.opacity(0.8))
                Text("Tuned to \(context.state.controller)").font(.caption.weight(.heavy)).foregroundStyle(WidgetPalette.violet)
                if let line = context.state.lastLine { Text("“\(line)”").font(.footnote).foregroundStyle(WidgetPalette.paper).lineLimit(2) }
            }
            .padding()
            .activityBackgroundTint(WidgetPalette.base)
        } dynamicIsland: { context in
            DynamicIsland {
                DynamicIslandExpandedRegion(.leading) { Text(context.attributes.callsign).font(.headline.weight(.black)) }
                DynamicIslandExpandedRegion(.trailing) {
                    if let alt = context.state.altitudeFt { Text("\(alt.formatted()) ft").monospacedDigit() }
                }
                DynamicIslandExpandedRegion(.bottom) {
                    VStack(alignment: .leading) {
                        Text(context.state.controller).font(.caption.weight(.heavy)).foregroundStyle(WidgetPalette.violet)
                        if let line = context.state.lastLine { Text(line).font(.caption).lineLimit(2) }
                    }
                }
            } compactLeading: {
                Image(systemName: "airplane").foregroundStyle(WidgetPalette.cyan)
            } compactTrailing: {
                Text(context.attributes.callsign).font(.caption2.weight(.heavy))
            } minimal: {
                Image(systemName: "airplane").foregroundStyle(WidgetPalette.cyan)
            }
        }
    }
}
