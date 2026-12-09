import CryptoKit
import SwiftUI

@MainActor
final class AppState: ObservableObject {
    @Published private(set) var username: String?
    @Published private(set) var route: ServerRoute
    @Published private(set) var primary: ServerRoute
    @Published private(set) var lan: ServerRoute?
    @Published private(set) var library: Library?
    @Published private(set) var libraryPhase: LoadPhase = .loading
    @Published private(set) var sources: [MangaSource] = []
    @Published private(set) var sourcesPhase: LoadPhase = .loading
    @Published private(set) var progressRevision = UUID()
    @Published private(set) var localHistory: [Chapter] = []
    @Published var error: String?
    let client: SuwayomiClient
    let images = ImagePipeline()
    private var readingProgress: [Int: ProgressEntry] = [:]
    private var progressWrite: Task<Void, Never>?
    private let progressDisk = DispatchQueue(label: "com.example.suwayomigo.progress-disk", qos: .utility)
    private var pendingProgressSave: Task<Void, Never>?
    private var progressNeedsSave = false
    private var progressSession = UUID()
    private var readingActive = false
    private var metadataRefreshDeferred = false
    private var metadataRefresh: Task<Void, Never>?
    private var progressDiskWritable = false
    private var acknowledgedProgress: [Int: ProgressEntry] = [:]
    private var acknowledgedServerDates: [Int: Date] = [:]
    private var shelfRequest = UUID()
    private var sourceRequest = UUID()

    private struct ProgressEntry: Codable, Sendable {
        var page: Int?
        var read: Bool?
        var chapter: Chapter?
        var date: Date?
        var revision = UUID()
    }

    init() {
        let saved: Credentials?
        let keychainError: String?
        let primary = ServerRoute(origin: ServerRoute.parse(UserDefaults.standard.string(forKey: "serverURL") ?? ""))
        do {
            let stored = try KeychainStore.load()
            saved = stored?.origin == primary.origin ? stored : nil
            keychainError = nil
        }
        catch { saved = nil; keychainError = error.localizedDescription }
        username = saved?.username
        self.primary = primary
        lan = ServerRoute.parse(UserDefaults.standard.string(forKey: "lanURL") ?? "").map { ServerRoute(origin: $0, isLocal: true) }
        client = SuwayomiClient(credentials: saved, primary: primary)
        route = primary
        error = keychainError
        UserDefaults.standard.removeObject(forKey: "nativeRoute")
        if let username {
            Task { async let preload: Void = reloadSources(); await restoreLibrary(username); flushProgress(); await reloadLibrary(); _ = await preload }
        }
    }

    func select(_ route: ServerRoute) {
        guard route != self.route, route == primary || route == lan else { return }
        self.route = route
        Task { async let preload: Void = reloadSources(); await reloadLibrary(); _ = await preload }
    }

    func configureLAN(_ text: String) {
        let value = text.trimmingCharacters(in: .whitespacesAndNewlines)
        let url = ServerRoute.parse(value)
        guard value.isEmpty || url != nil else { error = "请输入有效的局域网 HTTP 或 HTTPS 地址。"; return }
        if route.isLocal { select(primary) }
        lan = url.map { ServerRoute(origin: $0, isLocal: true) }
        UserDefaults.standard.set(url?.absoluteString, forKey: "lanURL")
    }

    func login(username: String, password: String, server: String) async {
        guard let origin = ServerRoute.parse(server) else { error = "请输入有效的 HTTP 或 HTTPS 服务器地址。"; return }
        do {
            let session = try await client.login(username: username, password: password, server: origin)
            if primary.origin != origin { configureLAN("") }
            primary = ServerRoute(origin: origin)
            route = primary
            UserDefaults.standard.set(origin.absoluteString, forKey: "serverURL")
            UserDefaults.standard.set(session.username, forKey: "serverUsername")
            self.username = session.username
            async let preload: Void = reloadSources()
            await restoreLibrary(session.username)
            flushProgress()
            await reloadLibrary()
            _ = await preload
        } catch { report(error) }
    }

