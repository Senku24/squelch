import SwiftUI
import SquelchCore

public struct LessonsView: View {
    @State var model: LessonsViewModel
    public init(model: LessonsViewModel) { _model = State(initialValue: model) }
    public var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                ScreenHeader("Learn ATC") { model.app.router.pop() }
                if model.state == .loading { SkeletonPanel() }
                if model.state == .empty { CaptionBox("Heads up…", "No lessons yet for your edition.") }
                if model.state == .offline { RetryPanel(.offline) { Task { await model.load() } } }
                ForEach(model.tracks, id: \.0) { track, lessons in
                    SectionHeader(track)
                    ForEach(lessons, id: \.id) { l in
                        Button { model.open(l) } label: {
                            HStack(spacing: 12) {
                                Text("\(l.ordinal ?? 0)").font(.sqCodeMd).foregroundStyle(Theme.C.ink).frame(width: 30)
                                VStack(alignment: .leading, spacing: 4) {
                                    Text(l.title ?? "").font(.inter(15, .heavy)).foregroundStyle(Theme.C.ink)
                                    ProgressView(value: Double(l.progressStep ?? 0), total: Double(max(l.steps ?? 1, 1))).tint(Theme.C.cyan)
                                }
                                if model.isLocked(l) { Image(systemName: "lock.fill").foregroundStyle(Theme.C.ink).accessibilityLabel("Premium") }
                            }
                            .padding(12).panel(shadow: 3)
                        }.buttonStyle(.plain)
                    }
                }
            }
            .padding(Theme.Space.gutter)
        }
        .screenBackground()
        .task { await model.load() }
    }
}

public struct LessonPlayerView: View {
    @State var model: LessonPlayerViewModel
    public init(model: LessonPlayerViewModel) { _model = State(initialValue: model) }
    public var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            ScreenHeader(model.lesson?.title ?? "Lesson") { model.app.router.pop() }
            ProgressView(value: model.progress).tint(Theme.C.cyan).accessibilityLabel("Lesson progress")
            ScrollViewReader { proxy in
                ScrollView {
                    VStack(alignment: .leading, spacing: 14) {
                        ForEach(Array(model.visibleLines.enumerated()), id: \.offset) { i, line in
                            let atc = line.role == "atc"
                            HStack {
                                if !atc { Spacer(minLength: 40) }
                                SpeechBalloonView(speaker: line.speaker ?? "", text: line.text ?? "", dot: atc ? Theme.C.cyan : Theme.C.violet,
                                                  tail: atc ? .downLeft : .downRight, tailX: atc ? 30 : 200)
                                    .popIn()
                                if atc { Spacer(minLength: 40) }
                            }
                            .id(i)
                        }
                        if let q = model.currentQuiz { quiz(q) }
                    }
                    .padding(.vertical, 8)
                }
                .onChange(of: model.revealed) { _, n in withAnimation { proxy.scrollTo(n - 1, anchor: .bottom) } }
            }
            if model.isComplete {
                CaptionBox("Meanwhile…", "Lesson complete. Nice readbacks.")
                Button("Back to lessons") { model.app.router.pop() }.buttonStyle(ComicButtonStyle(.primary, fullWidth: true))
            } else {
                Button(model.revealed == 0 ? "Play lesson" : "Next line") { model.next() }
                    .buttonStyle(ComicButtonStyle(.primary, fullWidth: true))
                    .disabled(model.quiz == .asking || model.lines.isEmpty)
            }
        }
        .padding(Theme.Space.gutter)
        .screenBackground()
        .task { await model.load() }
    }

    func quiz(_ q: LessonLineQuiz) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("Your turn").font(.bangers(20)).foregroundStyle(Theme.C.ink)
            Text(q.prompt ?? "").font(.sqBody).foregroundStyle(Theme.C.ink)
            ForEach(Array((q.choices ?? []).enumerated()), id: \.offset) { i, c in
                let wrong = model.quiz == .wrong(i)
                let right = model.quiz == .correct && i == q.answerIndex
                Button { model.answer(i) } label: {
                    Text(c).font(.inter(14, .bold)).foregroundStyle(Theme.C.ink).frame(maxWidth: .infinity, alignment: .leading).padding(10)
                        .panel(fill: right ? Theme.C.cyanTint : wrong ? Theme.C.redTint : Theme.C.paper, radius: 10, shadow: 2)
                }
                .buttonStyle(.plain)
                .disabled(model.quiz == .correct)
                .accessibilityHint(right ? "Correct" : wrong ? "Try again" : "")
            }
        }
        .padding(14).panel()
    }
}

/// Transcript log (player) and Flight log (one aircraft across feeds).
public struct TranscriptView: View {
    @State var model: TranscriptViewModel
    let title: String
    public init(model: TranscriptViewModel, title: String) { _model = State(initialValue: model); self.title = title }

    public var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 12) {
                HStack {
                    Text(title).font(.sqTitle).foregroundStyle(Theme.C.onBase).inkTextShadow(3)
                    Spacer()
                    if case .feed = model.source { IconButton(.close, label: "Close") { model.app.router.dismissSheet() } }
                    else { IconButton(.back, label: "Back") { model.app.router.pop() } }
                }
                if model.aircraftFilter != nil { Button("Show all aircraft") { model.aircraftFilter = nil }.buttonStyle(ComicButtonStyle(.secondary)) }
                if model.state == .loading { SkeletonPanel() }
                if model.lines.isEmpty && model.state != .loading {
                    CaptionBox("Heads up…", model.app.policy.showsCaptionText ? "Nothing heard yet. Lines appear here as they're spoken." : "Transcripts are part of Premium.")
                }
                ForEach(model.lines) { l in
                    if let d = l.handoffDivider {
                        Text(d).font(.sqLabel).foregroundStyle(Theme.C.onBaseMuted).frame(maxWidth: .infinity)
                    }
                    HStack {
                        if l.role != .atc { Spacer(minLength: 40) }
                        VStack(alignment: l.role == .atc ? .leading : .trailing, spacing: 2) {
                            SpeechBalloonView(speaker: "\(l.speaker) · \(Formatters.timeOfDay(l.at))", text: l.text,
                                              dot: l.role == .atc ? Theme.C.cyan : Theme.C.violet, tail: .none)
                        }
                        .onTapGesture { model.replay(l) }
                        .contextMenu {
                            Button("Replay this line") { model.replay(l) }
                            if let i = l.icao24 { Button("Only this aircraft") { model.aircraftFilter = i } }
                        }
                        if l.role == .atc { Spacer(minLength: 40) }
                    }
                }
            }
            .padding(Theme.Space.gutter)
        }
        .screenBackground()
        .task { await model.load() }
    }
}
