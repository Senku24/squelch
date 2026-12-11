import Foundation
import Observation

@MainActor @Observable
public final class LessonsViewModel {
    public let app: AppModel
    public private(set) var lessons: [LessonSummary] = []
    public private(set) var state: LoadState = .idle
    public init(app: AppModel) { self.app = app }

    public var tracks: [(String, [LessonSummary])] {
        Dictionary(grouping: lessons) { $0.track ?? "Lessons" }
            .map { ($0.key, $0.value.sorted { ($0.ordinal ?? 0) < ($1.ordinal ?? 0) }) }
            .sorted { $0.0 < $1.0 }
    }
    public var nextLesson: LessonSummary? { lessons.first { ($0.progressStep ?? 0) < ($0.steps ?? 1) && app.policy.canOpenLesson($0) } ?? lessons.first }

    public func load() async {
        state = .loading
        do { lessons = try await app.api.lessons(edition: app.edition.edition); state = lessons.isEmpty ? .empty : .loaded } catch { state = .from(error) }
    }

    public func isLocked(_ l: LessonSummary) -> Bool { !app.policy.canOpenLesson(l) }

    public func open(_ l: LessonSummary) {
        guard let id = l.id else { return }
        if isLocked(l) { app.presentPaywall(.lesson(title: l.title ?? "this lesson")) { [app] in app.router.push(.lesson(id: id)) } }
        else { app.router.push(.lesson(id: id)) }
    }
}

/// Lesson player: each line plays TTS audio and reveals its balloon; "Your turn" lines ask for the correct readback.
@MainActor @Observable
public final class LessonPlayerViewModel {
    public enum QuizState: Sendable, Equatable { case none, asking, correct, wrong(Int) }

    public let app: AppModel
    public let lessonID: String
    public private(set) var lesson: Lesson?
    public private(set) var state: LoadState = .idle
    public private(set) var revealed = 0
    public private(set) var quiz: QuizState = .none

    public init(app: AppModel, lessonID: String) { self.app = app; self.lessonID = lessonID }

    public var lines: [LessonLine] { lesson?.lines ?? [] }
    public var visibleLines: [LessonLine] { Array(lines.prefix(revealed)) }
    public var progress: Double { lines.isEmpty ? 0 : Double(revealed) / Double(lines.count) }
    public var isComplete: Bool { !lines.isEmpty && revealed >= lines.count && quiz != .asking }
    public var currentQuiz: LessonLineQuiz? { quiz == .none ? nil : lines[safe: revealed - 1]?.quiz }

    public func load() async {
        state = .loading
        do {
            lesson = try await app.api.lesson(id: lessonID)
            revealed = 0
            state = .loaded
        } catch let e as APIError where e.isPaywall {
            state = .failed(e.userMessage)
            app.presentPaywall(.lesson(title: "this lesson"))
        } catch { state = .from(error) }
    }

    /// Reveal the next line (and play its audio). Quiz lines stop until answered.
    public func next() {
        guard quiz != .asking, revealed < lines.count else { return }
        revealed += 1
        let line = lines[revealed - 1]
        if line.quiz != nil { quiz = .asking } else { quiz = .none }
        if let s = line.audioUrl, let url = URL(string: s), line.quiz == nil {
            app.nowPlaying.player.playQueue([url], startOffsets: [0], title: lesson?.title ?? "Lesson")
        }
        save()
    }

    public func answer(_ index: Int) {
        guard let q = lines[safe: revealed - 1]?.quiz else { return }
        if index == q.answerIndex { quiz = .correct; app.deps.haptics.success(); save() } else { quiz = .wrong(index); app.deps.haptics.warning() }
    }

    private func save() {
        let step = revealed, done = isComplete
        Task { try? await app.api.saveLessonProgress(id: lessonID, step: step, completed: done) }
    }
}

extension Array {
    subscript(safe i: Int) -> Element? { indices.contains(i) ? self[i] : nil }
}