    func signOut() async {
        do { try await client.signOut() }
        catch { report(error) }
        expire()
    }

    func authenticationExpired(_ message: String) async {
        expire()
        error = message
    }

    func expire() {
        saveProgressNow()
        progressSession = UUID()
        readingActive = false
        metadataRefreshDeferred = false
        progressNeedsSave = false
        shelfRequest = UUID()
        sourceRequest = UUID()
        sources = []
        sourcesPhase = .loading
        progressWrite?.cancel()
        progressWrite = nil
        metadataRefresh?.cancel()
        metadataRefresh = nil
        progressDiskWritable = false
        acknowledgedProgress.removeAll()
        acknowledgedServerDates.removeAll()
        readingProgress.removeAll()
        localHistory.removeAll()
        route = primary
        username = nil
        library = nil
    }

    func setReadingActive(_ active: Bool) {
        guard readingActive != active else { return }
        readingActive = active
        if !active {
            publishLocalHistory()
            saveProgressNow()
            if metadataRefreshDeferred { scheduleMetadataRefresh() }
        }
    }

    func queueProgress(chapter: Chapter, page: Int, read: Bool, manga: ShelfTitle?) {
        var snapshot = chapter
        snapshot.manga = manga ?? chapter.manga
        let prior = readingProgress[chapter.id]?.read
        let becameRead = read && applyProgress(chapter).isRead != true
        if becameRead, !readingActive, let id = snapshot.manga?.id {
            adjustUnread(manga: id, by: -1)
        }
        readingProgress[chapter.id] = ProgressEntry(page: page, read: becameRead ? true : prior, chapter: snapshot, date: .now)
        persistProgress(publishHistory: !readingActive)
    }

    func markChapter(_ chapter: Chapter, manga: Manga, read: Bool) {
        var snapshot = chapter
        snapshot.manga = ShelfTitle(id: manga.id, title: manga.title, thumbnailUrl: manga.thumbnailUrl, thumbnailUrlLastFetched: manga.thumbnailUrlLastFetched)
        if !readingActive, (applyProgress(chapter).isRead == true) != read { adjustUnread(manga: manga.id, by: read ? -1 : 1) }
        let previous = readingProgress[chapter.id]
        readingProgress[chapter.id] = ProgressEntry(page: previous?.page, read: read, chapter: snapshot, date: previous?.date)
        persistProgress()
        flushProgress()
    }

    private func adjustUnread(manga: Int, by delta: Int) {
        guard let library, let index = library.mangas.nodes.firstIndex(where: { $0.id == manga }),
              let count = library.mangas.nodes[index].unreadCount else { return }
        var titles = library.mangas.nodes
        titles[index].unreadCount = max(0, count + delta)
        self.library = Library(categories: library.categories, mangas: Connection(nodes: titles))
    }

    func applyProgress(_ chapter: Chapter) -> Chapter {
        let pending = readingProgress[chapter.id]
        let acknowledged = acknowledgedProgress[chapter.id]
        guard pending != nil || acknowledged != nil else { return chapter }
        var result = chapter
        if let page = pending?.page ?? acknowledged?.page { result.lastPageRead = page }
        if let read = pending?.read ?? acknowledged?.read { result.isRead = read }
        if let date = pending?.date ?? acknowledged?.date { result.lastReadAt = String(Int(date.timeIntervalSince1970)) }
        return result
    }

    func reconcileProgress(with chapters: [Chapter]) {
        var changed = false
        for chapter in chapters {
            guard let confirmed = acknowledgedProgress[chapter.id] else { continue }
            let sameProgress = (confirmed.page == nil || confirmed.page == chapter.lastPageRead)
                && (confirmed.read == nil || confirmed.read == chapter.isRead)
            let observed = serverDate(chapter.lastReadAt)
            let confirmedDate = acknowledgedServerDates[chapter.id]
            let caughtUp = sameProgress && (confirmedDate == nil || (observed ?? .distantPast) >= (confirmedDate ?? .distantPast))
            let newer = confirmedDate.map { (observed ?? .distantPast) > $0 } ?? false
            guard caughtUp || newer else { continue }
            acknowledgedProgress.removeValue(forKey: chapter.id)
            acknowledgedServerDates.removeValue(forKey: chapter.id)
            changed = true
        }
        if changed { persistProgress() }
    }

