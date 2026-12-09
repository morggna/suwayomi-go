import SwiftUI

struct ReadingSelection: Identifiable {
    let mangaId: Int
    let chapter: Chapter
    var chapters: [Chapter]? = nil
    var id: Int { chapter.id }
}

struct RootTabView: View {
    @EnvironmentObject private var state: AppState
    @State private var reading: ReadingSelection?

    var body: some View {
        TabView {
            NavigationStack { LibraryView(reading: $reading) }
                .tabItem { Label("书架", systemImage: "books.vertical") }
            NavigationStack { ChapterFeed(history: false, reading: $reading) }
                .tabItem { Label("更新", systemImage: "clock.arrow.circlepath") }
            NavigationStack { ChapterFeed(history: true, reading: $reading) }
                .tabItem { Label("历史", systemImage: "clock") }
            NavigationStack { BrowseView(reading: $reading) }
                .tabItem { Label("浏览", systemImage: "safari") }
            NavigationStack { ManageView() }
                .tabItem { Label("更多", systemImage: "ellipsis.circle") }
        }
        .fullScreenCover(item: $reading, onDismiss: {
            state.scheduleMetadataRefresh()
        }) { selection in
            NativeReaderView(selection: selection)
                .environmentObject(state)
        }
    }
}

struct LoginView: View {
    @EnvironmentObject private var state: AppState
    @AppStorage("serverUsername") private var user = ""
    @State private var server = UserDefaults.standard.string(forKey: "serverURL") ?? ""
    @State private var password = ""
    @State private var busy = false

    var body: some View {
        let origin = ServerRoute.parse(server)
        let anonymous = origin?.scheme == "http"
        NavigationStack {
            Form {
                Section {
                    VStack(spacing: 12) {
                        Image("SuwayomiLogo").resizable().scaledToFit().frame(width: 76, height: 76)
                            .clipShape(RoundedRectangle(cornerRadius: 17))
                        Text("Suwayomi Go").font(.title.bold())
                    }.frame(maxWidth: .infinity).padding(.vertical, 14)
                }
                Section("登录") {
                    TextField("服务器地址", text: $server, prompt: Text("https://manga.example.com"))
                        .keyboardType(.URL).textInputAutocapitalization(.never).autocorrectionDisabled()
                    if anonymous {
                        Text("HTTP 连接不加密，仅支持匿名访问。需要登录时请使用 HTTPS。").font(.footnote).foregroundStyle(.secondary)
                    } else {
                        TextField("账号", text: $user).textContentType(.username).textInputAutocapitalization(.never).autocorrectionDisabled()
                        SecureField("密码", text: $password).textContentType(.password)
                    }
                    Button(busy ? "连接中…" : anonymous ? "匿名连接" : "登录") {
                        busy = true
                        Task {
                            await state.login(username: anonymous ? "本机访客" : user, password: anonymous ? "" : password, server: server)
                            if state.username != nil { password = "" }
                            busy = false
                        }
                    }.disabled(busy || origin == nil || (!anonymous && (user.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || password.isEmpty)))
                }.disabled(busy)
            }
        }
    }
}

struct LoadFailure: View {
    let message: String
    let retry: () async -> Void
    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(message).foregroundStyle(.secondary)
            Button("重试") { Task { await retry() } }.buttonStyle(.borderless)
        }
    }
}

struct RoutePicker: View {
    @EnvironmentObject private var state: AppState
    var body: some View {
        Picker("线路", selection: Binding(get: { state.route }, set: { state.select($0) })) {
            Text(state.primary.rawValue).tag(state.primary)
            if let lan = state.lan { Text(lan.rawValue).tag(lan) }
        }
    }
}

struct CoverView: View {
    @EnvironmentObject private var state: AppState
    let path: String?
    var fits = false
    var cornerRadius: CGFloat = 8
    var routeOverride: ServerRoute? = nil
    @State private var loaded: UIImage?
    @State private var loadedKey = ""
    @State private var failure: String?
    @State private var revision = 0

    var body: some View {
        let user = state.username ?? ""
        let route = routeOverride ?? state.route
        let key = "\(user)|\(route.originKey)|\(path ?? "")"
        Color.secondary.opacity(0.12)
            .overlay {
                if loadedKey == key, let loaded {
                    Image(uiImage: loaded).resizable().aspectRatio(contentMode: fits ? .fit : .fill)
                } else if loadedKey == key, let failure {
                    Button { revision += 1 } label: { Image(systemName: "arrow.clockwise") }
                        .buttonStyle(.borderless).accessibilityLabel("重试封面")
                        .accessibilityHint(failure)
                } else if path == nil {
                    Image(systemName: "book.closed").foregroundStyle(.secondary)
                }
            }
        .clipped()
        .clipShape(RoundedRectangle(cornerRadius: cornerRadius, style: .continuous))
        .task(id: "\(key)|\(route.id)|\(revision)") {
            if loadedKey != key { loaded = nil }
            loadedKey = key
            failure = nil
            guard loaded == nil, let path, !user.isEmpty else { return }
            do {
                let frame = try await state.images.load(path, user: user, kind: .covers, limit: 480,
                                                        route: route, client: state.client, identity: route.originKey)
                guard !Task.isCancelled else { return }
                loaded = frame.image
            } catch { if !Task.isCancelled { failure = error.localizedDescription } }
        }
    }
}
