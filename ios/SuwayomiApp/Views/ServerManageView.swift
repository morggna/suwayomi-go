import SwiftUI

struct ServerManageView: View {
    @EnvironmentObject private var state: AppState
    @State private var status: ServerStatus?
    @State private var enabled = false
    @State private var width = ""
    @State private var quality = ""
    @State private var busy = false
    @State private var feedback: String?
    @State private var error: String?

    var body: some View {
        Form {
            Section("服务状态") {
                if let status {
                    LabeledContent("书架漫画", value: status.libraryCount.formatted())
                    LabeledContent("章节总数", value: status.chapterCount.formatted())
                    LabeledContent("已下载 CBZ", value: status.downloadedCount.formatted())
                    LabeledContent("内存占用", value: "\((Double(status.memoryRSS) / 1_048_576).formatted(.number.precision(.fractionLength(1)))) MiB")
                    LabeledContent("运行时长", value: "\(status.uptime / 3600) 小时 \(status.uptime / 60 % 60) 分钟")
                    LabeledContent("超分引擎", value: engineStatus(status))
                    LabeledContent("像素上限", value: status.upscaleMaxPixels.formatted())
                } else if busy {
                    ProgressView()
                } else {
                    Button("重试") { Task { await load() } }
                }
            }
            if status != nil {
                Section("服务端超分设置") {
                    Toggle("启用服务端超分", isOn: $enabled)
                    LabeledContent("最大触发宽度 (px)") {
                        TextField("1–10000", text: $width).keyboardType(.numberPad).multilineTextAlignment(.trailing)
                    }
                    LabeledContent("WebP 质量") {
                        TextField("1–100", text: $quality).keyboardType(.numberPad).multilineTextAlignment(.trailing)
                    }
                    Button("保存配置") { Task { await save() } }
                }
                .disabled(busy)
            }
            if let feedback { Text(feedback).foregroundStyle(.secondary) }
            if let error { Text(error).foregroundStyle(.red) }
        }
        .navigationTitle("服务与超分管理")
        .task { await load() }
        .refreshable { await load() }
    }

    private func engineStatus(_ status: ServerStatus) -> String {
        if status.upscaleResidentActive { return "运行中" }
        let ttl = status.upscaleIdleTTL
        let duration = ttl.isMultiple(of: 60) ? "\(ttl / 60) 分钟" : "\(ttl) 秒"
        return "闲置休眠（\(duration)自动卸载）"
    }

    private func readStatus() async throws {
        let updated = try await state.client.fetchServerStatus()
        status = updated
        enabled = updated.upscaleEnabled
        width = String(updated.upscaleMaxWidth)
        quality = String(updated.upscaleWebPQuality)
    }

    private func load() async {
        guard !busy else { return }
        busy = true
        error = nil
        defer { busy = false }
        do { try await readStatus() }
        catch { if !Task.isCancelled { self.error = error.localizedDescription } }
    }

    private func save() async {
        guard !busy else { return }
        feedback = nil
        error = nil
        guard let width = Int(width), (1...10000).contains(width),
              let quality = Int(quality), (1...100).contains(quality) else {
            error = "请输入 1–10000 的宽度与 1–100 的质量。"
            return
        }
        busy = true
        defer { busy = false }
        do {
            try await state.client.saveUpscaleSettings(.init(upscaleEnabled: enabled, upscaleMaxWidth: width,
                                                            upscaleWebPQuality: quality))
            feedback = "配置已保存。"
            try await readStatus()
        } catch {
            if !Task.isCancelled { self.error = error.localizedDescription }
        }
    }
}
