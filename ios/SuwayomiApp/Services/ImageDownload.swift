import Foundation

final class ImageDownload: NSObject, URLSessionDataDelegate, @unchecked Sendable {
    static let limit = 30 * 1024 * 1024
    private var result = Data()
    private var failure: Error?
    private let lock = NSLock()
    private var task: URLSessionDataTask?
    private var continuation: CheckedContinuation<Data, Error>?
    private var cancelled = false
    private let requireUpscaled: Bool

    init(requireUpscaled: Bool = false) {
        self.requireUpscaled = requireUpscaled
    }

    func load(_ request: URLRequest) async throws -> Data {
        let config = URLSessionConfiguration.ephemeral
        config.httpShouldSetCookies = false
        config.urlCache = nil
        config.timeoutIntervalForRequest = 25
        let session = URLSession(configuration: config, delegate: self, delegateQueue: nil)
        defer { session.finishTasksAndInvalidate() }
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { next in
                lock.lock()
                defer { lock.unlock() }
                guard !cancelled else { next.resume(throwing: CancellationError()); return }
                continuation = next
                task = session.dataTask(with: request)
                task?.resume()
            }
        } onCancel: { self.cancel() }
    }

    private func cancel() {
        lock.lock()
        defer { lock.unlock() }
        cancelled = true
        task?.cancel()
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void) {
        completionHandler(nil)
    }

    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive response: URLResponse,
                    completionHandler: @escaping (URLSession.ResponseDisposition) -> Void) {
        let http = response as? HTTPURLResponse
        let status = http?.statusCode ?? 0
        if status == 401 { failure = ServerError.unauthorized }
        else if !(200..<300).contains(status) { failure = ServerError.status(status) }
        else if requireUpscaled, http?.value(forHTTPHeaderField: "X-Suwayomi-Upscaled") != "1" {
            failure = ServerError.message("服务器尚未完成超分。")
        }
        else if response.expectedContentLength > Int64(Self.limit) { failure = ServerError.message("图片超过 30 MiB 下载上限。") }
        completionHandler(failure == nil ? .allow : .cancel)
    }

    func urlSession(_ session: URLSession, dataTask: URLSessionDataTask, didReceive data: Data) {
        guard failure == nil else { return }
        guard data.count <= Self.limit - result.count else {
            failure = ServerError.message("图片超过 30 MiB 下载上限。")
            dataTask.cancel()
            return
        }
        result.append(data)
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
        lock.lock()
        let next = continuation
        continuation = nil
        self.task = nil
        lock.unlock()
        if let failure = failure ?? error { next?.resume(throwing: failure) }
        else { next?.resume(returning: result) }
    }
}
