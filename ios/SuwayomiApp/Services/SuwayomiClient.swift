import Foundation

struct ServerRoute: Hashable, Sendable, Identifiable {
    let origin: URL?
    var isLocal = false
    var rawValue: String { isLocal ? "局域网" : "主服务器" }
    var id: String { "\(rawValue)|\(originKey)" }
    var originKey: String { origin?.absoluteString ?? "" }

    static func parse(_ text: String) -> URL? {
        guard var parts = URLComponents(string: text.trimmingCharacters(in: .whitespacesAndNewlines)),
              let scheme = parts.scheme?.lowercased(), ["http", "https"].contains(scheme),
              let host = parts.host?.lowercased(), !host.isEmpty,
              parts.user == nil, parts.password == nil, parts.query == nil, parts.fragment == nil,
              parts.path.isEmpty || parts.path == "/",
              parts.port.map({ (1...65535).contains($0) }) ?? true else { return nil }
        parts.scheme = scheme
        parts.host = host
        parts.path = ""
        return parts.url
    }
}

enum ServerError: LocalizedError {
    case unauthorized, loginRejected, chapterMissing, status(Int), message(String)
    var errorDescription: String? {
        switch self {
        case .unauthorized: return "登录已失效，请重新登录。"
        case .loginRejected: return "账号或密码错误。"
        case .chapterMissing: return "该章节已不存在。"
        case .status(let code): return "服务器请求失败（HTTP \(code)）。"
        case .message(let text): return text
        }
    }
}

private final class RedirectGuard: NSObject, URLSessionTaskDelegate, @unchecked Sendable {
    func urlSession(_ session: URLSession, task: URLSessionTask,
                    willPerformHTTPRedirection response: HTTPURLResponse, newRequest request: URLRequest,
                    completionHandler: @escaping (URLRequest?) -> Void) {
        let source = response.url
        let target = request.url
        let same = source?.scheme == target?.scheme && source?.host == target?.host && source?.port == target?.port
        completionHandler(same && target?.user == nil && target?.password == nil ? request : nil)
    }
}

