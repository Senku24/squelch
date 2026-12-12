import SwiftUI
import SquelchCore

public struct LogbookView: View {
    @State var model: LogbookViewModel
    public init(model: LogbookViewModel) { _model = State(initialValue: model) }
    let columns = [GridItem(.flexible()), GridItem(.flexible()), GridItem(.flexible())]

    public var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                ScreenHeader("My logbook") { model.app.router.pop() }
                if model.state == .loading { SkeletonPanel(height: 90) }
                if case .failed = model.state { RetryPanel(model.state) { Task { await model.load() } } }
                if model.state == .offline { RetryPanel(.offline) { Task { await model.load() } } }
                HStack(spacing: 10) {
                    stat(Formatters.count(Int(model.logbook.hoursListened ?? 0)), "hours listened")
                    stat(Formatters.count(model.logbook.streakDays ?? 0), "days in a row")
                    stat(Formatters.count(model.logbook.airportsHeard ?? 0), "airports")
                }
                if model.isNewUser && model.state == .loaded {
                    CaptionBox("Heads up…", "Listen for 5 minutes to start your streak.")
                }
                HStack(alignment: .firstTextBaseline) {
                    SectionHeader("Stamps")
                    Text(model.stampsHeader).font(.sqMeta).foregroundStyle(Theme.C.onBaseMuted)
                }
                LazyVGrid(columns: columns, spacing: 16) {
                    ForEach(Array(model.stamps.enumerated()), id: \.offset) { i, s in
                        Button { model.app.router.present(.stamp(s.id ?? "")) } label: {
                            VStack(spacing: 6) {
                                StampView(title: s.title ?? "", locked: s.locked ?? true, index: i)
                                Text(s.description ?? "").font(.inter(11, .semibold)).foregroundStyle(Theme.C.onBaseMuted).multilineTextAlignment(.center).lineLimit(2)
                            }
                        }.buttonStyle(.plain)
                    }
                }
                if let recent = model.logbook.recent, !recent.isEmpty {
                    SectionHeader("Recently heard")
                    ForEach(recent, id: \.id) { e in
                        Button { if let id = e.id { model.app.router.push(.replay(.event(id))) } } label: {
                            HStack(spacing: 12) {
                                Text(e.airportCode).font(.sqCodeMd).foregroundStyle(Theme.C.ink).frame(width: 56, alignment: .leading)
                                Text(e.title ?? "").font(.inter(14, .heavy)).foregroundStyle(Theme.C.ink).lineLimit(2)
                                Spacer()
                                Text(e.detectedDate.map { Formatters.relative($0) } ?? "").font(.sqMeta).foregroundStyle(Theme.C.muted)
                            }.padding(12).panel(shadow: 3)
                        }.buttonStyle(.plain)
                    }
                }
            }
            .padding(Theme.Space.gutter)
        }
        .screenBackground()
        .task { await model.load() }
    }

    func stat(_ value: String, _ label: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            RollingNumber(value, font: .sqTitle)
            Text(label).font(.inter(11, .bold)).foregroundStyle(Theme.C.muted)
        }
        .padding(10).frame(maxWidth: .infinity, alignment: .leading).panel(shadow: 3)
        .accessibilityElement(children: .combine)
    }
}

public struct StampDetailSheet: View {
    let stampID: String
    @Environment(AppModel.self) private var app
    @State private var stamp: Stamp?
    @State private var dropped = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    public init(stampID: String) { self.stampID = stampID }
    public var body: some View {
        VStack(spacing: 14) {
            if let s = stamp {
                StampView(title: s.title ?? "", locked: s.locked ?? true, index: 0)
                    .scaleEffect(1.4)
                    .rotationEffect(.degrees(dropped || reduceMotion ? 0 : 6))
                    .padding(30)
                Text(s.title ?? "").font(.sqTitle).foregroundStyle(Theme.C.ink)
                Text(s.description ?? "").font(.sqBody).foregroundStyle(Theme.C.muted).multilineTextAlignment(.center)
                if let d = ISO8601.date(s.awardedAt) { Text("Earned \(Formatters.relative(d))").font(.sqMeta).foregroundStyle(Theme.C.ink) }
                else { Text("How to earn: \(s.description ?? "keep listening")").font(.sqMeta).foregroundStyle(Theme.C.ink) }
                if !(s.locked ?? true) {
                    ShareLink(item: "I earned the \(s.title ?? "") stamp on \(APP_NAME).").buttonStyle(ComicButtonStyle(.secondary))
                }
            } else { ProgressView() }
        }
        .padding(Theme.Space.gutter)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(Theme.C.paper.ignoresSafeArea())
        .task {
            stamp = (try? await app.api.logbook())?.stamps?.first { $0.id == stampID }
            withAnimation(reduceMotion ? nil : Theme.Motion.spring) { dropped = true }
        }
    }
}

