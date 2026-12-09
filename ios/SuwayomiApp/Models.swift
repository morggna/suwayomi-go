import Foundation

struct Connection<T: Codable>: Codable {
    let nodes: [T]
    var totalCount: Int? = nil
    var pageInfo: PageInfo? = nil
}

struct PageInfo: Codable { let endCursor: String?; let hasNextPage: Bool }

enum LoadPhase: Equatable { case loading, loaded, failed(String) }

struct Category: Codable, Identifiable {
    let id: Int
    let name: String
    let order: Int
    var `default`: Bool? = nil
    var isDefaultCategory: Bool? = nil
    var mangas: Connection<Member>? = nil
    struct Member: Codable { let id: Int }
}

struct Manga: Codable, Identifiable {
    let id: Int
    let title: String
    let thumbnailUrl: String?
    var thumbnailUrlLastFetched: String? = nil
    var unreadCount: Int?
    let categories: Connection<Category>?
    let lastReadChapter: Chapter?
    var firstUnreadChapter: Chapter? = nil
    var initialized: Bool? = nil
    var inLibrary: Bool? = nil
    let author: String?
    let artist: String?
    let description: String?
    let genre: [String]?
    let status: String?
    let source: Source?
    struct Source: Codable { let displayName: String }
}

struct MangaSource: Codable, Identifiable {
    let id: String
    let displayName: String
    let lang: String
    let iconUrl: String
    let supportsLatest: Bool
}

struct SourcePage: Decodable { let mangas: [Manga]; let hasNextPage: Bool }
enum SourceMode: String { case popular = "POPULAR", latest = "LATEST", search = "SEARCH" }

struct Chapter: Codable, Identifiable, Sendable {
    let id: Int
    let name: String?
    var isRead: Bool?
    let isDownloaded: Bool?
    var lastPageRead: Int?
    var lastReadAt: String?
    let fetchedAt: String?
    let uploadDate: String?
    var manga: ShelfTitle?
    var sourceOrder: Int? = nil
    var chapterNumber: Double? = nil
    var scanlator: String? = nil
}

struct ShelfTitle: Codable, Sendable {
    let id: Int
    let title: String
    let thumbnailUrl: String?
    var thumbnailUrlLastFetched: String? = nil
}

func coverPath(_ path: String?, revision: String?) -> String? {
    guard let path, let revision, !revision.isEmpty, var components = URLComponents(string: path) else { return path }
    components.queryItems = (components.queryItems ?? []) + [URLQueryItem(name: "fetchedAt", value: revision)]
    return components.string
}

struct Library: Codable {
    let categories: Connection<Category>
    let mangas: Connection<Manga>
}

struct Detail: Codable {
    let manga: Manga
    let chapters: Connection<Chapter>
}

struct ChapterPages: Codable {
    let chapter: Chapter
    let pages: [String]
}

enum UpscaleMode: String, CaseIterable, Identifiable, Sendable {
    case localMetal = "本地极速超分"
    case serverAI = "服务端 AI 超分"
    case off = "原图"

    var id: String { rawValue }

    static var defaultMode: Self {
        UserDefaults.standard.object(forKey: "serverUpscale") as? Bool == false ? .off : .localMetal
    }

    var badge: String {
        switch self {
        case .localMetal: return "本地超分"
        case .serverAI: return "服务端 AI"
        case .off: return "原图"
        }
    }
}

enum ReadingMode: String, CaseIterable, Identifiable {
    case webtoon = "条漫连续", rtl = "日漫右翻", ltr = "左翻"
    var id: String { rawValue }
}

func serverDate(_ value: String?) -> Date? {
    guard let value, let time = Double(value), time > 0 else { return nil }
    return Date(timeIntervalSince1970: time > 10_000_000_000 ? time / 1_000 : time)
}
