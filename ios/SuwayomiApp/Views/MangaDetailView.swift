import SwiftUI

struct MangaDetailView: View {
    @EnvironmentObject private var state: AppState
    let id: Int
    @Binding var reading: ReadingSelection?
    @State private var detail: Detail?
    @State private var oldestFirst = false
    @State private var expanded = false
    @State private var byNumber = false
    @State private var phase: LoadPhase = .loading
    @State private var categoriesOpen = false
    @State private var selection: Set<Int> = []
    @State private var updating = false
    @State private var request = UUID()

    private var ordered: [Chapter] {
        let items = (detail?.chapters.nodes ?? []).map(state.applyProgress)
        if !byNumber { return items }
        return items.sorted {
            let lhs = $0.chapterNumber ?? 0, rhs = $1.chapterNumber ?? 0
            return lhs == rhs ? ($0.sourceOrder ?? 0) > ($1.sourceOrder ?? 0) : lhs > rhs
        }
    }

    var body: some View {
        List {
            if case .failed(let message) = phase { LoadFailure(message: message) { await load(refresh: true) } }
            if let detail {
                information(detail.manga)
                Button(detail.manga.inLibrary == true ? "已在书架" : "加入书架", systemImage: "books.vertical") {
                    selection = editableCategories(detail.manga)
                    categoriesOpen = true
                }.buttonStyle(.bordered).disabled(updating)
                let chapters = ordered
                let ascending = chapters.reversed().sorted { ($0.sourceOrder ?? 0) < ($1.sourceOrder ?? 0) }
                let unread = ascending.filter { $0.isRead != true }
                let resumed = unread.filter { ($0.lastPageRead ?? 0) > 0 }.max {
                    (serverDate($0.lastReadAt) ?? .distantPast) < (serverDate($1.lastReadAt) ?? .distantPast)
                }
                let first = unread.first { $0.id == detail.manga.firstUnreadChapter?.id } ?? unread.first
                if let chapter = resumed ?? first ?? ascending.first {
                    Button(unread.isEmpty ? "重读第一话" : resumed == nil && chapter.id == ascending.first?.id ? "开始阅读" : "继续阅读", systemImage: "book") { open(chapter) }
                        .buttonStyle(.borderedProminent)
                }
                Section {
                    ForEach(oldestFirst ? Array(chapters.reversed()) : chapters) { chapter in
                        Button { open(chapter) } label: {
                            HStack {
                                VStack(alignment: .leading) {
                                    Text(chapter.name ?? "章节").foregroundStyle(chapter.isRead == true ? .secondary : .primary)
                                    if chapter.isRead != true, let page = chapter.lastPageRead, page > 0 {
                                        Text("读到第 \(page + 1) 页").font(.caption).foregroundStyle(.secondary)
                                    }
                                    if let group = chapter.scanlator, !group.isEmpty { Text(group).font(.caption).foregroundStyle(.secondary) }
                                }
                                Spacer()
                                if chapter.isDownloaded == true { Image(systemName: "arrow.down.circle.fill").foregroundStyle(.secondary) }
                            }
                        }.buttonStyle(.plain)
                        .swipeActions(edge: .trailing) {
                            Button(chapter.isRead == true ? "标为未读" : "标为已读") {
                                state.markChapter(chapter, manga: detail.manga, read: chapter.isRead != true)
                            }.tint(.blue)
                        }
                    }
                } header: {
                    HStack {
                        Text("共 \(chapters.count) 话")
                        Spacer()
                        Menu {
                            Picker("章节排序", selection: $byNumber) {
                                Text("来源顺序").tag(false)
                                Text("话号顺序").tag(true)
                            }
                            Picker("排列方向", selection: $oldestFirst) {
                                Text("正序").tag(true)
                                Text("倒序").tag(false)
                            }
                        } label: {
                            Image(systemName: "arrow.up.arrow.down").accessibilityLabel("章节排序")
                        }
                    }
                }
            } else if phase == .loading { ProgressView() }
        }
        .navigationTitle(detail?.manga.title ?? "漫画详情").navigationBarTitleDisplayMode(.inline)
        .task(id: state.route) { await load() }
        .onChange(of: state.progressRevision) { Task { await load() } }
        .refreshable { await load(refresh: true) }
        .sheet(isPresented: $categoriesOpen) { categorySheet }
    }

