import SwiftUI

struct ManageView: View {
    @EnvironmentObject private var state: AppState
    @AppStorage("nativeReadingMode") private var mode = ReadingMode.webtoon
    @AppStorage("keepScreenAwake") private var awake = false
    @AppStorage("upscaleMode") private var upscaleMode = UpscaleMode.defaultMode
    @State private var probing = false
    @State private var clearing = false
    @State private var cacheBytes: Int64 = 0
    @State private var probeResult: String?
    @State private var lan = UserDefaults.standard.string(forKey: "lanURL") ?? ""
    @State private var lanPassword = ""

    var body: some View {
        Form {
            Section {
                RoutePicker()
                TextField("局域网地址（可选）", text: $lan, prompt: Text("http://192.168.1.10:4567"))
                    .keyboardType(.URL).textInputAutocapitalization(.never).autocorrectionDisabled()
                Button("保存局域网地址") { state.configureLAN(lan); probeResult = nil }
                if let route = state.lan, route.origin?.scheme == "https" {
                    SecureField("局域网密码", text: $lanPassword)
                    Button("局域网独立登录") {
                        let password = lanPassword
                        lanPassword = ""
                        Task {
                            do {
                                try await state.client.loginLAN(route, username: state.username ?? "", password: password)
                                state.select(route)
                            } catch { state.report(error) }
                        }
                    }.disabled(lanPassword.isEmpty)
                }
                Button(probing ? "探测中…" : "探测局域网") {
                    probing = true
                    Task {
                        let success: Bool
                        if let route = state.lan { success = await state.client.probeLocal(route) }
                        else { success = false }
                        probeResult = success ? "家庭服务器可达，可手动切换到局域网。" : "没有检测到家庭 Suwayomi 服务器。"
                        probing = false
                    }
                }.disabled(probing || state.lan == nil)
                if let probeResult { Text(probeResult).font(.footnote).foregroundStyle(.secondary) }
            } header: {
                Text("线路")
            } footer: {
                Text("仅为同一服务配置备用地址。局域网不会使用主服务器的令牌。需要认证时，请通过 HTTPS 独立登录。续期和管理走主服务器。")
            }
            Section("阅读") {
                Picker("默认阅读模式", selection: $mode) {
                    ForEach(ReadingMode.allCases) { mode in Text(mode.rawValue).tag(mode) }
                }
                Toggle("屏幕常亮", isOn: $awake)
                Picker("画质增强", selection: $upscaleMode) {
                    ForEach(UpscaleMode.allCases) { mode in Text(mode.rawValue).tag(mode) }
                }
                Text("本地模式使用 iPhone 的 Metal GPU 即时增强。服务端模式先显示原图，再替换为服务器生成的超分图片。原图模式保留原始画质。")
                    .font(.footnote).foregroundStyle(.secondary)
            }
            Section("管理") {
                NavigationLink { ServerManageView() } label: {
                    Label("服务与超分管理", systemImage: "cpu")
                }
                NavigationLink { SourcePrefsView() } label: {
                    Label("图源设置", systemImage: "slider.horizontal.3")
                }
                LabeledContent("图片缓存", value: ByteCountFormatter.string(fromByteCount: cacheBytes, countStyle: .file))
                Button("清理图片缓存", role: .destructive) {
                    clearing = true
                    Task {
                        await state.images.clear()
                        cacheBytes = await state.images.bytes()
                        clearing = false
                    }
                }.disabled(clearing)
            }
            Section("账户") {
                LabeledContent("账号", value: state.username ?? "")
                LabeledContent("版本", value: Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "2.0.0")
                Button("退出登录", role: .destructive) { Task { await state.signOut() } }
            }
        }
        .navigationTitle("更多")
        .task { cacheBytes = await state.images.bytes() }
    }
}
