import SwiftUI
import SquelchCore

public struct HomeView: View {
    @State var model: HomeViewModel
    public init(model: HomeViewModel) { _model = State(initialValue: model) }

    public var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                header
                WellSwitch(HomeViewModel.Tab.allCases, selection: $model.tab, label: \.rawValue,
                           badge: { $0 == .alerts ? model.unreadAlerts : 0 })
                if model.tab == .alerts { alertsList } else { feed }
            }
            .padding(Theme.Space.gutter)
        }
        .refreshable { await model.load() }
        .screenBackground()
        .hideSystemNavBar()
        .task { model.onAppear(); await model.load() }
    }

    var header: some View {
        HStack(spacing: 10) {
            Text(APP_NAME.uppercased()).font(.sqTitle).foregroundStyle(Theme.C.onBase).inkTextShadow(3).accessibilityAddTraits(.isHeader)
            Spacer()
            IconButton(.search, label: "Search") { model.app.router.present(.search) }
            IconButton(.logbook, label: "My logbook") { model.app.router.push(.logbook) }
            IconButton(.settings, label: "Settings") { model.app.router.present(.settings) }
        }
    }

    @ViewBuilder var feed: some View {
        switch model.state {
        case .loading, .idle:
            SkeletonPanel(height: 96)
            SkeletonPanel(height: 220)
            HStack(spacing: 12) { SkeletonPanel(); SkeletonPanel() }
        case .offline, .failed:
            RetryPanel(model.state) { Task { await model.load() } }
        default:
            SectionHeader("Pinned")
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 12) {
                    ForEach(model.pinned, id: \.id) { f in
                        Button { model.open(f) } label: {
                            AirportCard(code: f.airportCode, city: f.facility?.name ?? f.label, count: f.listeners ?? 0, live: f.state == .live)
                        }
                        .buttonStyle(.plain)
                        .contextMenu { Button("Unpin", role: .destructive) { model.unpin(f) } }
                    }
                    Button { model.app.router.present(.search) } label: {
                        VStack(spacing: 4) { Image(systemName: "plus").font(.system(size: 22, weight: .black)); Text("Pin").font(.sqCodeMd) }
                            .foregroundStyle(Theme.C.ink).frame(width: 96, height: 96).panel(fill: Theme.C.cyanTint)
                    }
                    .buttonStyle(.plain).accessibilityLabel("Pin an airport")
                }
                .padding(.vertical, 6).padding(.trailing, 6)
            }
            if model.pinned.isEmpty {
                CaptionBox("Heads up…", "Pin airports to see them here. Tap + to find one near you.")
            }
            if let top = model.happeningNow {
                SectionHeader("Happening now")
                Button { model.open(top) } label: { EventCard(top) }.buttonStyle(.plain)
                HStack(alignment: .top, spacing: 12) {
                    ForEach(model.secondaryPanels, id: \.id) { e in
                        Button { model.open(e) } label: { EventCard(e, compact: true) }.buttonStyle(.plain)
                    }
                }
            }
            ForEach(model.moreSections, id: \.id) { s in
                SectionHeader(s.title ?? "")
                ForEach(s.cards ?? [], id: \.id) { e in
                    Button { model.open(e) } label: { EventCard(e, compact: true) }.buttonStyle(.plain)
                }
            }
            if model.nextCursor != nil {
                ProgressView().tint(Theme.C.cyan).frame(maxWidth: .infinity).task { await model.loadMore() }
            }
        }
    }

    @ViewBuilder var alertsList: some View {
        if model.alerts.isEmpty {
            CaptionBox("Heads up…", model.emptyAlertsText)
        } else {
            ForEach(model.alerts, id: \.id) { e in
                Button { model.open(e) } label: { AlertRow(event: e) }.buttonStyle(.plain)
            }
        }
    }
}

struct AlertRow: View {
    let event: Event
    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            Sticker(event.eventType?.displayName ?? "Alert", fill: event.severityLevel == .high ? Theme.C.red : Theme.C.violet)
            VStack(alignment: .leading, spacing: 2) {
                Text(event.title ?? "").font(.inter(14, .heavy)).foregroundStyle(Theme.C.ink)
                Text(event.metadataLine()).font(.sqMeta).foregroundStyle(Theme.C.muted)
            }
            Spacer(minLength: 0)
        }
        .padding(12).panel(shadow: 3)
        .accessibilityElement(children: .combine)
    }
}

