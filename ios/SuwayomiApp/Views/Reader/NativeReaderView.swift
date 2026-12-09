import SwiftUI
import UIKit

@MainActor
final class ReaderPosition: ObservableObject {
    private struct PageStatus: Equatable {
        let info: EnhanceInfo
        let pending: Bool
    }

    private var statuses: [Int: PageStatus] = [:]
    private var mode: UpscaleMode?
    private var route: ServerRoute?
    @Published var page = 0 { didSet { refreshStatus() } }
    @Published private(set) var statusText: String?
    @Published private(set) var statusActive = false

    func configure(mode: UpscaleMode, route: ServerRoute) {
        guard self.mode != mode || self.route != route else { return }
        self.mode = mode
        self.route = route
        clearStatuses()
    }

    func clearStatuses() {
        statuses.removeAll()
        refreshStatus()
    }

    func recordStatus(_ info: EnhanceInfo, pending: Bool, at index: Int) {
        let status = PageStatus(info: info, pending: pending)
        guard statuses[index] != status else { return }
        statuses[index] = status
        if index == page { refreshStatus() }
    }

    private func refreshStatus() {
        let status = statuses[page]
        let text = mode.flatMap { mode in status.map { $0.info.label(mode: mode, pending: $0.pending) } }
        let active = status?.info.isEnhanced ?? false
        if statusText != text { statusText = text }
        if statusActive != active { statusActive = active }
    }
}

@MainActor
final class ReaderSession: ObservableObject {
    @Published private(set) var chapter: Chapter
    @Published private(set) var paths: [String] = []
    let position = ReaderPosition()
    var page: Int { position.page }
    private(set) var initialPage = 0
    @Published private(set) var loading = true
    @Published var failure: String?
    @Published private(set) var neighbors: [Chapter] = []
    @Published private(set) var neighborsFailed = false
    private var manga: ShelfTitle?
    private var revision = UUID()
    private var progress: Task<Void, Never>?
    private var finalImageReady = false
    private var readyPages: Set<Int> = []

    init(chapter: Chapter) { self.chapter = chapter }

    func load(_ target: Chapter, state: AppState) async {
        let request = UUID()
        revision = request
        loading = true
        failure = nil
        flushProgress(state)
        guard revision == request, !Task.isCancelled else { return }
        chapter = target
        paths = []
        position.clearStatuses()
        finalImageReady = false
        readyPages.removeAll()
        do {
            let data = try await state.client.fetchChapterPages(target.id, route: state.route)
            guard revision == request, !Task.isCancelled else { return }
            chapter = data.chapter
            state.reconcileProgress(with: [data.chapter])
            let current = state.applyProgress(data.chapter)
            initialPage = current.isRead == true ? 0 : min(max(0, current.lastPageRead ?? 0), data.pages.count - 1)
            position.page = initialPage
            paths = data.pages
            loading = false
        } catch {
            guard revision == request, !Task.isCancelled else { return }
            failure = error.localizedDescription
            loading = false
        }
    }

    func loadNeighbors(_ id: Int, provided: [Chapter]?, state: AppState) async {
        if let provided { neighbors = provided }
        if let item = state.library?.mangas.nodes.first(where: { $0.id == id }) {
            manga = ShelfTitle(id: item.id, title: item.title, thumbnailUrl: item.thumbnailUrl, thumbnailUrlLastFetched: item.thumbnailUrlLastFetched)
        }
        if provided == nil || manga == nil {
            do {
                let detail = try await state.client.fetchMangaDetail(id, route: state.route)
                if provided == nil { neighbors = detail.chapters.nodes }
                manga = ShelfTitle(id: detail.manga.id, title: detail.manga.title, thumbnailUrl: detail.manga.thumbnailUrl, thumbnailUrlLastFetched: detail.manga.thumbnailUrlLastFetched)
                neighborsFailed = false
            } catch { if !Task.isCancelled { neighborsFailed = true } }
        }
    }