    func flushProgress() {
        saveProgressNow()
        guard progressWrite == nil, !readingProgress.isEmpty else { return }
        progressWrite = Task {
            defer { if !Task.isCancelled { progressWrite = nil } }
            while !readingProgress.isEmpty, !Task.isCancelled {
                var failed = false
                var removedOrSent = false
                for (chapter, entry) in readingProgress {
                    guard !Task.isCancelled else { return }
                    guard readingProgress[chapter]?.revision == entry.revision else { continue }
                    do {
                        let remote = try await client.updateChapter(chapter, page: entry.page, read: entry.read, route: route)
                        guard !Task.isCancelled else { return }
                        var confirmed = entry
                        confirmed.read = entry.read ?? acknowledgedProgress[chapter]?.read
                        confirmed.page = entry.page ?? acknowledgedProgress[chapter]?.page
                        confirmed.date = entry.date ?? acknowledgedProgress[chapter]?.date
                        acknowledgedProgress[chapter] = confirmed
                        acknowledgedServerDates[chapter] = serverDate(remote.lastReadAt)
                        if readingProgress[chapter]?.revision == entry.revision { readingProgress[chapter] = nil }
                        removedOrSent = true
                        persistProgress()
                        if entry.read != nil { scheduleMetadataRefresh() }
                    } catch ServerError.chapterMissing {
                        guard !Task.isCancelled else { return }
                        if readingProgress[chapter]?.revision == entry.revision { readingProgress[chapter] = nil }
                        acknowledgedProgress[chapter] = nil
                        acknowledgedServerDates[chapter] = nil
                        removedOrSent = true
                        persistProgress()
                        scheduleMetadataRefresh()
                    } catch {
                        if error is URLError { failed = true }
                        else if case ServerError.status(let code) = error, code == 429 || code >= 500 { failed = true }
                        else if case ServerError.unauthorized = error { return }
                        else { report(error) }
                    }
                }
                if failed { try? await Task.sleep(for: .seconds(5)) }
                else if !removedOrSent { return }
            }
        }
    }

    func scheduleMetadataRefresh() {
        if readingActive {
            metadataRefreshDeferred = true
            return
        }
        metadataRefreshDeferred = false
        metadataRefresh?.cancel()
        metadataRefresh = Task {
            try? await Task.sleep(for: .milliseconds(450))
            guard !Task.isCancelled else { return }
            if readingActive {
                metadataRefreshDeferred = true
                return
            }
            progressRevision = UUID()
            await reloadLibrary()
        }
    }

    func reloadLibrary() async {
        guard let username else { return }
        let request = UUID()
        shelfRequest = request
        libraryPhase = .loading
        do {
            let result = try await client.fetchLibrary(route)
            guard shelfRequest == request, !Task.isCancelled else { return }
            library = result
            libraryPhase = .loaded
            let url = cacheURL(username)
            await Task.detached(priority: .utility) {
                try? JSONEncoder().encode(result).write(to: url, options: [.atomic, .completeFileProtection])
            }.value
        } catch {
            if shelfRequest == request, !Task.isCancelled { libraryPhase = .failed(error.localizedDescription) }
        }
    }

    func reloadSources() async {
        guard let username else { return }
        let request = UUID(), selected = route
        sourceRequest = request
        if sources.isEmpty { sourcesPhase = .loading }
        let key = SHA256.hash(data: Data("\(username)\n\(selected.originKey)".utf8)).map { String(format: "%02x", $0) }.joined()
        let url = URL.cachesDirectory.appendingPathComponent("sources-\(key).json")
        let cached = await Task.detached(priority: .utility) {
            (try? Data(contentsOf: url)).flatMap { try? JSONDecoder().decode([MangaSource].self, from: $0) }
        }.value
        guard sourceRequest == request, route == selected, !Task.isCancelled else { return }
        if sources.isEmpty, let cached { sources = cached; sourcesPhase = .loaded }
        do {
            let result = try await client.fetchSources(selected).sorted { $0.displayName.localizedStandardCompare($1.displayName) == .orderedAscending }
            guard sourceRequest == request, route == selected, !Task.isCancelled else { return }
            sources = result
            sourcesPhase = .loaded
            await Task.detached(priority: .utility) {
                try? JSONEncoder().encode(result).write(to: url, options: [.atomic, .completeFileProtection])
            }.value
        } catch {
            if sourceRequest == request, !Task.isCancelled { sourcesPhase = .failed(error.localizedDescription) }
        }
    }