public struct AlertHistoryView: View {
    @State var model: HomeViewModel
    public init(model: HomeViewModel) { _model = State(initialValue: model) }
    public var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 12) {
                ScreenHeader("Alerts") { model.app.router.pop() }
                if model.alerts.isEmpty { CaptionBox("Heads up…", model.emptyAlertsText) }
                ForEach(model.alerts, id: \.id) { e in Button { model.open(e) } label: { AlertRow(event: e) }.buttonStyle(.plain) }
            }
            .padding(Theme.Space.gutter)
        }
        .screenBackground()
        .task { await model.load() }
    }
}

/// UK / India home: law notice, live traffic, live map panel, Learn ATC, North American airports on air.
public struct EditionHomeView: View {
    @State var model: EditionHomeViewModel
    public init(model: EditionHomeViewModel) { _model = State(initialValue: model) }

    public var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    Text(APP_NAME.uppercased()).font(.sqTitle).foregroundStyle(Theme.C.onBase).inkTextShadow(3)
                    Text(model.editionLabel).font(.bangers(20)).foregroundStyle(Theme.C.cyan)
                    Spacer()
                    IconButton(.search, label: "Search") { model.app.router.present(.search) }
                    IconButton(.settings, label: "Settings") { model.app.router.present(.settings) }
                }
                CaptionBox("Heads up…", model.notice)
                if model.state == .loading { SkeletonPanel(height: 96) }
                if model.state == .offline || model.state == .empty && model.app.isOffline { RetryPanel(.offline) { Task { await model.load() } } }
                SectionHeader("Live traffic")
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 12) {
                        ForEach(model.airports, id: \.icao) { a in
                            Button { model.open(a) } label: {
                                AirportCard(code: a.code, city: a.city ?? "", count: a.aircraftInAir ?? 0, countSuffix: "flying", live: true)
                            }.buttonStyle(.plain)
                        }
                    }.padding(.vertical, 6).padding(.trailing, 6)
                }
                if let first = model.airports.first {
                    Button { model.open(first) } label: {
                        MapThumbnail().frame(height: 160).clipShape(RoundedRectangle(cornerRadius: Theme.Radius.panel - 2)).panel()
                            .overlay(alignment: .bottomLeading) { Text("Open the live map").font(.sqLabel).padding(8).background(Theme.C.paper).padding(10) }
                    }
                    .buttonStyle(.plain).accessibilityLabel("Open the live map for \(first.code)")
                }
                if let l = model.featuredLesson {
                    SectionHeader("Learn ATC")
                    LessonCard(lesson: l) { model.openLesson(l) }
                    Button("All lessons") { model.app.router.push(.lessons) }.buttonStyle(ComicButtonStyle(.secondary))
                }
                if !model.onAir.isEmpty {
                    SectionHeader("On air in North America")
                    HStack(spacing: 10) {
                        ForEach(model.onAir, id: \.id) { f in
                            Button { model.open(f) } label: {
                                HStack(spacing: 6) { Text(f.airportCode).font(.sqCodeMd); Text("on air").font(.sqLabel); LiveDot() }
                                    .foregroundStyle(Theme.C.ink).padding(10).panel(shadow: 3)
                            }.buttonStyle(.plain)
                        }
                    }
                }
            }
            .padding(Theme.Space.gutter)
        }
        .screenBackground()
        .hideSystemNavBar()
        .task { await model.load() }
    }
}

struct LessonCard: View {
    let lesson: LessonSummary
    let play: () -> Void
    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("Lesson \(lesson.ordinal ?? 1)\(lesson.steps.map { " · \($0) steps" } ?? "")").font(.sqMeta).foregroundStyle(Theme.C.muted)
            Text(lesson.title ?? "").font(.inter(17, .heavy)).foregroundStyle(Theme.C.ink)
            ProgressView(value: Double(lesson.progressStep ?? 0), total: Double(max(lesson.steps ?? 1, 1))).tint(Theme.C.cyan)
            Button("Play lesson", action: play).buttonStyle(ComicButtonStyle(.primary))
        }
        .padding(14).panel()
    }
}
