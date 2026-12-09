import SwiftUI

struct BrowseView: View {
    @EnvironmentObject private var state: AppState
    @Binding var reading: ReadingSelection?
    private var sources: [MangaSource] { state.sources }
    @State private var term = ""
    @State private var results: [String: [Manga]] = [:]
    @State private var failures: [String: String] = [:]
    @State private var searching = false
    @AppStorage("recentSourceIds") private var recentSourceIds = ""

    var body: some View {
        sourceList
            .navigationTitle("浏览")
    }

    private var sourceList: some View {
        List {
            if case .failed(let error) = state.sourcesPhase { LoadFailure(message: error) { await state.reloadSources() } }
            if (state.sourcesPhase == .loading && sources.isEmpty) || searching { ProgressView() }
            if term.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                let recent = recentSourceIds.split(separator: ",").compactMap { id in sources.first { $0.id == String(id) } }
                if !recent.isEmpty {
                    Section("最近使用") { ForEach(recent) { source in sourceLink(source) } }
                }
                let groups = Dictionary(grouping: sources, by: \.lang)
                ForEach(groups.keys.sorted(), id: \.self) { language in
                    Section(language.isEmpty ? "其他" : language.uppercased()) {
                        ForEach(groups[language] ?? []) { source in sourceLink(source) }
                    }
                }
            } else {
                ForEach(sources) { source in
                    if let titles = results[source.id], !titles.isEmpty {
                        Section(source.displayName) {
                            sourceLink(source)
                            ForEach(titles) { manga in link(manga, source: source) }
                        }
                    } else if let error = failures[source.id] {
                        Section(source.displayName) { Text(error).foregroundStyle(.secondary) }
                    }
                }
                if !searching, results.values.allSatisfy(\.isEmpty), failures.isEmpty {
                    ContentUnavailableView.search(text: term)
                }
            }
        }
        .searchable(text: $term, prompt: "搜索所有图源")
        .task(id: "\(state.route.id)|\(term)|\(sources.map(\.id).joined(separator: ","))") { await search() }
        .refreshable { await state.reloadSources() }
    }

    private func remember(_ source: MangaSource) {
        let older = recentSourceIds.split(separator: ",").map(String.init).filter { $0 != source.id }
        recentSourceIds = ([source.id] + older).prefix(10).joined(separator: ",")
    }

    private func sourceLink(_ source: MangaSource) -> some View {
        NavigationLink {
            SourceBrowseView(source: source, reading: $reading).onAppear { remember(source) }
        } label: {
            HStack {
                CoverView(path: source.iconUrl, fits: true).frame(width: 36, height: 36)
                    .background(.quaternary, in: RoundedRectangle(cornerRadius: 8))
                VStack(alignment: .leading, spacing: 3) {
                    Text(source.displayName).lineLimit(1).layoutPriority(1)
                    Text([source.lang.uppercased(), source.supportsLatest ? "支持最新" : ""]
                        .filter { !$0.isEmpty }.joined(separator: " · "))
                        .font(.caption).foregroundStyle(.secondary).lineLimit(1)
                }
                .layoutPriority(1)
            }
        }
    }

    private func link(_ manga: Manga, source: MangaSource) -> some View {
        NavigationLink { MangaDetailView(id: manga.id, reading: $reading).onAppear { remember(source) } } label: {
            HStack(alignment: .center, spacing: 12) {
                CoverView(path: coverPath(manga.thumbnailUrl, revision: manga.thumbnailUrlLastFetched))
                    .frame(width: 46, height: 64)
                VStack(alignment: .leading, spacing: 4) {
                    Text(manga.title).lineLimit(2)
                    if state.library?.mangas.nodes.contains(where: { $0.id == manga.id }) ?? (manga.inLibrary == true) {
                        Text("已在书架").font(.caption).foregroundStyle(.secondary)
                    }
                }
            }
        }
    }

    private func search() async {
        let text = term.trimmingCharacters(in: .whitespacesAndNewlines)
        results = [:]
        failures = [:]
        searching = !text.isEmpty && !sources.isEmpty
        guard searching else { return }
        try? await Task.sleep(for: .milliseconds(350))
        guard !Task.isCancelled else { return }
        let client = state.client, route = state.route
        await withTaskGroup(of: (String, [Manga], String?).self) { group in
            var remaining = sources.makeIterator()
            let searchSource: @Sendable (MangaSource) async -> (String, [Manga], String?) = { source in
                    do {
                        let page = try await client.browse(source: source.id, page: 1, mode: .search, search: text, route: route)
                        return (source.id, page.mangas, nil)
                    } catch { return (source.id, [], error.localizedDescription) }
            }
            for _ in 0..<4 { if let source = remaining.next() { group.addTask { await searchSource(source) } } }
            for await (id, titles, error) in group {
                guard !Task.isCancelled else { group.cancelAll(); return }
                results[id] = titles
                failures[id] = error
                if let source = remaining.next() { group.addTask { await searchSource(source) } }
            }
        }
        if !Task.isCancelled { searching = false }
    }
}

