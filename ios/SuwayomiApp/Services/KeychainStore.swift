import Foundation
import Security

struct Credentials: Codable {
    var accessToken: String
    let refreshToken: String
    let username: String
    let origin: URL
}

enum KeychainStore {
    private static let key: [String: Any] = [
        kSecClass as String: kSecClassGenericPassword,
        kSecAttrService as String: "\(Bundle.main.bundleIdentifier ?? "com.example.suwayomigo").session",
        kSecAttrAccount as String: "graphql"
    ]

    static func load() throws -> Credentials? {
        var query = key
        query[kSecReturnData as String] = true
        query[kSecMatchLimit as String] = kSecMatchLimitOne
        var result: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess, let data = result as? Data else {
            throw ServerError.message("无法读取系统钥匙串（\(status)）。")
        }
        do {
            return try JSONDecoder().decode(Credentials.self, from: data)
        } catch is DecodingError {
            try? delete()
            return nil
        }
    }

    static func save(_ value: Credentials) throws {
        let attributes: [String: Any] = [
            kSecValueData as String: try JSONEncoder().encode(value),
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        ]
        var status = SecItemUpdate(key as CFDictionary, attributes as CFDictionary)
        if status == errSecItemNotFound {
            status = SecItemAdd(key.merging(attributes) { _, new in new } as CFDictionary, nil)
        }
        guard status == errSecSuccess else { throw ServerError.message("无法保存登录状态（\(status)）") }
    }

    static func delete() throws {
        let status = SecItemDelete(key as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else {
            throw ServerError.message("无法清除系统钥匙串（\(status)）。")
        }
    }
}
