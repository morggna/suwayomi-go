import CryptoKit
import ImageIO
import UIKit

enum EnhanceInfo: Equatable, Sendable {
    case original(width: Int, height: Int, skipReason: String? = nil)
    case metalFX(inWidth: Int, inHeight: Int, outWidth: Int, outHeight: Int, ms: Int)
    case metalFallback(inWidth: Int, inHeight: Int, outWidth: Int, outHeight: Int, ms: Int)
    case metalSharpen(width: Int, height: Int, ms: Int)
    case serverAI(width: Int, height: Int)

    var isEnhanced: Bool {
        if case .original = self { return false }
        return true
    }

    func label(mode: UpscaleMode, pending: Bool) -> String {
        switch self {
        case .metalFX(let w, let h, let outW, let outH, let ms):
            return "本地 MetalFX \(w)×\(h) → \(outW)×\(outH) · \(ms)ms"
        case .metalFallback(let w, let h, let outW, let outH, let ms):
            return "本地 Metal \(w)×\(h) → \(outW)×\(outH) · \(ms)ms"
        case .metalSharpen(let w, let h, let ms):
            return "本地 Metal 锐化 \(w)×\(h) · \(ms)ms"
        case .serverAI(let w, let h):
            return "服务端 AI 2× · \(w)×\(h)"
        case .original(let w, let h, let reason):
            if mode == .off { return "原图 · \(w)×\(h)" }
            if pending {
                let label = mode == .localMetal ? "本地增强中…" : "服务端 AI 增强中…"
                return "\(label) · \(w)×\(h)"
            }
            if mode == .localMetal { return "未超分 · \(w)×\(h)（\(reason ?? "跳过")）" }
            return "原图 · \(w)×\(h)（服务端未返回超分）"
        }
    }
}

final class ImagePipeline: @unchecked Sendable {
    enum Kind: String { case covers = "SuwayomiCovers", pages = "SuwayomiPages" }
    final class Frame: @unchecked Sendable {
        let images: [UIImage]
        let size: CGSize
        let metalEligible: Bool
        let enhanceInfo: EnhanceInfo
        var isEnhanced: Bool { enhanceInfo.isEnhanced }
        private let backing: AnyObject?
        var image: UIImage { images[0] }

        init(images: [UIImage], size: CGSize, metalEligible: Bool = false, enhanceInfo: EnhanceInfo, backing: AnyObject? = nil) {
            self.images = images
            self.size = size
            self.metalEligible = metalEligible
            self.enhanceInfo = enhanceInfo
            self.backing = backing
        }
    }

    private let covers = NSCache<NSString, Frame>()
    private let pages = NSCache<NSString, Frame>()
    private let metalPages = NSCache<NSString, Frame>()
    private let metal = MetalUpscaler()
    private let jobs = ImageJobs()
    private let largeDecoder = DispatchQueue(label: "com.example.suwayomigo.large-decode", qos: .userInitiated)
    private let disk = DispatchQueue(label: "com.example.suwayomigo.images")
    private let fileLimit = 30 * 1024 * 1024
    private var diskEntries: [Kind: [URL: DiskEntry]] = [:]
    private var memoryWarningObserver: NSObjectProtocol?
    private struct DiskEntry { var size: Int; var date: Date }

    init() {
        covers.totalCostLimit = 16 * 1024 * 1024
        pages.totalCostLimit = 160 * 1024 * 1024
        pages.countLimit = 24
        metalPages.totalCostLimit = 128 * 1024 * 1024
        metalPages.countLimit = 12
        memoryWarningObserver = NotificationCenter.default.addObserver(
            forName: UIApplication.didReceiveMemoryWarningNotification, object: nil, queue: nil
        ) { [weak self] _ in
            self?.purgeMemoryCaches()
        }
    }

    deinit {
        if let memoryWarningObserver { NotificationCenter.default.removeObserver(memoryWarningObserver) }
    }

    private func purgeMemoryCaches() {
        covers.removeAllObjects()
        pages.removeAllObjects()
        metalPages.removeAllObjects()
    }

    private func key(_ path: String, user: String, identity: String) -> String {
        SHA256.hash(data: Data("\(user)\n\(identity)\n\(path)".utf8)).map { String(format: "%02x", $0) }.joined()
    }

    private func cache(_ kind: Kind) -> NSCache<NSString, Frame> { kind == .covers ? covers : pages }
    private func folder(_ kind: Kind) -> URL { URL.cachesDirectory.appendingPathComponent(kind.rawValue, isDirectory: true) }

    private func memoryKey(_ path: String, user: String, identity: String, limit: Int, longWidth: Int?) -> String {
        "\(user)\n\(identity)\n\(limit)/\(longWidth ?? 0)\n\(path)"
    }

