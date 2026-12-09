import Foundation

struct ServerStatus: Codable {
    let libraryCount: Int
    let chapterCount: Int
    let downloadedCount: Int
    let uptime: Int64
    let memoryRSS: Int64
    let upscaleEnabled: Bool
    let upscaleMaxWidth: Int
    let upscaleMaxPixels: Int
    let upscaleWebPQuality: Int
    let upscaleResidentActive: Bool
    let upscaleIdleTTL: Int
}

struct UpscaleConfigPatch: Codable {
    let upscaleEnabled: Bool
    let upscaleMaxWidth: Int
    let upscaleWebPQuality: Int
}

struct SourcePrefOption: Codable, Hashable, Identifiable {
    let value: String
    let label: String
    var id: String { value }
}

struct SourcePrefField: Codable, Identifiable {
    let key: String
    let label: String
    let kind: String
    let secret: Bool
    let isSet: Bool
    let hasSecret: Bool
    let isCustom: Bool
    let value: String
    let defaultValue: String
    let options: [SourcePrefOption]?

    var id: String { key }
    var isURL: Bool { kind == "url" || kind == "select_or_custom" }

    enum CodingKeys: String, CodingKey {
        case key, label, kind, secret, isSet, hasSecret, isCustom, value, options
        case defaultValue = "default"
    }
}

struct SourcePrefGroup: Codable, Identifiable {
    let id: String
    let name: String
    let iconUrl: String
    let fields: [SourcePrefField]
}