actor SuwayomiClient {
    static let expired = Notification.Name("Suwayomi.SessionExpired")
    private var credentials: Credentials?
    private var primary: ServerRoute
    private var lanSession: (origin: URL, token: String)?
    private var refreshing: Task<Credentials, Error>?
    private var generation = UUID()
    private let session: URLSession

    init(credentials: Credentials?, primary: ServerRoute) {
        self.credentials = credentials
        self.primary = primary
        let configuration = URLSessionConfiguration.ephemeral
        configuration.httpShouldSetCookies = false
        configuration.urlCache = nil
        configuration.timeoutIntervalForRequest = 25
        session = URLSession(configuration: configuration, delegate: RedirectGuard(), delegateQueue: nil)
    }

    func login(username: String, password: String, server: URL) async throws -> Credentials {
        let epoch = generation
        let destination = ServerRoute(origin: server)
        if server.scheme == "http" {
            let request = URLRequest(url: server.appendingPathComponent("api/v1/web/status"))
            _ = try await fetch(request, token: nil)
            guard epoch == generation else { throw CancellationError() }
            let next = Credentials(accessToken: "", refreshToken: "", username: username, origin: server)
            try install(next, at: destination)
            return next
        }
        guard server.scheme == "https" else { throw ServerError.message("登录需要 HTTPS。") }
        let body = try graphBody("mutation($input:LoginInput!){login(input:$input){accessToken refreshToken}}",
                                 ["input": ["username": username, "password": password]])
        let result: LoginData
        do { result = try await graph(body, destination, token: nil) }
        catch ServerError.unauthorized { throw ServerError.loginRejected }
        guard epoch == generation else { throw CancellationError() }
        let next = Credentials(accessToken: result.login.accessToken, refreshToken: result.login.refreshToken, username: username, origin: server)
        try install(next, at: destination)
        return next
    }

    private func install(_ next: Credentials, at destination: ServerRoute) throws {
        try KeychainStore.save(next)
        generation = UUID()
        refreshing?.cancel()
        refreshing = nil
        lanSession = nil
        credentials = next
        primary = destination
    }

    func signOut() throws {
        lanSession = nil
        generation = UUID()
        refreshing?.cancel()
        refreshing = nil
        credentials = nil
        try KeychainStore.delete()
    }

    func loginLAN(_ route: ServerRoute, username: String, password: String) async throws {
        guard route.isLocal, let origin = route.origin, origin.scheme == "https", credentials != nil else {
            throw ServerError.message("局域网独立登录需要 HTTPS。")
        }
        let epoch = generation
        let body = try graphBody("mutation($input:LoginInput!){login(input:$input){accessToken refreshToken}}",
                                 ["input": ["username": username, "password": password]])
        let result: LoginData = try await graph(body, route, token: nil)
        guard epoch == generation else { throw CancellationError() }
        lanSession = (origin, result.login.accessToken)
    }

    private func onRoute<T>(_ route: ServerRoute, action: (String?) async throws -> T) async throws -> T {
        if route.isLocal {
            let token = lanSession.flatMap { $0.origin == route.origin ? $0.token : nil }
            return try await action(token)
        }
        guard route == primary else { throw ServerError.unauthorized }
        if route.origin?.scheme == "http" { return try await action(nil) }
        return try await authenticated { try await action($0) }
    }

    private func refreshAccessToken(_ original: String) async throws -> Credentials {
        guard let current = credentials else { throw ServerError.unauthorized }
        if current.accessToken != original { return current }
        if let refreshing { return try await refreshing.value }
        let epoch = generation
        let refreshOrigin = current.origin
        let refreshToken = current.refreshToken
        let task = Task { () throws -> Credentials in
            do {
                let body = try graphBody("mutation($input:RefreshTokenInput!){refreshToken(input:$input){accessToken}}",
                                         ["input": ["refreshToken": refreshToken]])
                guard epoch == generation else { throw CancellationError() }
                try Task.checkCancellation()
                let result: RefreshData = try await graph(body, ServerRoute(origin: refreshOrigin), token: nil, refreshing: true)
                guard epoch == generation else { throw CancellationError() }
                var next = current
                next.accessToken = result.refreshToken.accessToken
                try KeychainStore.save(next)
                credentials = next
                return next
            } catch ServerError.unauthorized {
                guard epoch == generation else { throw CancellationError() }
                do {
                    try signOut()
                    NotificationCenter.default.post(name: Self.expired, object: self)
                } catch {
                    NotificationCenter.default.post(name: Self.expired, object: self,
                                                    userInfo: ["message": error.localizedDescription])
                    throw error
                }
                throw ServerError.unauthorized
            }
        }
        refreshing = task
        defer { if epoch == generation { refreshing = nil } }
        return try await task.value
    }

    private func authenticated<T>(_ action: (String) async throws -> T) async throws -> T {
        guard let token = credentials?.accessToken else { throw ServerError.unauthorized }
        let epoch = generation
        do {
            let value = try await action(token)
            guard epoch == generation else { throw CancellationError() }
            return value
        } catch ServerError.unauthorized {
            guard epoch == generation else { throw CancellationError() }
            let next = try await refreshAccessToken(token)
            guard epoch == generation else { throw CancellationError() }
            let value = try await action(next.accessToken)
            guard epoch == generation else { throw CancellationError() }
            return value
        }
    }

    private func graphBody(_ query: String, _ variables: [String: Any]) throws -> Data {
        try JSONSerialization.data(withJSONObject: ["query": query, "variables": variables])
    }

    private func graph<T: Decodable>(_ body: Data, _ route: ServerRoute, token: String?, refreshing: Bool = false) async throws -> T {
        guard let origin = route.origin else { throw ServerError.message("请先设置服务器地址。") }
        var request = URLRequest(url: origin.appendingPathComponent("api/graphql"))
        request.httpMethod = "POST"
        request.httpBody = body
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        let data = try await fetch(request, token: token, rejectForbidden: refreshing)
        let decoder = JSONDecoder()
        if let errors = try decoder.decode(ErrorEnvelope.self, from: data).errors, !errors.isEmpty {
            if errors.contains(where: { failure in
                let message = failure.message.split(whereSeparator: \.isNewline).first?.lowercased() ?? ""
                return message.contains("unauthorized") || failure.extensions?.code?.uppercased() == "UNAUTHENTICATED"
                    || (refreshing && (message.contains("invalid refresh token") || message.contains("invalid token")
                        || message.contains("invalid jwt") || message.contains("token expired")
                        || message.trimmingCharacters(in: .whitespacesAndNewlines) == "invalid"))
            }) {
                throw ServerError.unauthorized
            }
            if errors.contains(where: { failure in
                guard failure.path?.first == "updateChapter" else { return false }
                let message = failure.message.split(whereSeparator: \.isNewline).first?.lowercased() ?? ""
                return failure.extensions?.code?.uppercased() == "NOT_FOUND"
                    || message.contains("chapter not found") || message.contains("chapter does not exist")
                    || message.contains("no such chapter") || message.contains("collection is empty")
                    || message.contains("result is empty") || message.contains("list is empty")
            }) { throw ServerError.chapterMissing }
            throw ServerError.message("服务器未能完成请求。")
        }
        guard let result = try decoder.decode(Envelope<T>.self, from: data).data else { throw ServerError.message("服务器返回了空数据。") }
        return result
    }

    private func query<T: Decodable>(_ query: String, _ route: ServerRoute, _ variables: [String: Any] = [:]) async throws -> T {
        let body = try graphBody(query, variables)
        return try await onRoute(route) { try await graph(body, route, token: $0) }
    }

    private func fetch(_ request: URLRequest, token: String?, rejectForbidden: Bool = false) async throws -> Data {
        var request = request
        if let token { request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization") }
        let (data, response) = try await session.data(for: request)
        let status = (response as? HTTPURLResponse)?.statusCode ?? 0
        if status == 401 || (rejectForbidden && status == 403) { throw ServerError.unauthorized }
        guard (200..<300).contains(status) else { throw ServerError.status(status) }
        return data
    }

    private func adminRequest(_ path: String, body: Data? = nil) async throws -> Data {
        guard let origin = primary.origin, origin.scheme == "https" else { throw ServerError.message("服务器管理需要 HTTPS。") }
        var request = URLRequest(url: origin.appendingPathComponent("api/v1/web/\(path)"))
        if let body {
            request.httpMethod = "POST"
            request.httpBody = body
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        }
        return try await authenticated { token in
            try await fetch(request, token: token)
        }
    }

    func fetchServerStatus() async throws -> ServerStatus {
        let data = try await adminRequest("status")
        return try JSONDecoder().decode(ServerStatus.self, from: data)
    }

    func saveUpscaleSettings(_ patch: UpscaleConfigPatch) async throws {
        _ = try await adminRequest("upscale", body: JSONEncoder().encode(patch))
    }

    func fetchSourcePreferences() async throws -> [SourcePrefGroup] {
        let data = try await adminRequest("sources/prefs")
        return try JSONDecoder().decode([SourcePrefGroup].self, from: data)
    }

    func saveSourcePreferences(sourceId: String, values: [String: String]) async throws {
        let allowed = CharacterSet(charactersIn: "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-")
        guard !sourceId.isEmpty, sourceId != ".", sourceId != "..",
              sourceId.unicodeScalars.allSatisfy({ allowed.contains($0) }) else {
            throw ServerError.message("无效的图源编号。")
        }
        _ = try await adminRequest("sources/\(sourceId)/prefs", body: JSONEncoder().encode(values))
    }

    func image(_ path: String, route: ServerRoute, requireUpscaled: Bool = false) async throws -> Data {
        guard let origin = route.origin, path.hasPrefix("/"), !path.hasPrefix("//"), !path.contains("\\"),
              let url = URL(string: path, relativeTo: origin)?.absoluteURL,
              url.scheme == origin.scheme, url.host == origin.host, url.port == origin.port,
              url.user == nil, url.password == nil, url.fragment == nil,
              url.path.hasPrefix("/api/v1/"), !url.path.contains("\\"),
              !url.path.split(separator: "/").contains(where: { $0 == "." || $0 == ".." }) else {
            throw ServerError.message("图片地址不属于当前服务器。")
        }
        return try await onRoute(route) { token in
            var request = URLRequest(url: url)
            if let token { request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization") }
            return try await ImageDownload(requireUpscaled: requireUpscaled).load(request)
        }
    }

    func probeLocal(_ route: ServerRoute) async -> Bool {
        guard route.isLocal, let origin = route.origin else { return false }
        var request = URLRequest(url: origin.appendingPathComponent("api/graphql"), timeoutInterval: 1.5)
        request.httpMethod = "POST"
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.httpBody = try? graphBody("{__schema{queryType{name} mutationType{name}}}", [:])
        guard let (data, response) = try? await session.data(for: request),
              let code = (response as? HTTPURLResponse)?.statusCode, [200, 401].contains(code) else { return false }
        if code == 401 { return true }
        guard
              let json = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] else { return false }
        return json["data"] is [String: Any] || json["errors"] is [[String: Any]]
    }

    func fetchLibrary(_ route: ServerRoute) async throws -> Library {
        try await query("""
            { categories(order:[{by:ORDER,byType:ASC}]){nodes{id name order default isDefaultCategory mangas{totalCount nodes{id}}}}
              mangas(condition:{inLibrary:true}){nodes{id title thumbnailUrl thumbnailUrlLastFetched unreadCount
                lastReadChapter{id lastReadAt} firstUnreadChapter{id name chapterNumber lastPageRead isRead sourceOrder}}} }
            """, route)
    }

    func fetchUpdates(_ route: ServerRoute, cursor: String?) async throws -> Connection<Chapter> {
        try await feed(route, cursor: cursor, filter: "inLibrary:{equalTo:true}", sort: "FETCHED_AT")
    }

    func fetchHistory(_ route: ServerRoute, cursor: String?) async throws -> Connection<Chapter> {
        try await feed(route, cursor: cursor, filter: "lastReadAt:{isNull:false,notEqualToAll:[\"0\"]}", sort: "LAST_READ_AT")
    }

    private func feed(_ route: ServerRoute, cursor: String?, filter: String, sort: String) async throws -> Connection<Chapter> {
        let result: Feed = try await query("""
            query($cursor:Cursor){chapters(first:50,after:$cursor,filter:{\(filter)},
                order:[{by:\(sort),byType:DESC},{by:SOURCE_ORDER,byType:DESC},{by:ID,byType:DESC}]){
                pageInfo{endCursor hasNextPage}
                nodes{id name fetchedAt uploadDate lastReadAt lastPageRead isRead sourceOrder manga{id title thumbnailUrl thumbnailUrlLastFetched}}}}
            """, route, cursor.map { ["cursor": $0] } ?? [:])
        return result.chapters
    }

    func fetchMangaDetail(_ id: Int, route: ServerRoute) async throws -> Detail {
        try await query("""
            query($id:Int!){manga(id:$id){id title thumbnailUrl thumbnailUrlLastFetched initialized inLibrary categories{nodes{id name order default isDefaultCategory}} author artist description genre status source{displayName}
                firstUnreadChapter{id name chapterNumber lastPageRead isRead sourceOrder}}
                chapters(condition:{mangaId:$id},order:[{by:SOURCE_ORDER,byType:DESC}]){
                nodes{id name isRead isDownloaded lastPageRead lastReadAt uploadDate fetchedAt chapterNumber scanlator sourceOrder}}}
            """, route, ["id": id])
    }

    func refreshManga(_ id: Int, route: ServerRoute) async throws {
        let _: RefreshManga = try await query("mutation($input:FetchMangaAndChaptersInput!){fetchMangaAndChapters(input:$input){__typename}}",
                                              route, ["input": ["id": id, "fetchManga": true, "fetchChapters": true]])
    }

    func fetchSources(_ route: ServerRoute) async throws -> [MangaSource] {
        struct Result: Decodable { let sources: Connection<MangaSource> }
        let result: Result = try await query("{sources{nodes{id displayName lang iconUrl supportsLatest}}}", route)
        return result.sources.nodes
    }

    func browse(source: String, page: Int, mode: SourceMode, search: String, route: ServerRoute) async throws -> SourcePage {
        struct Result: Decodable { let fetchSourceManga: SourcePage? }
        var input: [String: Any] = ["source": source, "page": page, "type": mode.rawValue]
        if mode == .search { input["query"] = search }
        let result: Result = try await query("mutation($input:FetchSourceMangaInput!){fetchSourceManga(input:$input){hasNextPage mangas{id title inLibrary thumbnailUrl thumbnailUrlLastFetched}}}", route, ["input": input])
        guard let page = result.fetchSourceManga else { throw ServerError.message("图源未返回结果。") }
        return page
    }

    func setLibrary(_ id: Int, included: Bool, route: ServerRoute) async throws {
        struct Result: Decodable { let updateManga: SavedManga? }
        let result: Result = try await query("mutation($input:UpdateMangaInput!){updateManga(input:$input){manga{id}}}", route,
                                            ["input": ["id": id, "patch": ["inLibrary": included]]])
        guard result.updateManga?.manga.id == id else { throw ServerError.message("服务器未确认书架变更。") }
    }

    func setCategories(_ id: Int, previous: Set<Int>, selected: Set<Int>, route: ServerRoute) async throws {
        struct Result: Decodable { let updateMangaCategories: SavedManga? }
        let patch = ["addToCategories": Array(selected.subtracting(previous)), "removeFromCategories": Array(previous.subtracting(selected))]
        let result: Result = try await query("mutation($input:UpdateMangaCategoriesInput!){updateMangaCategories(input:$input){manga{id}}}", route,
                                            ["input": ["id": id, "patch": patch]])
        guard result.updateMangaCategories?.manga.id == id else { throw ServerError.message("服务器未确认分类变更。") }
    }

    func fetchChapterPages(_ id: Int, route: ServerRoute) async throws -> ChapterPages {
        let result: Pages = try await query("""
            mutation($input:FetchChapterPagesInput!){fetchChapterPages(input:$input){chapter{id name lastPageRead isRead} pages}}
            """, route, ["input": ["chapterId": id]])
        guard let pages = result.fetchChapterPages, !pages.pages.isEmpty else { throw ServerError.message("本话暂无可读图片。") }
        return pages
    }

    func updateChapter(_ id: Int, page: Int? = nil, read: Bool? = nil, route: ServerRoute) async throws -> Chapter {
        var patch: [String: Any] = [:]
        if let page { patch["lastPageRead"] = page }
        if let read { patch["isRead"] = read }
        let result: Update = try await query("mutation($input:UpdateChapterInput!){updateChapter(input:$input){chapter{id lastReadAt lastPageRead isRead}}}",
                                       route, ["input": ["id": id, "patch": patch]])
        guard let chapter = result.updateChapter?.chapter, chapter.id == id else { throw ServerError.message("服务器没有确认章节进度。") }
        return chapter
    }

    private struct Envelope<T: Decodable>: Decodable { let data: T? }
    private struct ErrorEnvelope: Decodable {
        struct Failure: Decodable {
            struct Extensions: Decodable { let code: String? }
            let message: String
            let extensions: Extensions?
            var path: [String]? {
                pathSegments?.compactMap(\.name)
            }
            private let pathSegments: [PathSegment]?
            enum CodingKeys: String, CodingKey { case message, extensions; case pathSegments = "path" }
            private struct PathSegment: Decodable {
                let name: String?
                init(from decoder: Decoder) throws {
                    name = try? decoder.singleValueContainer().decode(String.self)
                }
            }
        }
        let errors: [Failure]?
    }
    private struct LoginData: Decodable {
        struct Pair: Decodable { let accessToken: String; let refreshToken: String }
        let login: Pair
    }
    private struct RefreshData: Decodable {
        struct Access: Decodable { let accessToken: String }
        let refreshToken: Access
    }
    private struct Feed: Decodable { let chapters: Connection<Chapter> }
    private struct SavedManga: Decodable { let manga: ID; struct ID: Decodable { let id: Int } }
    private struct RefreshManga: Decodable { let fetchMangaAndChapters: Payload?; struct Payload: Decodable {} }
    private struct Pages: Decodable { let fetchChapterPages: ChapterPages? }
    private struct Update: Decodable {
        struct Result: Decodable { let chapter: Chapter }
        let updateChapter: Result?
    }
}