    func memory(_ path: String, user: String, kind: Kind, limit: Int) -> UIImage? {
        memoryFrame(path, user: user, kind: kind, limit: limit)?.image
    }

    func memoryFrame(_ path: String, user: String, kind: Kind, limit: Int, identity: String = "", longWidth: Int? = nil) -> Frame? {
        cache(kind).object(forKey: memoryKey(path, user: user, identity: identity, limit: limit, longWidth: longWidth) as NSString)
    }

    func load(_ path: String, user: String, kind: Kind, limit: Int, route: ServerRoute, client: SuwayomiClient,
              identity: String = "", longWidth: Int? = nil, prefetch: Bool = false, requireUpscaled: Bool = false) async throws -> Frame {
        let memoryKey = memoryKey(path, user: user, identity: identity, limit: limit, longWidth: longWidth)
        if let frame = cache(kind).object(forKey: memoryKey as NSString) {
            return frame
        }
        return try await jobs.run("\(kind.rawValue)/\(route.id)/\(memoryKey)", prefetch: prefetch) {
            let location = self.folder(kind).appendingPathComponent(self.key(path, user: user, identity: identity))
            let cached = await self.readDisk(location)
            try Task.checkCancellation()
            var frame: Frame
            var downloaded: Data?
            if let cached, let decoded = try? await self.decode(cached, limit: limit, longWidth: longWidth) {
                frame = decoded
            } else {
                try Task.checkCancellation()
                let data = try await client.image(path, route: route, requireUpscaled: requireUpscaled)
                frame = try await self.decode(data, limit: limit, longWidth: longWidth)
                downloaded = data
            }
            if requireUpscaled {
                frame = Frame(images: frame.images, size: frame.size,
                              enhanceInfo: .serverAI(width: Int(frame.size.width), height: Int(frame.size.height)))
            }
            try Task.checkCancellation()
            let cost = frame.images.reduce(0) { sum, image in sum + (image.cgImage.map { $0.bytesPerRow * $0.height } ?? 0) }
            self.cache(kind).setObject(frame, forKey: memoryKey as NSString, cost: cost)
            self.disk.async { [downloaded] in
                if let data = downloaded {
                    try? FileManager.default.createDirectory(at: location.deletingLastPathComponent(), withIntermediateDirectories: true)
                    if self.evict(kind, reserving: data.count, replacing: location) {
                        if (try? data.write(to: location, options: [.atomic, .completeFileProtection])) != nil {
                            self.diskEntries[kind]?[location] = DiskEntry(size: data.count, date: .now)
                        }
                    }
                } else {
                    try? FileManager.default.setAttributes([.modificationDate: Date()], ofItemAtPath: location.path)
                    self.diskEntries[kind]?[location]?.date = .now
                }
            }
            return frame
        }
    }

    private func readDisk(_ location: URL) async -> Data? {
        await withCheckedContinuation { continuation in
            disk.async {
                guard let size = try? location.resourceValues(forKeys: [.fileSizeKey]).fileSize,
                      size <= self.fileLimit else {
                    continuation.resume(returning: nil)
                    return
                }
                continuation.resume(returning: try? Data(contentsOf: location))
            }
        }
    }

    private func metalKey(_ path: String, user: String, route: ServerRoute, chapterID: Int) -> String {
        "\(user)\n\(route.originKey)/\(chapterID)/localMetal\n\(path)"
    }

    func memoryMetal(_ path: String, user: String, route: ServerRoute, chapterID: Int) -> Frame? {
        metalPages.object(forKey: metalKey(path, user: user, route: route, chapterID: chapterID) as NSString)
    }

    func enhanceLocally(_ original: Frame, path: String, user: String, route: ServerRoute, chapterID: Int, prefetch: Bool) async throws -> Frame {
        guard original.metalEligible else { return original }
        let cacheKey = metalKey(path, user: user, route: route, chapterID: chapterID)
        if let cached = metalPages.object(forKey: cacheKey as NSString) { return cached }
        let frame = await metal.upscale(original, prefetch: prefetch) {
            self.metalPages.object(forKey: cacheKey as NSString)
        } store: { frame in
            if let image = frame.image.cgImage {
                self.metalPages.setObject(frame, forKey: cacheKey as NSString, cost: image.bytesPerRow * image.height)
            }
        }
        try Task.checkCancellation()
        if frame !== original { return frame }
        return Frame(images: original.images, size: original.size,
                     enhanceInfo: .original(width: Int(original.size.width), height: Int(original.size.height), skipReason: "增强回退"))
    }

    func setReaderScrolling(_ active: Bool, owner: UUID) {
        metal.setScrolling(active, owner: owner)
    }