    func adjacent(_ delta: Int) -> Chapter? {
        guard let index = neighbors.firstIndex(where: { $0.id == chapter.id }),
              neighbors.indices.contains(index - delta) else { return nil }
        return neighbors[index - delta]
    }

    func record(_ index: Int, state: AppState) {
        guard paths.indices.contains(index) else { return }
        if position.page != index { position.page = index }
        guard readyPages.contains(index) else { return }
        state.queueProgress(chapter: chapter, page: index, read: index == paths.count - 1 && finalImageReady, manga: manga)
        progress?.cancel()
        progress = Task {
            try? await Task.sleep(for: .milliseconds(1500))
            guard !Task.isCancelled else { return }
            state.flushProgress()
        }
    }

    func flushProgress(_ state: AppState) {
        progress?.cancel()
        progress = nil
        state.flushProgress()
    }

    func imageReady(_ index: Int, chapterID: Int, state: AppState) {
        guard chapterID == chapter.id, paths.indices.contains(index) else { return }
        readyPages.insert(index)
        if index == paths.count - 1 { finalImageReady = true }
        if index == page { record(index, state: state) }
    }
}

struct NativeReaderView: View {
    @EnvironmentObject private var state: AppState
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var scenePhase
    @AppStorage("nativeReadingMode") private var mode = ReadingMode.webtoon
    @AppStorage("keepScreenAwake") private var awake = false
    @AppStorage("upscaleMode") private var upscaleMode = UpscaleMode.defaultMode
    @StateObject private var session: ReaderSession
    @State private var showHUD = false
    @State private var jumpID = UUID()
    @State private var loaded = false
    @State private var targetPage: Int?
    let selection: ReadingSelection

    init(selection: ReadingSelection) {
        self.selection = selection
        _session = StateObject(wrappedValue: ReaderSession(chapter: selection.chapter))
    }

    var body: some View {
        GeometryReader { geometry in
            ZStack {
                Color.black.ignoresSafeArea()
                if session.loading { ProgressView().tint(.white) }
                else if let error = session.failure {
                    VStack(spacing: 14) {
                        Text(error)
                        Button("重试") { open(session.chapter) }.buttonStyle(.borderedProminent)
                        Button("返回", action: close)
                    }.foregroundStyle(.white).padding()
                } else if !session.paths.isEmpty, let username = state.username {
                    let limit = max(2400, Int(geometry.size.width * UIScreen.main.scale * 1.8))
                    let source = ReaderImages(paths: session.paths, pipeline: state.images, client: state.client,
                                              user: username, route: state.route, limit: limit, chapterID: session.chapter.id, mode: upscaleMode,
                                              longWidth: mode == .webtoon ? Int(ceil(geometry.size.width * UIScreen.main.scale * 1.25)) : nil)
                    if mode == .webtoon {
                        WebtoonReaderView(source: source, chapterID: session.chapter.id, index: targetPage ?? session.initialPage, jumpID: jumpID,
                                          hasNext: session.adjacent(1) != nil, onPage: pageChanged, onImage: imageReady, onStatus: updateStatus,
                                          onToggle: { showHUD.toggle() }, onNext: { change(1) })
                            .ignoresSafeArea()
                    } else {
                        PagedReaderView(source: source, chapterID: session.chapter.id, index: targetPage ?? session.initialPage, jumpID: jumpID,
                                        rtl: mode == .rtl, onPage: pageChanged, onImage: imageReady, onStatus: updateStatus, onToggle: { showHUD.toggle() },
                                        onBoundary: change)
                            .ignoresSafeArea()
                    }
                }
                if showHUD || session.loading { hud }
            }
        }
        .preferredColorScheme(.dark)
        .statusBarHidden(!showHUD)
        .persistentSystemOverlays(.hidden)
        .task {
            guard !loaded else { return }
            loaded = true
            async let neighbors: Void = session.loadNeighbors(selection.mangaId, provided: selection.chapters, state: state)
            await session.load(selection.chapter, state: state)
            _ = await neighbors
        }
        .onChange(of: awake, initial: true) { updateAwake() }
        .onAppear { state.setReadingActive(true) }
        .onChange(of: upscaleMode, initial: true) { session.position.configure(mode: upscaleMode, route: state.route) }
        .onChange(of: state.route) { session.position.configure(mode: upscaleMode, route: state.route) }
        .onChange(of: scenePhase) {
            updateAwake()
            if scenePhase != .active { session.flushProgress(state) }
        }
        .onDisappear {
            UIApplication.shared.isIdleTimerDisabled = false
            state.setReadingActive(false)
            session.flushProgress(state)
        }
    }