public struct SettingsView: View {
    @State var model: SettingsViewModel
    @Environment(\.openURL) private var openURL
    public init(model: SettingsViewModel) { _model = State(initialValue: model) }

    private func binding<T>(_ kp: WritableKeyPath<UserPreferences, T>) -> Binding<T> {
        Binding(get: { model.prefs[keyPath: kp] }, set: { v in model.update { $0[keyPath: kp] = v } })
    }

    public var body: some View {
        NavigationStack {
            Form {
                Section("Home airport") {
                    HStack {
                        Text(model.homeFeed?.displayTitle ?? "Not set")
                        Spacer()
                        if !model.canChangeHome { Image(systemName: "lock.fill").foregroundStyle(.secondary) }
                    }
                    if let note = model.homeChangeNote { Text(note).font(.footnote).foregroundStyle(.secondary) }
                    else { Button("Change home airport") { model.app.router.dismissSheet(); model.app.router.present(.search) } }
                }
                Section {
                    ForEach(model.prefs.alertAirports, id: \.self) { icao in
                        HStack { Text(Formatters.airportCode(icao)); Spacer(); Button("Remove", role: .destructive) { model.removeAlertAirport(icao) } }
                    }
                    if let home = model.homeFeed?.airportIcao, !model.prefs.alertAirports.contains(home) {
                        Button("Add \(Formatters.airportCode(home))") { model.addAlertAirport(home) }
                    }
                    ForEach(EventType.allCases.filter { $0 != .hijack }, id: \.self) { t in
                        Toggle(t.displayName, isOn: Binding(get: { model.prefs.alertTypes.contains(t.rawValue) }, set: { _ in model.toggleAlertType(t) }))
                            .disabled(!model.isPremium && t != .emergency && t != .bird_strike && t != .runway_incursion)
                    }
                    Toggle("Banter", isOn: binding(\.includeBanter))
                    Toggle("Quiet hours", isOn: binding(\.quietHoursEnabled))
                    if model.prefs.quietHoursEnabled {
                        TextField("Start (22:00)", text: binding(\.quietStart))
                        TextField("End (07:00)", text: binding(\.quietEnd))
                    }
                    Stepper("Daily cap: \(model.prefs.dailyCap)", value: binding(\.dailyCap), in: 0...20)
                    Button(model.saving ? "Saving…" : "Save alerts") { Task { await model.saveAlerts() } }
                } header: { Text("Alerts") } footer: {
                    Text(model.isPremium ? "Alerts for every airport you add." : "Free: 1 airport, high severity only.")
                }
                Section("Audio") {
                    Toggle("Stop audio when I leave the app", isOn: binding(\.stopAudioWhenLeaving))
                    Toggle("Auto camera", isOn: binding(\.autoCamera))
                    Toggle("Read transmissions aloud", isOn: binding(\.readTransmissionsAloud))
                }
                Section("Captions") {
                    Picker("Text size", selection: binding(\.captionTextSize)) {
                        ForEach(CaptionTextSize.allCases, id: \.self) { Text($0.title).tag($0) }
                    }
                    Toggle("High contrast", isOn: binding(\.highContrast))
                }
                Section {
                    LabeledContent("Edition", value: model.editionText)
                } footer: { Text(model.editionExplanation) }
                Section("Premium") {
                    LabeledContent("Plan", value: model.planName)
                    if model.isPremium { Button("Manage in App Store") { openURL(AppInfo.manageSubscriptionsURL) } }
                    else { Button("See Premium") { model.openPremium() } }
                    Button("Restore purchase") { Task { await model.restore() } }
                }
                Section("Privacy") {
                    Button(model.exportRequested ? "Export requested" : "Export my data") { Task { await model.exportData() } }.disabled(model.exportRequested)
                    Button("Delete account", role: .destructive) { model.confirmDelete = true }
                }
                Section {
                    NavigationLink("About") { AboutView(embedded: true) }
                }
                if let e = model.error { Section { Text(e).foregroundStyle(.red) } }
            }
            .navigationTitle("Settings")
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("Done") { model.app.router.dismissSheet() } } }
            .confirmationDialog("Delete your account?", isPresented: $model.confirmDelete, titleVisibility: .visible) {
                Button("Delete account and data", role: .destructive) { Task { await model.deleteAccount() } }
            } message: {
                Text("We delete your account, logbook, clips and alerts within 30 days. Subscriptions are managed by the App Store and must be cancelled there.")
            }
        }
        .task { await model.load() }
    }
}