struct SourceBrowseView: View {
    @EnvironmentObject private var state: AppState
    @AppStorage(MangaCatalogLayout.storageKey) private var layout = MangaCatalogLayout.initial
    let source: MangaSource
    @Binding var reading: ReadingSelection?
    @State private var term = ""
    @State private var latest = false
    @State private var titles: [Manga] = []
    @State private var page = 1
    @State private var more = true
    @State private var phase: LoadPhase = .loading
    @State private var generation = UUID()
    @State private var pageTask: Task<Void, Never>?

    var body: some View {
        let library = state.library
        let libraryIDs = Set(library?.mangas.nodes.map(\.id) ?? [])
        let triggerIndex = max(0, titles.count - 6)
        ScrollView {
            if source.supportsLatest {
                Picker("排序", selection: $latest) { Text("热门").tag(false); Text("最新").tag(true) }
                    .pickerStyle(.segmented).padding(.horizontal)
            }
            if case .failed(let error) = phase { LoadFailure(message: error) { await load(generation) } }
            LazyVGrid(columns: layout.columns, spacing: layout.rowSpacing) {
                ForEach(Array(titles.enumerated()), id: \.element.id) { index, manga in
                    NavigationLink {
                        MangaDetailView(id: manga.id, reading: $reading)
                    } label: {
                        let inLibrary = library == nil ? manga.inLibrary == true : libraryIDs.contains(manga.id)
                        MangaCatalogTile(manga: manga, layout: layout,
                                         subtitle: inLibrary ? "已在书架" : nil, badge: inLibrary ? "在书架" : nil)
                    }.buttonStyle(.plain)
                    .onAppear {
                        if index >= triggerIndex, more, phase == .loaded, pageTask == nil {
                            let request = generation
                            pageTask = Task {
                                await load(request)
                                if request == generation { pageTask = nil }
                            }
                        }
                    }
                }
            }.padding(16)
            if phase == .loading { ProgressView() }
            if phase == .loaded && titles.isEmpty { ContentUnavailableView("没有结果", systemImage: "magnifyingglass") }
        }
        .navigationTitle(source.displayName)
        .toolbar {
            Menu("布局", systemImage: "square.grid.2x2") { MangaLayoutPicker(layout: $layout) }
        }
        .searchable(text: $term, prompt: "搜索此图源")
        .task(id: "\(state.route.id)|\(latest)|\(term)") { await reset() }
        .refreshable { await reset() }
        .onDisappear { pageTask?.cancel() }
    }

    private func reset() async {
        pageTask?.cancel()
        pageTask = nil
        let fresh = UUID()
        generation = fresh
        titles = []; page = 1; more = true
        await load(fresh)
    }

    private func load(_ request: UUID) async {
        phase = .loading
        let text = term.trimmingCharacters(in: .whitespacesAndNewlines)
        do {
            if !text.isEmpty && page == 1 { try await Task.sleep(for: .milliseconds(300)) }
            let result = try await state.client.browse(source: source.id, page: page, mode: text.isEmpty ? (latest ? .latest : .popular) : .search,
                                                       search: text, route: state.route)
            try Task.checkCancellation()
            guard request == generation else { return }
            let known = Set(titles.map(\.id))
            titles += result.mangas.filter { !known.contains($0.id) }
            page += 1
            more = result.hasNextPage
            phase = .loaded
        } catch {
            guard request == generation else { return }
            if Task.isCancelled || error is CancellationError || (error as? URLError)?.code == .cancelled {
                phase = .loaded
            } else { phase = .failed(error.localizedDescription) }
        }
    }
}