    private var hud: some View {
        VStack {
            HStack(spacing: 14) {
                readerButton("返回", icon: "chevron.backward", action: close)
                VStack(alignment: .leading) {
                    Text(session.chapter.name ?? "章节").lineLimit(1)
                    ReaderStatusLine(position: session.position, routeLabel: state.route.rawValue, fallbackBadge: upscaleMode.badge)
                }
                Spacer(minLength: 0)
                Menu {
                    Picker("阅读模式", selection: Binding(get: { mode }, set: { value in
                        targetPage = session.page
                        mode = value
                        jumpID = UUID()
                    })) {
                        ForEach(ReadingMode.allCases) { mode in Text(mode.rawValue).tag(mode) }
                    }
                    Picker("画质增强", selection: $upscaleMode) {
                        ForEach(UpscaleMode.allCases) { choice in Text(choice.rawValue).tag(choice) }
                    }
                } label: { Image(systemName: "book.pages").accessibilityLabel("阅读模式") }
                readerButton("屏幕常亮", icon: awake ? "sun.max.fill" : "sun.max") { awake.toggle() }
            }.padding(12).background(.ultraThinMaterial, in: RoundedRectangle(cornerRadius: 14))
            Spacer()
            if !session.paths.isEmpty {
                VStack(spacing: 2) {
                    HStack {
                        readerButton("上一话", icon: "backward.end") { change(-1) }.disabled(session.adjacent(-1) == nil)
                    if session.neighborsFailed {
                        Button("重试章节列表") { Task { await session.loadNeighbors(selection.mangaId, provided: selection.chapters, state: state) } }
                    }
                        ReaderPageSlider(position: session.position, count: session.paths.count) { target in
                            targetPage = target
                            jumpID = UUID()
                        }
                        readerButton("下一话", icon: "forward.end") { change(1) }.disabled(session.adjacent(1) == nil)
                    }
                }.padding(12).background(.ultraThinMaterial, in: RoundedRectangle(cornerRadius: 14))
            }
        }.padding(10)
    }

    private func readerButton(_ title: String, icon: String, action: @escaping () -> Void) -> some View {
        Button(action: action) { Image(systemName: icon).frame(minWidth: 36, minHeight: 36) }
            .accessibilityLabel(title)
    }

    private func pageChanged(_ index: Int) { session.record(index, state: state) }
    private func imageReady(_ index: Int, chapterID: Int) { session.imageReady(index, chapterID: chapterID, state: state) }
    private func updateStatus(_ index: Int, chapterID: Int, info: EnhanceInfo, pending: Bool) {
        guard chapterID == session.chapter.id, session.paths.indices.contains(index) else { return }
        session.position.configure(mode: upscaleMode, route: state.route)
        session.position.recordStatus(info, pending: pending, at: index)
    }
    private func updateAwake() { UIApplication.shared.isIdleTimerDisabled = awake && scenePhase == .active }
    private func close() {
        state.setReadingActive(false)
        session.flushProgress(state)
        dismiss()
    }
    private func open(_ chapter: Chapter) { targetPage = nil; Task { await session.load(chapter, state: state) } }
    private func change(_ delta: Int) { if let chapter = session.adjacent(delta) { open(chapter) } }
}

private struct ReaderStatusLine: View {
    @ObservedObject var position: ReaderPosition
    let routeLabel: String
    let fallbackBadge: String