public struct AboutView: View {
    var embedded = false
    @Environment(AppModel.self) private var app
    public init(embedded: Bool = false) { self.embedded = embedded }
    public var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                if !embedded { ScreenHeader("About") { app.router.pop() } }
                Text(APP_NAME).font(.sqTitle).foregroundStyle(Theme.C.onBase).inkTextShadow(3)
                VStack(alignment: .leading, spacing: 10) {
                    Text("Attributions").font(.bangers(20)).foregroundStyle(Theme.C.ink)
                    Text(AppInfo.adsbAttribution).font(.sqBody).foregroundStyle(Theme.C.ink)
                    Text("Map data \(AppInfo.osmAttribution)").font(.sqBody).foregroundStyle(Theme.C.ink)
                    Text(AppInfo.fontAttribution).font(.sqBody).foregroundStyle(Theme.C.ink)
                    Text("Audio comes only from our own receivers.").font(.sqBody).foregroundStyle(Theme.C.muted)
                }
                .padding(14).frame(maxWidth: .infinity, alignment: .leading).panel()
            }
            .padding(Theme.Space.gutter)
        }
        .screenBackground()
    }
}

public struct AirportRequestView: View {
    @State var model: AirportRequestViewModel
    public init(model: AirportRequestViewModel) { _model = State(initialValue: model) }
    public var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                ScreenHeader("Request an airport") { model.app.router.pop() }
                TextField("ICAO code, e.g. KPDX", text: $model.query)
                    .font(.inter(16, .semibold)).foregroundStyle(Theme.C.ink).autocorrectionDisabled()
                    .padding(.horizontal, 12).frame(minHeight: Theme.Space.touch).panel(radius: 12, shadow: 2)
                if model.canRequestNew {
                    Button("Request \(model.query.uppercased())") { Task { await model.vote(model.query.uppercased()) } }.buttonStyle(ComicButtonStyle(.primary))
                }
                if model.state == .loading { SkeletonPanel() }
                if model.state == .offline || { if case .failed = model.state { return true }; return false }() {
                    RetryPanel(model.state) { Task { await model.load() } }
                }
                ForEach(model.filtered) { r in
                    HStack(spacing: 12) {
                        Text(Formatters.airportCode(r.airportIcao)).font(.sqCodeMd).foregroundStyle(Theme.C.ink).frame(width: 60, alignment: .leading)
                        VStack(alignment: .leading, spacing: 2) {
                            RollingNumber("\(Formatters.count(r.votes)) votes", font: .inter(14, .heavy))
                            Text(r.statusLabel).font(.sqMeta).foregroundStyle(Theme.C.muted)
                        }
                        Spacer()
                        Button(r.youVoted == true ? "Voted" : "Vote") { Task { await model.vote(r.airportIcao) } }
                            .buttonStyle(ComicButtonStyle(r.youVoted == true ? .secondary : .primary))
                            .disabled(r.youVoted == true || model.voting == r.airportIcao)
                    }
                    .padding(12).panel(shadow: 3)
                }
            }
            .padding(Theme.Space.gutter)
        }
        .screenBackground()
        .task { await model.load() }
    }
}
