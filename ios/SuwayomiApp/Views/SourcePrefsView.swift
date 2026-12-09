import SwiftUI

struct SourcePrefsView: View {
    @EnvironmentObject private var state: AppState
    @State private var groups: [SourcePrefGroup] = []
    @State private var loading = true
    @State private var error: String?

    var body: some View {
        List {
            if loading && groups.isEmpty { ProgressView() }
            if let error {
                Text(error).foregroundStyle(.red)
                Button("重试") { Task { await load() } }
            }
            if !loading && groups.isEmpty && error == nil { Text("没有可用图源") }
            ForEach(groups) { group in
                NavigationLink {
                    SourcePrefEditorView(group: group) { updated in
                        if let index = groups.firstIndex(where: { $0.id == updated.id }) {
                            groups[index] = updated
                        }
                    }
                } label: {
                    HStack(spacing: 12) {
                        CoverView(path: group.iconUrl, fits: true, routeOverride: state.primary)
                            .frame(width: 36, height: 36)
                            .accessibilityHidden(true)
                        VStack(alignment: .leading, spacing: 4) {
                            Text(group.name)
                            Text(summary(group)).font(.caption).foregroundStyle(.secondary).lineLimit(2)
                        }
                    }
                }
            }
        }
        .navigationTitle("图源设置")
        .task { await load() }
        .refreshable { await load() }
    }

    private func load() async {
        loading = true
        error = nil
        defer { loading = false }
        do { groups = try await state.client.fetchSourcePreferences() }
        catch { if !Task.isCancelled { self.error = error.localizedDescription } }
    }

    private func summary(_ group: SourcePrefGroup) -> String {
        var values = group.fields.compactMap { field -> String? in
            guard !field.secret else { return nil }
            if field.isURL {
                guard let host = URLComponents(string: field.value)?.host else { return nil }
                return "\(field.label) \(host)"
            }
            if let option = field.options?.first(where: { $0.value == field.value }) {
                return "\(field.label) \(option.label)"
            }
            if field.key == "username", !field.value.isEmpty { return "账号 \(field.value)" }
            return nil
        }
        if group.fields.contains(where: { $0.secret && $0.hasSecret }) {
            values.insert("已配置凭据", at: 0)
        }
        return values.isEmpty ? "暂无配置" : values.joined(separator: " · ")
    }
}

struct SourcePrefEditorView: View {
    private enum Selection: Hashable { case preset(String), custom }

    @EnvironmentObject private var state: AppState
    @State private var group: SourcePrefGroup
    @State private var drafts: [String: String]
    @State private var custom: Set<String>
    @State private var saving = false
    @State private var feedback: String?
    @State private var error: String?
    private let onSaved: (SourcePrefGroup) -> Void

    init(group: SourcePrefGroup, onSaved: @escaping (SourcePrefGroup) -> Void) {
        _group = State(initialValue: group)
        _drafts = State(initialValue: Self.drafts(for: group))
        _custom = State(initialValue: Self.customKeys(for: group))
        self.onSaved = onSaved
    }

    var body: some View {
        Form {
            Section {
                ForEach(group.fields) { field in fieldEditor(field) }
                if group.fields.isEmpty { Text("此图源没有可编辑设置。") }
                else { Button("保存设置") { Task { await save() } } }
            }
            .disabled(saving)
            if let feedback { Text(feedback).foregroundStyle(.secondary) }
            if let error { Text(error).foregroundStyle(.red) }
        }
        .navigationTitle(group.name)
    }

    @ViewBuilder
    private func fieldEditor(_ field: SourcePrefField) -> some View {
        if field.secret {
            VStack(alignment: .leading, spacing: 6) {
                HStack {
                    Text(field.label)
                    if field.hasSecret { Text("已配置").font(.caption).foregroundStyle(.secondary) }
                }
                SecureField(field.hasSecret ? "已配置，留空保持不变" : "请输入", text: binding(field))
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .accessibilityLabel(field.label)
            }
        } else if let options = field.options, !options.isEmpty, field.kind == "select" || field.kind == "select_or_custom" {
            Picker(field.label, selection: selection(field)) {
                ForEach(options) { option in Text(option.label).tag(Selection.preset(option.value)) }
                if field.kind == "select_or_custom" {
                    Text("自定义").tag(Selection.custom)
                } else if !options.contains(where: { $0.value == drafts[field.key] }) {
                    let value = drafts[field.key, default: ""]
                    Text(value.isEmpty ? "未设置" : value).tag(Selection.preset(value))
                }
            }
            if custom.contains(field.key) { textField(field) }
        } else {
            textField(field)
        }
    }

    private func textField(_ field: SourcePrefField) -> some View {
        TextField(field.label, text: binding(field), prompt: Text(field.defaultValue.isEmpty ? "请输入" : field.defaultValue))
            .textInputAutocapitalization(.never)
            .autocorrectionDisabled()
            .keyboardType(field.isURL ? .URL : .default)
    }

    private func binding(_ field: SourcePrefField) -> Binding<String> {
        Binding(get: { drafts[field.key, default: ""] }, set: { drafts[field.key] = $0 })
    }

    private func selection(_ field: SourcePrefField) -> Binding<Selection> {
        Binding {
            custom.contains(field.key) ? .custom : .preset(drafts[field.key, default: ""])
        } set: { selection in
            switch selection {
            case .custom: custom.insert(field.key)
            case .preset(let value):
                custom.remove(field.key)
                drafts[field.key] = value
            }
        }
    }

    private static func drafts(for group: SourcePrefGroup) -> [String: String] {
        Dictionary(uniqueKeysWithValues: group.fields.filter { !$0.secret }.map { ($0.key, $0.value) })
    }

    private static func customKeys(for group: SourcePrefGroup) -> Set<String> {
        Set(group.fields.filter { field in
            !field.secret && field.kind == "select_or_custom"
                && field.options?.contains(where: { $0.value == field.value }) == false
        }.map(\.key))
    }

    private func save() async {
        guard !saving else { return }
        saving = true
        feedback = nil
        error = nil
        defer { saving = false }
        let values = group.fields.reduce(into: [String: String]()) { values, field in
            let value = drafts[field.key, default: ""]
            if !field.secret || !value.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                values[field.key] = value
            }
        }
        do {
            try await state.client.saveSourcePreferences(sourceId: group.id, values: values)
            for field in group.fields where field.secret { drafts[field.key] = nil }
            feedback = "设置已保存。"
            async let reload: Void = state.reloadSources()
            let groups = try await state.client.fetchSourcePreferences()
            if let updated = groups.first(where: { $0.id == group.id }) {
                group = updated
                drafts = Self.drafts(for: updated)
                custom = Self.customKeys(for: updated)
                onSaved(updated)
            }
            await reload
        } catch {
            if !Task.isCancelled { self.error = error.localizedDescription }
        }
    }
}