    var body: some View {
        HStack(spacing: 4) {
            if position.statusActive {
                Circle().fill(.green).frame(width: 5, height: 5).accessibilityHidden(true)
            }
            Text("\(routeLabel) · \(position.statusText ?? fallbackBadge)")
                .font(.caption2).foregroundStyle(.secondary).lineLimit(2)
        }
    }
}

private struct ReaderPageSlider: View {
    @ObservedObject var position: ReaderPosition
    let count: Int
    let onJump: (Int) -> Void
    @State private var draft: Double?

    var body: some View {
        VStack(spacing: 2) {
            if count > 1 {
                Slider(value: Binding(get: { draft ?? Double(position.page) }, set: { draft = $0 }),
                       in: 0...Double(count - 1), step: 1) { editing in
                    if !editing, let draft {
                        self.draft = nil
                        onJump(Int(draft))
                    }
                }
            }
            Text("第 \(Int(draft ?? Double(position.page)) + 1) / \(count) 页").font(.caption)
        }
        .frame(maxWidth: .infinity)
    }
}

struct ReaderImages {
    let paths: [String]
    let pipeline: ImagePipeline
    let client: SuwayomiClient
    let user: String
    let route: ServerRoute
    let limit: Int
    let chapterID: Int
    let mode: UpscaleMode
    let longWidth: Int?

    private func rawPath(_ index: Int) -> String {
        paths[index] + "/raw"
    }

    private func identity(_ index: Int, enhanced: Bool = false) -> String {
        "\(route.originKey)/\(chapterID)/\(index)/\(enhanced ? "serverAI" : "raw")"
    }

    func memory(_ index: Int) -> ImagePipeline.Frame? {
        switch mode {
        case .localMetal:
            if let frame = pipeline.memoryMetal(rawPath(index), user: user, route: route, chapterID: chapterID) { return frame }
        case .serverAI:
            if let frame = pipeline.memoryFrame(paths[index], user: user, kind: .pages, limit: limit,
                                                identity: identity(index, enhanced: true), longWidth: longWidth) { return frame }
        case .off: break
        }
        return pipeline.memoryFrame(rawPath(index), user: user, kind: .pages, limit: limit,
                                    identity: identity(index), longWidth: longWidth)
    }

    func load(_ index: Int, prefetch: Bool = false) async throws -> ImagePipeline.Frame {
        try await pipeline.load(rawPath(index), user: user, kind: .pages, limit: limit, route: route, client: client,
                                identity: identity(index), longWidth: longWidth, prefetch: prefetch)
    }

    func enhance(_ original: ImagePipeline.Frame, index: Int, prefetch: Bool = false) async -> ImagePipeline.Frame? {
        guard !Task.isCancelled, shouldEnhance(original) else { return nil }
        switch mode {
        case .off: return nil
        case .localMetal:
            return try? await pipeline.enhanceLocally(original, path: rawPath(index), user: user, route: route,
                                                     chapterID: chapterID, prefetch: prefetch)
        case .serverAI:
            return try? await pipeline.load(paths[index], user: user, kind: .pages, limit: limit, route: route,
                                            client: client, identity: identity(index, enhanced: true), longWidth: longWidth,
                                            requireUpscaled: true)
        }
    }

    func shouldEnhance(_ frame: ImagePipeline.Frame) -> Bool {
        !frame.isEnhanced && (mode == .serverAI || (mode == .localMetal && frame.metalEligible))
    }

    func prefetch(_ indexes: [Int], enhance requested: Set<Int>? = nil) -> [Int: Task<Void, Never>] {
        var tasks: [Int: Task<Void, Never>] = [:]
        for index in indexes where paths.indices.contains(index) && tasks[index] == nil {
            let preEnhance = mode == .localMetal && (requested?.contains(index) ?? (tasks.count < 4))
            tasks[index] = Task(priority: .utility) {
                guard let frame = try? await load(index, prefetch: true) else { return }
                if preEnhance { _ = await enhance(frame, index: index, prefetch: true) }
            }
        }
        return tasks
    }
}