    private func decode(_ data: Data, limit: Int, longWidth: Int?) async throws -> Frame {
        try await Task.detached(priority: .userInitiated) {
            guard let source = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache: false] as CFDictionary),
                  let info = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any],
                  let width = info[kCGImagePropertyPixelWidth] as? Int,
                  let height = info[kCGImagePropertyPixelHeight] as? Int, width > 0, height > 0 else {
                throw ServerError.message("图片无法解码。")
            }
            let rotated = [5, 6, 7, 8].contains(info[kCGImagePropertyOrientation] as? Int ?? 1)
            let displayWidth = rotated ? height : width
            let displayHeight = rotated ? width : height
            let ratio = Double(displayHeight) / Double(displayWidth)
            var edge = limit
            // Allow for the source raster and detached tiles to coexist during copying.
            let pixelBudget = max(1, (96 * 1024 * 1024 - data.count) / 8)
            if let longWidth, ratio > 2.5 {
                let budgetWidth = max(1, Int(sqrt(Double(pixelBudget) / ratio)))
                edge = min(displayHeight, Int(ceil(Double(min(displayWidth, longWidth, budgetWidth)) * ratio)))
            }
            let longest = Double(max(width, height))
            let originalPixels = Double(width) * Double(height)
            let scale = min(1, Double(edge) / longest)
            let large = originalPixels > 8_000_000 || originalPixels * scale * scale > 8_000_000
                || displayHeight > 4096 || height > 4096
            let animatedWebP = data.count > 20 && data[12..<16].elementsEqual("VP8X".utf8) && data[20] & 2 != 0
            let rasterTypes = ["public.jpeg", "public.png", "org.webmproject.webp", "com.compuserve.gif"]
            let skipReason: String?
            if animatedWebP || CGImageSourceGetCount(source) > 1 { skipReason = "动图跳过" }
            else if large || displayWidth > 1800 || displayHeight > 4096 || originalPixels > 6_000_000 { skipReason = "长图/超尺寸跳过" }
            else if max(displayWidth, displayHeight) > edge { skipReason = "已高清跳过" }
            else if !rasterTypes.contains((CGImageSourceGetType(source) as String?) ?? "") { skipReason = "不支持格式" }
            else { skipReason = nil }
            if large {
                let budgetEdge = max(1, Int(longest * sqrt(Double(pixelBudget) / originalPixels)))
                let maximumEdge = min(edge, budgetEdge)
                return try await withCheckedThrowingContinuation { continuation in
                    self.largeDecoder.async {
                        continuation.resume(with: Result {
                            try autoreleasepool { try Self.render(data, edge: maximumEdge, split: longWidth != nil, skipReason: skipReason) }
                        })
                    }
                }
            }
            return try Self.render(source, edge: edge, split: longWidth != nil, skipReason: skipReason)
        }.value
    }

    private static func render(_ data: Data, edge: Int, split: Bool, skipReason: String?) throws -> Frame {
        guard let source = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache: false] as CFDictionary) else {
            throw ServerError.message("图片无法解码。")
        }
        return try render(source, edge: edge, split: split, skipReason: skipReason)
    }

    private static func render(_ source: CGImageSource, edge: Int, split: Bool, skipReason: String?) throws -> Frame {
            guard let decoded = CGImageSourceCreateThumbnailAtIndex(source, 0, [
                kCGImageSourceCreateThumbnailFromImageAlways: true,
                kCGImageSourceCreateThumbnailWithTransform: true,
                kCGImageSourceShouldCacheImmediately: true,
                kCGImageSourceThumbnailMaxPixelSize: edge
            ] as CFDictionary) else { throw ServerError.message("图片无法解码。") }
            let size = CGSize(width: decoded.width, height: decoded.height)
            let reason = skipReason ?? (decoded.height > 4096 ? "长图/超尺寸跳过" : nil)
            let enhanceInfo = EnhanceInfo.original(width: decoded.width, height: decoded.height, skipReason: reason)
            if split, decoded.height > 4096 {
                let tiles = stride(from: 0, to: decoded.height, by: 2048).compactMap { top -> UIImage? in
                    let rect = CGRect(x: 0, y: top, width: decoded.width, height: min(2048, decoded.height - top))
                    return autoreleasepool {
                        guard let crop = decoded.cropping(to: rect),
                              let bitmap = CGContext(data: nil, width: crop.width, height: crop.height,
                                                     bitsPerComponent: 8, bytesPerRow: 0,
                                                     space: CGColorSpace(name: CGColorSpace.sRGB) ?? CGColorSpaceCreateDeviceRGB(),
                                                     bitmapInfo: CGBitmapInfo.byteOrder32Little.rawValue | CGImageAlphaInfo.noneSkipFirst.rawValue) else { return nil }
                        let bounds = CGRect(x: 0, y: 0, width: crop.width, height: crop.height)
                        bitmap.setFillColor(gray: 1, alpha: 1)
                        bitmap.fill(bounds)
                        bitmap.draw(crop, in: bounds)
                        return bitmap.makeImage().map {
                            let image = UIImage(cgImage: $0)
                            return image.preparingForDisplay() ?? image
                        }
                    }
                }
                guard tiles.count == (decoded.height + 2047) / 2048 else { throw ServerError.message("长图无法切分。") }
                return Frame(images: tiles, size: size, enhanceInfo: enhanceInfo)
            }
            let image = UIImage(cgImage: decoded)
            return Frame(images: [image.preparingForDisplay() ?? image], size: size, metalEligible: reason == nil, enhanceInfo: enhanceInfo)
    }

    private func evict(_ kind: Kind, reserving bytes: Int, replacing location: URL) -> Bool {
        let limit = (kind == .covers ? 50 : 300) * 1024 * 1024
        if diskEntries[kind] == nil {
            let keys: Set<URLResourceKey> = [.fileSizeKey, .contentModificationDateKey]
            guard let files = try? FileManager.default.contentsOfDirectory(at: folder(kind), includingPropertiesForKeys: Array(keys)) else { return false }
            var index: [URL: DiskEntry] = [:]
            for file in files {
                guard let info = try? file.resourceValues(forKeys: keys), let size = info.fileSize else { return false }
                index[file] = DiskEntry(size: size, date: info.contentModificationDate ?? .distantPast)
            }
            diskEntries[kind] = index
        }
        let entries = diskEntries[kind] ?? [:]
        var total = entries.values.reduce(bytes) { $0 + $1.size } - (entries[location]?.size ?? 0)
        guard total > limit else { return true }
        for (url, entry) in entries.sorted(by: { $0.value.date < $1.value.date }) where url != location && total > limit * 9 / 10 {
            do {
                try FileManager.default.removeItem(at: url)
                diskEntries[kind]?[url] = nil
                total -= entry.size
            } catch { continue }
        }
        return total <= limit
    }

    func bytes() async -> Int64 {
        await withCheckedContinuation { continuation in
            disk.async {
                var total: Int64 = 0
                for kind in [Kind.covers, .pages] {
                    let files = (try? FileManager.default.contentsOfDirectory(at: self.folder(kind), includingPropertiesForKeys: [.fileSizeKey])) ?? []
                    for file in files { total += Int64((try? file.resourceValues(forKeys: [.fileSizeKey]).fileSize) ?? 0) }
                }
                continuation.resume(returning: total)
            }
        }
    }

    func clear() async {
        await jobs.cancel()
        await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
            disk.async {
                self.purgeMemoryCaches()
                self.diskEntries.removeAll()
                for kind in [Kind.covers, .pages] { try? FileManager.default.removeItem(at: self.folder(kind)) }
                continuation.resume()
            }
        }
    }
}

