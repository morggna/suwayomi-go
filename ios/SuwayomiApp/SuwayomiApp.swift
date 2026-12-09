import SwiftUI

@main
@MainActor
struct SuwayomiApp: App {
    @StateObject private var state = AppState()

    var body: some Scene {
        WindowGroup {
            Group {
                if state.username == nil { LoginView() }
                else { RootTabView() }
            }
            .environmentObject(state)
            .onReceive(NotificationCenter.default.publisher(for: SuwayomiClient.expired).receive(on: DispatchQueue.main)) { event in
                let message = event.userInfo?["message"] as? String ?? "登录已失效，请重新登录。"
                Task { await state.authenticationExpired(message) }
            }
            .alert("Suwayomi", isPresented: Binding(get: { state.error != nil }, set: { if !$0 { state.error = nil } })) {
                Button("好") { state.error = nil }
            } message: { Text(state.error ?? "") }
        }
    }
}
