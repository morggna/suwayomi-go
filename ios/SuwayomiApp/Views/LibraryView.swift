import SwiftUI

struct LibraryView: View {
    @EnvironmentObject private var state: AppState
    @Binding var reading: ReadingSelection?
    @AppStorage(MangaCatalogLayout.storageKey) private var layout = MangaCatalogLayout.initial
    @AppStorage("shelfSort") private var sort = "最近阅读"
    @State private var category: Int?
    @State private var search = ""
    @State private var visible: [Manga] = []

    private var categories: [Category] {
        (state.library?.categories.nodes ?? []).filter { $0.isDefaultCategory != true || ($0.mangas?.totalCount ?? $0.mangas?.nodes.count ?? 0) > 0 }
            .sorted { $0.order < $1.order }
    }

    private func rebuild() {
        let members = categories.first(where: { $0.id == category })?.mangas?.nodes.map(\.id)
        let ids = members.map { Set($0) }
        let matches = (state.library?.mangas.nodes ?? []).filter { manga in
            (category == nil || category == -1 || ids?.contains(manga.id) == true)
                && (search.isEmpty || manga.title.localizedCaseInsensitiveContains(search))
        }
        let dates = Dictionary(uniqueKeysWithValues: matches.map { ($0.id, serverDate($0.lastReadChapter?.lastReadAt) ?? .distantPast) })
        visible = matches.sorted { left, right in
            if sort == "最近阅读" {
                let l = dates[left.id] ?? .distantPast
                let r = dates[right.id] ?? .distantPast
                if l != r { return l > r }
            }
            if sort == "未读数", left.unreadCount != right.unreadCount {
                return (left.unreadCount ?? 0) > (right.unreadCount ?? 0)
            }
            return left.title.localizedStandardCompare(right.title) == .orderedAscending
        }
    }

    var body: some View {
        ScrollView {
            ScrollViewReader { proxy in
                ScrollView(.horizontal) {
                    HStack {
                        ForEach(categories) { item in
                            categoryButton(item.name, id: item.id).id(item.id)
                        }
                        categoryButton("全部", id: nil).id(-1)
                    }.padding(.horizontal)
                }.scrollIndicators(.hidden)
                    .onChange(of: category) { _, selected in
                        if let selected { withAnimation(.easeInOut(duration: 0.22)) { proxy.scrollTo(selected, anchor: .center) } }
                    }
            }
            if case .failed(let error) = state.libraryPhase {
                LoadFailure(message: error) { await state.reloadLibrary() }
            } else if state.library == nil { ProgressView().padding(48) }
            else if visible.isEmpty { ContentUnavailableView("没有漫画", systemImage: "books.vertical") }
            LazyVGrid(columns: layout.columns, spacing: layout.rowSpacing) {
                ForEach(visible) { manga in
                    NavigationLink(value: manga.id) {
                        let unread = manga.unreadCount ?? 0
                        MangaCatalogTile(manga: manga, layout: layout,
                                         subtitle: unread > 0 ? "\(unread) 话未读" : "无未读章节",
                                         badge: unread > 0 ? unread.formatted() : nil)
                    }.buttonStyle(.plain)
                }
            }.padding(16)
        }
        .navigationTitle("书架")
        .searchable(text: $search, prompt: "搜索漫画")
        .onReceive(state.$library) { _ in
            Task { @MainActor in
                if category != -1, category == nil || !categories.contains(where: { $0.id == category }) {
                    category = categories.first?.id
                }
                rebuild()
            }
        }
        .onChange(of: search) { rebuild() }
        .onChange(of: sort) { rebuild() }
        .task(id: state.route) { await state.reloadLibrary() }
        .refreshable { await state.reloadLibrary() }
        .navigationDestination(for: Int.self) { MangaDetailView(id: $0, reading: $reading) }
        .toolbar {
            Menu("显示与排序", systemImage: "line.3.horizontal.decrease.circle") {
                MangaLayoutPicker(layout: $layout)
                Picker("排序", selection: $sort) {
                    ForEach(["最近阅读", "未读数", "标题"], id: \.self) { Text($0) }
                }
            }
        }
    }

    private func categoryButton(_ label: String, id: Int?) -> some View {
        Button(label) { category = id ?? -1; rebuild() }
            .buttonStyle(.bordered).tint(category == (id ?? -1) ? .accentColor : .secondary)
    }

}
