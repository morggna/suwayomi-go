import SwiftUI

struct ChapterFeed: View {
    @EnvironmentObject private var state: AppState
    let history: Bool
    @Binding var reading: ReadingSelection?
    @State private var chapters: [Chapter] = []
    @State private var loading = false
    @State private var more = false
    @State private var cursor: String?
    @State private var request = UUID()
    @State private var phase: LoadPhase = .loading
    @State private var expanded: Set<Int> = []

    private var title: String { history ? "历史" : "更新" }

    var body: some View {
        List {
            if case .failed(let message) = phase { LoadFailure(message: message) { await load() } }
            if chapters.isEmpty && phase == .loaded { ContentUnavailableView("暂无\(title)", systemImage: "clock") }
            ForEach(days, id: \.self) { day in
                Section(dayLabel(day)) {
                    ForEach(groups(day), id: \.self) { id in
                        let items = displayed.filter { $0.manga?.id == id && date($0) == day }
                        if let first = items.first { row(first) }
                        if items.count > 1 {
                            Button(expanded.contains(items[0].id) ? "收起" : "其他 \(items.count - 1) 话") {
                                let key = items[0].id
                                if expanded.contains(key) { expanded.remove(key) } else { expanded.insert(key) }
                            }.font(.caption)
                            if expanded.contains(items[0].id) {
                                ForEach(items.dropFirst()) { chapter in
                                    VStack(alignment: .leading, spacing: 6) {
                                        Divider()
                                        row(chapter)
                                    }
                                    .padding(.leading, 22)
                                    .listRowSeparator(.hidden)
                                }
                            }
                        }
                    }
                }
            }
            if more { Button("加载更多") { Task { await load(append: true) } }.disabled(loading) }
            if loading { ProgressView() }
        }
        .navigationTitle(title)
        .task(id: state.route) { await load() }
        .onChange(of: state.progressRevision) { if history { Task { await refreshHistory() } } }
        .refreshable { await load() }
    }

    private var displayed: [Chapter] {
        var result = chapters.map(state.applyProgress)
        if history {
            let ids = Set(result.map(\.id))
            result += state.localHistory.filter { !ids.contains($0.id) }
            result.sort { (serverDate($0.lastReadAt) ?? .distantPast) > (serverDate($1.lastReadAt) ?? .distantPast) }
        }
        return result
    }

    private var days: [Date] { Set(displayed.map(date)).sorted(by: >) }
    private func date(_ chapter: Chapter) -> Date {
        Calendar.current.startOfDay(for: serverDate(history ? chapter.lastReadAt : chapter.fetchedAt) ?? .distantPast)
    }

    private func dayLabel(_ date: Date) -> String {
        if Calendar.current.isDateInToday(date) { return "今天" }
        if Calendar.current.isDateInYesterday(date) { return "昨天" }
        return date.formatted(date: .abbreviated, time: .omitted)
    }

    private func groups(_ day: Date) -> [Int] {
        var seen = Set<Int>()
        return displayed.filter { date($0) == day }.compactMap { $0.manga?.id }.filter { seen.insert($0).inserted }
    }

    @ViewBuilder private func row(_ chapter: Chapter) -> some View {
                if let manga = chapter.manga {
                    Button {
                        reading = ReadingSelection(mangaId: manga.id, chapter: chapter)
                    } label: {
                        HStack(alignment: .top, spacing: 12) {
                            CoverView(path: coverPath(manga.thumbnailUrl, revision: manga.thumbnailUrlLastFetched)).frame(width: 46, height: 64)
                            VStack(alignment: .leading, spacing: 4) {
                                Text(manga.title).font(.headline).foregroundStyle(.primary).lineLimit(2)
                                Text(chapter.name ?? "章节").lineLimit(1)
                                HStack {
                                    if history { Text("第 \((chapter.lastPageRead ?? 0) + 1) 页") }
                                    if let date = serverDate(history ? chapter.lastReadAt : chapter.fetchedAt) {
                                        Text(date, style: .relative)
                                    }
                                }
                            }.font(.subheadline).foregroundStyle(.secondary)
                        }
                    }.buttonStyle(.plain).opacity(chapter.isRead == true ? 0.62 : 1)
                }
    }

    private func load(append: Bool = false) async {
        let route = state.route
        let id = UUID()
        request = id
        loading = true
        phase = .loading
        defer { if request == id { loading = false } }
        do {
            let result = try await (history ? state.client.fetchHistory(route, cursor: append ? cursor : nil) : state.client.fetchUpdates(route, cursor: append ? cursor : nil))
            guard request == id, !Task.isCancelled, route == state.route else { return }
            state.reconcileProgress(with: result.nodes)
            let existing = Set(chapters.map(\.id))
            chapters = append ? chapters + result.nodes.filter { !existing.contains($0.id) } : result.nodes
            cursor = result.pageInfo?.endCursor
            more = result.pageInfo?.hasNextPage == true && cursor != nil
            phase = .loaded
        } catch { if request == id, !Task.isCancelled { phase = .failed(error.localizedDescription) } }
    }

    private func refreshHistory() async {
        let route = state.route, id = request
        if let fresh = try? await state.client.fetchHistory(route, cursor: nil), route == state.route, id == request {
            state.reconcileProgress(with: fresh.nodes)
            let ids = Set(fresh.nodes.map(\.id))
            chapters = fresh.nodes + chapters.filter { !ids.contains($0.id) }
        }
    }
}