    private func information(_ manga: Manga) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(alignment: .top, spacing: 14) {
                CoverView(path: coverPath(manga.thumbnailUrl, revision: manga.thumbnailUrlLastFetched)).frame(width: 84, height: 118)
                VStack(alignment: .leading, spacing: 5) {
                    Text(manga.title).font(.title3.bold()).lineLimit(3)
                    Text([manga.author, manga.artist, manga.source?.displayName, status(manga.status)]
                        .compactMap { $0 }.joined(separator: " · "))
                        .font(.caption).foregroundStyle(.secondary).lineLimit(1)
                }
            }
            if let genres = manga.genre, !genres.isEmpty { Text(genres.joined(separator: " · ")).font(.caption) }
            if let body = manga.description, !body.isEmpty {
                Text(body).font(.subheadline).lineLimit(expanded ? nil : 3)
                Button(expanded ? "收起简介" : "展开简介") { expanded.toggle() }
            }
        }
        .padding(.vertical, 8)
        .background {
            CoverView(path: coverPath(manga.thumbnailUrl, revision: manga.thumbnailUrlLastFetched)).blur(radius: 32).opacity(0.12).clipped()
        }
    }

    private func status(_ value: String?) -> String? {
        ["ONGOING": "连载中", "COMPLETED": "已完结", "LICENSED": "已授权", "PUBLISHING_FINISHED": "发行完毕",
         "CANCELLED": "已取消", "ON_HIATUS": "暂停连载"][value ?? ""]
    }

    private func open(_ chapter: Chapter) { reading = ReadingSelection(mangaId: id, chapter: chapter, chapters: ordered) }

    private func load(refresh: Bool = false) async {
        let generation = UUID(), route = state.route
        request = generation
        phase = .loading
        do {
            if refresh { try await state.client.refreshManga(id, route: route) }
            var item = try await state.client.fetchMangaDetail(id, route: route)
            if !refresh, item.manga.initialized != true || item.chapters.nodes.isEmpty {
                try await state.client.refreshManga(id, route: route)
                item = try await state.client.fetchMangaDetail(id, route: route)
            }
            guard generation == request, route == state.route, !Task.isCancelled else { return }
            state.reconcileProgress(with: item.chapters.nodes)
            detail = item
            phase = .loaded
        } catch {
            if generation == request, !Task.isCancelled { phase = .failed(error.localizedDescription) }
        }
    }

    private var categorySheet: some View {
        NavigationStack {
            Form {
                Toggle("DEFAULT", isOn: Binding(get: { selection.isEmpty }, set: { if $0 { selection = [] } }))
                ForEach((state.library?.categories.nodes ?? []).filter { $0.isDefaultCategory != true }) { category in
                    Toggle(category.name, isOn: Binding(get: { selection.contains(category.id) }, set: { enabled in
                        if enabled { selection.insert(category.id) } else { selection.remove(category.id) }
                    }))
                }
                if detail?.manga.inLibrary == true {
                    Button("移出书架", role: .destructive) { saveLibrary(false) }.disabled(updating)
                }
            }
            .navigationTitle("书架分类")
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("取消") { categoriesOpen = false } }
                ToolbarItem(placement: .confirmationAction) { Button("保存") { saveLibrary(true) }.disabled(updating) }
            }
        }
    }

    private func saveLibrary(_ included: Bool) {
        guard let manga = detail?.manga else { return }
        let chosen = selection
        updating = true
        Task {
            defer { updating = false }
            do {
                let route = state.route
                if manga.inLibrary != included { try await state.client.setLibrary(id, included: included, route: route) }
                if included {
                    let previous = editableCategories(manga)
                    if previous != chosen { try await state.client.setCategories(id, previous: previous, selected: chosen, route: route) }
                }
                categoriesOpen = false
            } catch { state.report(error) }
            await state.reloadLibrary()
            await load()
        }
    }

    private func editableCategories(_ manga: Manga) -> Set<Int> {
        Set((manga.categories?.nodes ?? []).filter { $0.isDefaultCategory != true }.map(\.id))
    }
}
