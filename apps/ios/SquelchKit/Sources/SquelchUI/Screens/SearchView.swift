import SwiftUI
import SquelchCore

public struct SearchView: View {
    @State var model: SearchViewModel
    @FocusState private var focused: Bool
    public init(model: SearchViewModel) { _model = State(initialValue: model) }

    public var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                HStack(spacing: 10) {
                    HStack {
                        Image(systemName: "magnifyingglass").foregroundStyle(Theme.C.muted)
                        TextField("Airport, flight, tail or center", text: $model.query)
                            .font(.inter(16, .semibold)).foregroundStyle(Theme.C.ink)
                            .focused($focused)
                            .autocorrectionDisabled()
                            .submitLabel(.search)
                    }
                    .padding(.horizontal, 12).frame(minHeight: Theme.Space.touch).panel(radius: 12, shadow: 2)
                    Button("Cancel") { model.app.router.dismissSheet() }.font(.sqButton).foregroundStyle(Theme.C.onBase)
                }
                WellSwitch(SearchScope.allCases, selection: $model.scope, label: \.title)
                content
                Button { model.requestAirport() } label: {
                    HStack(spacing: 10) {
                        BurstSticker("NEW?", rotation: -8).scaleEffect(0.7).frame(width: 70, height: 50)
                        Text(model.footerText).font(.inter(13, .heavy)).foregroundStyle(Theme.C.ink).multilineTextAlignment(.leading)
                        Spacer(minLength: 0)
                    }
                    .padding(10).panel()
                }
                .buttonStyle(.plain)
            }
            .padding(Theme.Space.gutter)
        }
        .screenBackground()
        .onAppear { focused = true }
        .task { await model.onAppear() }
    }

    @ViewBuilder var content: some View {
        if model.showsRecent {
            if !model.recent.isEmpty {
                SectionHeader("Recent")
                ForEach(model.recent, id: \.self) { q in
                    Button { model.useRecent(q) } label: {
                        Text(q).font(.inter(15, .heavy)).foregroundStyle(Theme.C.ink).frame(maxWidth: .infinity, minHeight: Theme.Space.touch, alignment: .leading)
                            .padding(.horizontal, 12).panel(shadow: 2)
                    }.buttonStyle(.plain)
                }
            }
        } else {
            switch model.state {
            case .loading: ProgressView().tint(Theme.C.cyan).frame(maxWidth: .infinity)
            case .empty:
                CaptionBox("Heads up…", model.noResultsText)
            case .offline, .failed: RetryPanel(model.state) { Task { await model.run(model.trimmed) } }
            default: results
            }
        }
    }

    @ViewBuilder var results: some View {
        let r = model.results
        if let flights = r.flights, !flights.isEmpty {
            SectionHeader("Flights")
            ForEach(flights, id: \.icao24) { a in
                ResultRow(code: a.displayCallsign, title: a.flightNumber ?? a.displayCallsign, sub: a.routeLine, chip: "Follow", tint: Theme.C.violetTint) { model.follow(a) }
            }
        }
        if let airports = r.airports, !airports.isEmpty {
            SectionHeader("Airports")
            ForEach(airports, id: \.icao) { a in
                ResultRow(code: a.code, title: a.name ?? "", sub: a.city ?? "", chip: (a.hasAudio ?? false) && model.app.edition.isAudioEdition ? "Listen" : "Map", tint: Theme.C.cyanTint) {
                    Task { await model.listen(a) }
                }
            }
        }
        if let centers = r.centers, !centers.isEmpty {
            SectionHeader("Centers")
            ForEach(centers, id: \.id) { c in
                ResultRow(code: c.ident ?? "", title: c.name ?? "", sub: (c.kind ?? "").uppercased(), chip: nil, tint: Theme.C.cyanTint) {}
            }
        }
    }
}

struct ResultRow: View {
    let code: String
    let title: String
    let sub: String
    let chip: String?
    let tint: Color
    let action: () -> Void
    var body: some View {
        HStack(spacing: 12) {
            Text(code).font(.sqCodeMd).foregroundStyle(Theme.C.ink).frame(minWidth: 64, alignment: .leading).lineLimit(1).minimumScaleFactor(0.6)
            VStack(alignment: .leading, spacing: 1) {
                Text(title).font(.inter(14, .heavy)).foregroundStyle(Theme.C.ink).lineLimit(1)
                Text(sub).font(.inter(12, .semibold)).foregroundStyle(Theme.C.muted).lineLimit(1)
            }
            Spacer(minLength: 4)
            if let chip { ActionChip(chip, tint: tint, action: action) }
        }
        .padding(.horizontal, 12).padding(.vertical, 8).panel(shadow: 3)
        .accessibilityElement(children: .combine)
    }
}