    func report(_ error: Error) {
        if !(error is CancellationError), (error as? URLError)?.code != .cancelled, username != nil || self.error == nil {
            self.error = error.localizedDescription
        }
    }

    private func cacheURL(_ username: String) -> URL {
        let key = SHA256.hash(data: Data("\(primary.originKey)\n\(username)".utf8)).map { String(format: "%02x", $0) }.joined()
        return URL.cachesDirectory.appendingPathComponent("shelf-\(key).json")
    }

    private func progressURL(_ user: String) -> URL {
        URL.applicationSupportDirectory.appendingPathComponent(cacheURL(user).deletingPathExtension().lastPathComponent + "-progress.json")
    }

    private func publishLocalHistory() {
        let entries = acknowledgedProgress.merging(readingProgress) { confirmed, pending in
            pending.date == nil && confirmed.date != nil ? confirmed : pending
        }
        localHistory = entries.values.compactMap { entry in
            guard entry.date != nil, let chapter = entry.chapter else { return nil }
            return applyProgress(chapter)
        }
    }

    private func persistProgress(publishHistory: Bool = true) {
        if publishHistory && !readingActive { publishLocalHistory() }
        progressNeedsSave = true
        guard progressDiskWritable else { return }
        pendingProgressSave?.cancel()
        pendingProgressSave = Task { [weak self] in
            try? await Task.sleep(for: .milliseconds(400))
            guard !Task.isCancelled else { return }
            self?.saveProgressNow()
        }
    }

    private func saveProgressNow() {
        pendingProgressSave?.cancel()
        pendingProgressSave = nil
        guard progressNeedsSave, progressDiskWritable, let username else { return }
        progressNeedsSave = false
        let url = progressURL(username)
        let entries = readingProgress
        let session = progressSession
        progressDisk.async { [weak self] in
            do {
                try FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
                try JSONEncoder().encode(entries).write(to: url, options: [.atomic, .completeFileProtectionUntilFirstUserAuthentication])
            } catch {
                Task { @MainActor [weak self] in
                    guard let self, self.progressSession == session else { return }
                    self.progressNeedsSave = true
                    self.report(error)
                }
            }
        }
    }

    private func restoreLibrary(_ username: String) async {
        let shelf = cacheURL(username), progress = progressURL(username)
        let session = progressSession
        let cached: (Library?, Result<[Int: ProgressEntry], Error>) = await withCheckedContinuation { continuation in
            progressDisk.async {
                let library = (try? Data(contentsOf: shelf)).flatMap { try? JSONDecoder().decode(Library.self, from: $0) }
                let entries: Result<[Int: ProgressEntry], Error>
                do { entries = .success(try JSONDecoder().decode([Int: ProgressEntry].self, from: Data(contentsOf: progress))) }
                catch let error as CocoaError where error.code == .fileReadNoSuchFile { entries = .success([:]) }
                catch { entries = .failure(error) }
                continuation.resume(returning: (library, entries))
            }
        }
        guard self.username == username, progressSession == session else { return }
        if library == nil { library = cached.0 }
        switch cached.1 {
        case .success(let entries):
            readingProgress = entries.merging(readingProgress) { _, current in current }
            progressDiskWritable = true
            if !readingProgress.isEmpty { persistProgress() }
        case .failure:
            progressDiskWritable = false
            error = "本地待同步进度暂时无法读取，原文件已保留。"
        }
    }
}