private actor ImageJobs {
    private struct Job {
        let id: UUID
        let task: Task<ImagePipeline.Frame, Error>
        var users: Set<UUID>
    }
    private var active: [String: Job] = [:]
    private var running = 0
    private var waiting: [(id: UUID, prefetch: Bool, continuation: CheckedContinuation<Void, Never>)] = []

    func run(_ key: String, prefetch: Bool, work: @escaping @Sendable () async throws -> ImagePipeline.Frame) async throws -> ImagePipeline.Frame {
        try Task.checkCancellation()
        let user = UUID()
        let job: Job
        if var existing = active[key], !existing.task.isCancelled {
            existing.users.insert(user)
            job = existing
            if !prefetch, let index = waiting.firstIndex(where: { $0.id == job.id }) { waiting[index].prefetch = false }
        } else {
            let id = UUID()
            let task = Task {
                await acquire(id, prefetch: prefetch)
                defer { release() }
                try Task.checkCancellation()
                return try await work()
            }
            job = Job(id: id, task: task, users: [user])
        }
        active[key] = job
        defer { removeUser(key, job: job.id, user: user) }
        return try await withTaskCancellationHandler {
            let result = try await job.task.value
            try Task.checkCancellation()
            return result
        } onCancel: { Task { await self.removeUser(key, job: job.id, user: user) } }
    }

    private func removeUser(_ key: String, job id: UUID, user: UUID) {
        guard var job = active[key], job.id == id else { return }
        job.users.remove(user)
        if job.users.isEmpty { job.task.cancel(); active[key] = nil }
        else { active[key] = job }
    }

    func cancel() { active.values.forEach { $0.task.cancel() } }

    private func acquire(_ id: UUID, prefetch: Bool) async {
        if running < 4 { running += 1 }
        else { await withCheckedContinuation { waiting.append((id, prefetch, $0)) } }
    }

    private func release() {
        if waiting.isEmpty { running -= 1 }
        else { waiting.remove(at: waiting.firstIndex(where: { !$0.prefetch }) ?? 0).continuation.resume() }
    }
}
