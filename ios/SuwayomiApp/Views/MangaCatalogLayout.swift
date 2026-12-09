import SwiftUI

enum MangaCatalogLayout: String, CaseIterable, Identifiable {
    case twoColumns, threeColumns, list

    static let storageKey = "mangaCatalogLayout"
    static var initial: Self { UserDefaults.standard.bool(forKey: "shelfList") ? .list : .twoColumns }

    var id: Self { self }

    var title: String {
        switch self {
        case .twoColumns: return "2 列网格"
        case .threeColumns: return "3 列网格"
        case .list: return "列表"
        }
    }

    var columns: [GridItem] {
        let count = self == .list ? 1 : (self == .twoColumns ? 2 : 3)
        return Array(repeating: GridItem(.flexible(), spacing: self == .twoColumns ? 14 : 12, alignment: .top), count: count)
    }

    var rowSpacing: CGFloat { self == .twoColumns ? 18 : 14 }
}

struct MangaLayoutPicker: View {
    @Binding var layout: MangaCatalogLayout

    var body: some View {
        Picker("布局", selection: $layout) {
            ForEach(MangaCatalogLayout.allCases) { option in Text(option.title).tag(option) }
        }
    }
}

struct MangaCatalogTile: View {
    let manga: Manga
    let layout: MangaCatalogLayout
    let subtitle: String?
    let badge: String?

    var body: some View {
        if layout == .list {
            HStack(alignment: .center, spacing: 12) {
                cover.frame(width: 52, height: 74)
                VStack(alignment: .leading, spacing: 4) {
                    Text(manga.title).font(.body.weight(.medium)).lineLimit(2)
                    if let subtitle {
                        Text(subtitle).font(.caption).foregroundStyle(.secondary).lineLimit(1)
                    }
                }
                Spacer(minLength: 0)
            }
        } else {
            VStack(alignment: .leading, spacing: 6) {
                cover.aspectRatio(0.7, contentMode: .fit)
                    .overlay(alignment: .topTrailing) {
                        if let badge {
                            Text(badge).font(.caption2.bold()).lineLimit(1)
                                .padding(.horizontal, 6).padding(.vertical, 4)
                                .foregroundStyle(.white)
                                .background(.black.opacity(0.72), in: Capsule()).padding(4)
                        }
                    }
                Text(manga.title)
                    .font(layout == .twoColumns ? .subheadline.weight(.medium) : .caption)
                    .lineLimit(2, reservesSpace: true)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    private var cover: some View {
        CoverView(path: coverPath(manga.thumbnailUrl, revision: manga.thumbnailUrlLastFetched), cornerRadius: 12)
    }
}
