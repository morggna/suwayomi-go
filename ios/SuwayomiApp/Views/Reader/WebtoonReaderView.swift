import SwiftUI
import UIKit

struct WebtoonReaderView: UIViewControllerRepresentable {
    let source: ReaderImages
    let chapterID: Int
    let index: Int
    let jumpID: UUID
    let hasNext: Bool
    let onPage: (Int) -> Void
    let onImage: (Int, Int) -> Void
    let onStatus: (Int, Int, EnhanceInfo, Bool) -> Void
    let onToggle: () -> Void
    let onNext: () -> Void

    func makeUIViewController(context: Context) -> WebtoonController { WebtoonController(self) }
    func updateUIViewController(_ controller: WebtoonController, context: Context) { controller.update(self) }
}

@MainActor
final class WebtoonController: UICollectionViewController, UICollectionViewDataSourcePrefetching, UIGestureRecognizerDelegate {
    private var input: WebtoonReaderView
    private var ratios: [Int: CGFloat] = [:]
    private var defaultRatio: CGFloat = 1.414
    private var pendingDefaultRatio: CGFloat?
    private var zoom: CGFloat = 1
    private var initialZoom: CGFloat = 1
    private var lastWidth: CGFloat = 0
    private var initialPosition: Int?
    private var adjusting = false
    private var lastReported: Int?
    private var pendingRatios: [Int: CGFloat] = [:]
    private var applyingRatios = false
    private var nextAvailable = false
    private var preload: [Int: Task<Void, Never>] = [:]
    private var enhancements: [Int: Task<Void, Never>] = [:]
    private let scrollOwner = UUID()
    private let imagePipeline: ImagePipeline
    private var loadedPages: Set<Int> = []
    private var rotationAnchor: (Int, CGFloat)?

    init(_ input: WebtoonReaderView) {
        self.input = input
        imagePipeline = input.source.pipeline
        initialPosition = input.index
        let layout = WebtoonLayout()
        super.init(collectionViewLayout: layout)
    }

    required init?(coder: NSCoder) { fatalError("init(coder:) is unavailable") }

    override func viewDidLoad() {
        super.viewDidLoad()
        (collectionViewLayout as? WebtoonLayout)?.sizing = { [weak self] index, width in
            guard let self else { return 0 }
            if let index { return max(1, (width * (self.ratios[index] ?? self.defaultRatio)).rounded()) }
            return self.input.hasNext ? 80 : 0
        }
        collectionView.backgroundColor = .black
        collectionView.contentInsetAdjustmentBehavior = .never
        collectionView.decelerationRate = .normal
        collectionView.showsVerticalScrollIndicator = false
        collectionView.showsHorizontalScrollIndicator = false
        collectionView.prefetchDataSource = self
        collectionView.register(WebtoonCell.self, forCellWithReuseIdentifier: "page")
        collectionView.register(NextChapterFooter.self, forSupplementaryViewOfKind: UICollectionView.elementKindSectionFooter, withReuseIdentifier: "next")
        let single = UITapGestureRecognizer(target: self, action: #selector(tap(_:)))
        let double = UITapGestureRecognizer(target: self, action: #selector(doubleTap(_:)))
        double.numberOfTapsRequired = 2
        single.require(toFail: double)
        single.delegate = self
        double.delegate = self
        let pinch = UIPinchGestureRecognizer(target: self, action: #selector(pinch(_:)))
        collectionView.addGestureRecognizer(single)
        collectionView.addGestureRecognizer(double)
        collectionView.addGestureRecognizer(pinch)
        nextAvailable = input.hasNext
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        var target = touch.view
        while let view = target, view !== collectionView {
            if view is UIControl { return false }
            target = view.superview
        }
        return true
    }

    func update(_ value: WebtoonReaderView) {
        let previousRoute = input.source.route
        let previousMode = input.source.mode
        let changed = value.chapterID != input.chapterID || value.source.paths != input.source.paths
        let jump = value.jumpID != input.jumpID
        input = value
        guard isViewLoaded else { return }
        if changed {
            clearPrefetch()
            loadedPages.removeAll()
            ratios = [:]
            pendingRatios = [:]
            defaultRatio = 1.414
            pendingDefaultRatio = nil
            zoom = 1
            (collectionViewLayout as? WebtoonLayout)?.zoom = zoom
            lastReported = nil
            initialPosition = value.index
            collectionView.reloadData()
            collectionView.setNeedsLayout()
        } else if jump {
            move(to: value.index)
            DispatchQueue.main.async { [weak self] in
                guard let self, self.input.chapterID == value.chapterID, self.input.jumpID == value.jumpID else { return }
                self.input.onPage(value.index)
            }
        }
        if !changed, value.source.route != previousRoute || value.source.mode != previousMode {
            clearPrefetch()
            collectionView.reloadItems(at: collectionView.indexPathsForVisibleItems)
            if let lastReported { setPrefetch(around: lastReported) }
        }
        if nextAvailable != value.hasNext {
            nextAvailable = value.hasNext
            collectionViewLayout.invalidateLayout()
        }
    }

    override func viewWillTransition(to size: CGSize, with coordinator: UIViewControllerTransitionCoordinator) {
        rotationAnchor = anchor()
        super.viewWillTransition(to: size, with: coordinator)
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        let width = collectionView.bounds.width
        guard width > 0 else { return }
        if lastWidth != width {
            lastWidth = width
            collectionViewLayout.invalidateLayout()
            if let rotationAnchor {
                self.rotationAnchor = nil
                restore(rotationAnchor)
            }
        }
        if let index = initialPosition {
            initialPosition = nil
            move(to: index)
        }
    }

    private func move(to index: Int) {
        guard input.source.paths.indices.contains(index) else { return }
        adjusting = true
        collectionView.layoutIfNeeded()
        collectionView.scrollToItem(at: IndexPath(item: index, section: 0), at: .top, animated: false)
        lastReported = index
        adjusting = false
        setPrefetch(around: index)
    }

    override func collectionView(_ collectionView: UICollectionView, numberOfItemsInSection section: Int) -> Int {
        input.source.paths.count
    }

    override func collectionView(_ collectionView: UICollectionView, cellForItemAt path: IndexPath) -> UICollectionViewCell {
        let cell = collectionView.dequeueReusableCell(withReuseIdentifier: "page", for: path) as! WebtoonCell
        let source = input.source
        let chapter = input.chapterID
        cell.load(source: source, index: path.item) { [weak self] frame in
            guard let self, self.input.chapterID == chapter else { return }
            self.updateHeight(frame.size.height / max(1, frame.size.width), at: path.item)
            self.loadedPages.insert(path.item)
            self.input.onImage(path.item, chapter)
            if self.collectionView.indexPathsForVisibleItems.contains(path), self.lastReported == path.item {
                self.input.onPage(path.item)
            }
        } status: { [weak self] info, pending in
            guard let self, self.input.chapterID == chapter,
                  self.input.source.route == source.route, self.input.source.mode == source.mode else { return }
            self.input.onStatus(path.item, chapter, info, pending)
        }
        return cell
    }

    override func collectionView(_ collectionView: UICollectionView, viewForSupplementaryElementOfKind kind: String,
                                 at indexPath: IndexPath) -> UICollectionReusableView {
        let footer = collectionView.dequeueReusableSupplementaryView(ofKind: kind, withReuseIdentifier: "next", for: indexPath) as! NextChapterFooter
        footer.action = { [weak self] in self?.input.onNext() }
        return footer
    }

    func collectionView(_ collectionView: UICollectionView, prefetchItemsAt paths: [IndexPath]) {
        guard let index = lastReported else { return }
        let bounds = (index - 1)...(index + 6)
        addPrefetch(paths.map(\.item).filter { bounds.contains($0) })
    }

    func collectionView(_ collectionView: UICollectionView, cancelPrefetchingForItemsAt indexPaths: [IndexPath]) {
        guard let index = lastReported else { return }
        let bounds = (index - 1)...(index + 6)
        for path in indexPaths where !bounds.contains(path.item) {
            preload.removeValue(forKey: path.item)?.cancel()
            enhancements.removeValue(forKey: path.item)?.cancel()
        }
    }

    override func collectionView(_ collectionView: UICollectionView, didEndDisplaying cell: UICollectionViewCell, forItemAt indexPath: IndexPath) {
        (cell as? WebtoonCell)?.cancelLoad()
    }

    private func addPrefetch(_ indexes: [Int]) {
        let missing = indexes.filter { preload[$0] == nil && enhancements[$0] == nil }
        preload.merge(input.source.prefetch(missing, enhance: [])) { old, _ in old }
    }

    private func setPrefetch(around index: Int) {
        let upcoming = Array((index + 1)...(index + 5))
        let bounds = (index - 1)...(index + 6)
        for page in Array(preload.keys) where !bounds.contains(page) { preload.removeValue(forKey: page)?.cancel() }
        for page in Array(enhancements.keys) where !upcoming.prefix(4).contains(page) {
            enhancements.removeValue(forKey: page)?.cancel()
        }
        if input.source.mode == .localMetal {
            let missing = upcoming.prefix(4).filter { enhancements[$0] == nil }
            enhancements.merge(input.source.prefetch(missing)) { old, _ in old }
        }
        addPrefetch(upcoming)
    }

    private func clearPrefetch() {
        preload.values.forEach { $0.cancel() }
        enhancements.values.forEach { $0.cancel() }
        preload.removeAll()
        enhancements.removeAll()
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        clearPrefetch()
        imagePipeline.setReaderScrolling(false, owner: scrollOwner)
    }

    deinit {
        preload.values.forEach { $0.cancel() }
        enhancements.values.forEach { $0.cancel() }
        imagePipeline.setReaderScrolling(false, owner: scrollOwner)
    }

    private func updateHeight(_ ratio: CGFloat, at index: Int) {
        guard ratio.isFinite, ratio > 0 else { return }
        if ratios.isEmpty && pendingRatios.isEmpty && pendingDefaultRatio == nil {
            pendingDefaultRatio = ratio
        }
        if abs(ratio - (ratios[index] ?? defaultRatio)) < 0.01 {
            ratios[index] = ratio
            pendingRatios[index] = nil
            if let pendingDefaultRatio, abs(pendingDefaultRatio - defaultRatio) < 0.01 {
                defaultRatio = pendingDefaultRatio
                self.pendingDefaultRatio = nil
            }
            return
        }
        pendingRatios[index] = ratio
        guard !applyingRatios else { return }
        applyingRatios = true
        DispatchQueue.main.async { [weak self] in self?.applyHeights() }
    }

    private func applyHeights() {
        applyingRatios = false
        guard !collectionView.isDragging, !collectionView.isDecelerating else { return }
        guard !pendingRatios.isEmpty || pendingDefaultRatio != nil else { return }
        let previous = anchor()
        let changes = pendingRatios
        pendingRatios.removeAll(keepingCapacity: true)
        let newDefault = pendingDefaultRatio
        if let newDefault {
            defaultRatio = newDefault
            pendingDefaultRatio = nil
        }
        for (index, ratio) in changes {
            ratios[index] = ratio
        }
        if let previous, newDefault != nil || changes.keys.contains(where: { $0 < previous.0 }) {
            adjusting = true
            UIView.performWithoutAnimation {
                collectionViewLayout.invalidateLayout()
                restore(previous)
            }
            adjusting = false
            scrollViewDidScroll(collectionView)
        } else {
            UIView.performWithoutAnimation { collectionViewLayout.invalidateLayout() }
        }
    }

    override func scrollViewWillBeginDragging(_ scrollView: UIScrollView) {
        imagePipeline.setReaderScrolling(true, owner: scrollOwner)
    }

    override func scrollViewDidEndDragging(_ scrollView: UIScrollView, willDecelerate decelerate: Bool) {
        if !decelerate { finishedScrolling() }
    }

    override func scrollViewDidEndDecelerating(_ scrollView: UIScrollView) {
        finishedScrolling()
    }

    private func finishedScrolling() {
        applyHeights()
        if let lastReported { setPrefetch(around: lastReported) }
        imagePipeline.setReaderScrolling(false, owner: scrollOwner)
    }

    private func anchor() -> (Int, CGFloat)? {
        let y = collectionView.contentOffset.y
        let frames = collectionView.indexPathsForVisibleItems.compactMap { collectionViewLayout.layoutAttributesForItem(at: $0) }
        guard let first = frames.sorted(by: { $0.frame.minY < $1.frame.minY }).first(where: { $0.frame.maxY > y }) else { return nil }
        return (first.indexPath.item, max(0, (y - first.frame.minY) / max(1, first.frame.height)))
    }

    private func restore(_ anchor: (Int, CGFloat)) {
        collectionView.layoutIfNeeded()
        guard let frame = collectionViewLayout.layoutAttributesForItem(at: IndexPath(item: anchor.0, section: 0))?.frame else { return }
        let last = max(0, collectionView.contentSize.height - collectionView.bounds.height)
        collectionView.contentOffset.y = min(last, max(0, frame.minY + anchor.1 * frame.height))
    }

    override func scrollViewDidScroll(_ scrollView: UIScrollView) {
        guard !adjusting, initialPosition == nil else { return }
        let center = collectionView.contentOffset.y + collectionView.bounds.height / 2
        let last = input.source.paths.count - 1
        let atEnd = collectionView.contentOffset.y + collectionView.bounds.height >= collectionView.contentSize.height - 24
        let candidate: Int?
        if atEnd && loadedPages.contains(last) {
            candidate = last
        } else {
            if let lastReported,
               let frame = collectionViewLayout.layoutAttributesForItem(at: IndexPath(item: lastReported, section: 0))?.frame,
               center >= frame.minY && center < frame.maxY { return }
            let visible = collectionView.indexPathsForVisibleItems
            candidate = visible.filter { (collectionViewLayout.layoutAttributesForItem(at: $0)?.frame.maxY ?? 0) > center }
                .map(\.item).min() ?? visible.map(\.item).max()
        }
        guard let index = candidate,
              loadedPages.contains(index), index != lastReported else { return }
        lastReported = index
        setPrefetch(around: index)
        input.onPage(index)
    }

    @objc private func tap(_ gesture: UITapGestureRecognizer) { input.onToggle() }

    @objc private func doubleTap(_ gesture: UITapGestureRecognizer) {
        setZoom(zoom > 1.01 ? 1 : 2.2, around: gesture.location(in: collectionView))
    }

    @objc private func pinch(_ gesture: UIPinchGestureRecognizer) {
        if gesture.state == .began { initialZoom = zoom }
        if gesture.state == .changed { setZoom(initialZoom * gesture.scale, around: gesture.location(in: collectionView)) }
    }

    private func setZoom(_ value: CGFloat, around anchor: CGPoint) {
        let next = min(3, max(1, value))
        let scale = next / zoom
        guard abs(scale - 1) > 0.01 else { return }
        let offset = collectionView.contentOffset
        zoom = next
        (collectionViewLayout as? WebtoonLayout)?.zoom = zoom
        adjusting = true
        UIView.performWithoutAnimation {
            collectionViewLayout.invalidateLayout()
            collectionView.layoutIfNeeded()
            let dx = max(0, collectionView.contentSize.width - collectionView.bounds.width)
            let dy = max(0, collectionView.contentSize.height - collectionView.bounds.height)
            collectionView.contentOffset = CGPoint(x: min(dx, max(0, offset.x + anchor.x * (scale - 1))),
                                                   y: min(dy, max(0, offset.y + anchor.y * (scale - 1))))
        }
        adjusting = false
    }
}

private final class WebtoonLayout: UICollectionViewLayout {
    var zoom: CGFloat = 1
    var sizing: ((Int?, CGFloat) -> CGFloat)?
    private var pages: [UICollectionViewLayoutAttributes] = []
    private var footer: UICollectionViewLayoutAttributes?
    private var size: CGSize = .zero

    override func prepare() {
        super.prepare()
        guard let collectionView, let sizing else { return }
        let width = max(1, collectionView.bounds.width * zoom)
        var y: CGFloat = 0
        pages = (0..<collectionView.numberOfItems(inSection: 0)).map { index in
            let item = UICollectionViewLayoutAttributes(forCellWith: IndexPath(item: index, section: 0))
            let height = sizing(index, width)
            item.frame = CGRect(x: 0, y: y, width: width, height: height)
            y += height
            return item
        }
        let height = sizing(nil, width)
        footer = height > 0 ? UICollectionViewLayoutAttributes(
            forSupplementaryViewOfKind: UICollectionView.elementKindSectionFooter, with: IndexPath(item: 0, section: 0)
        ) : nil
        footer?.frame = CGRect(x: 0, y: y, width: width, height: height)
        size = CGSize(width: width, height: y + height)
    }

    override var collectionViewContentSize: CGSize { size }

    override func layoutAttributesForItem(at indexPath: IndexPath) -> UICollectionViewLayoutAttributes? {
        pages.indices.contains(indexPath.item) ? pages[indexPath.item] : nil
    }

    override func layoutAttributesForSupplementaryView(ofKind elementKind: String, at indexPath: IndexPath) -> UICollectionViewLayoutAttributes? {
        footer
    }

    override func layoutAttributesForElements(in rect: CGRect) -> [UICollectionViewLayoutAttributes]? {
        var low = 0
        var high = pages.count
        while low < high {
            let middle = (low + high) / 2
            if pages[middle].frame.maxY < rect.minY { low = middle + 1 }
            else { high = middle }
        }
        var visible: [UICollectionViewLayoutAttributes] = []
        while low < pages.count, pages[low].frame.minY <= rect.maxY {
            visible.append(pages[low])
            low += 1
        }
        if let footer, footer.frame.intersects(rect) { visible.append(footer) }
        return visible
    }
}

private final class WebtoonCell: UICollectionViewCell {
    private var tiles: [UIImageView] = []
    private let caption = UILabel()
    private let retry = UIButton(type: .system)
    private var reload: (() -> Void)?
    private var task: Task<Void, Never>?

    override init(frame: CGRect) {
        super.init(frame: frame)
        isOpaque = true
        backgroundColor = .black
        contentView.isOpaque = true
        contentView.backgroundColor = .black
        caption.textColor = .lightGray
        caption.textAlignment = .center
        caption.numberOfLines = 0
        retry.setTitle("点击重试", for: .normal)
        retry.addAction(UIAction { [weak self] _ in self?.reload?() }, for: .touchUpInside)
        let status = UIStackView(arrangedSubviews: [caption, retry])
        status.axis = .vertical
        status.spacing = 8
        status.translatesAutoresizingMaskIntoConstraints = false
        contentView.addSubview(status)
        NSLayoutConstraint.activate([status.centerXAnchor.constraint(equalTo: contentView.centerXAnchor),
                                     status.centerYAnchor.constraint(equalTo: contentView.centerYAnchor),
                                     status.widthAnchor.constraint(lessThanOrEqualTo: contentView.widthAnchor, multiplier: 0.8)])
    }
    required init?(coder: NSCoder) { fatalError("init(coder:) is unavailable") }

    override func prepareForReuse() {
        super.prepareForReuse()
        cancelLoad()
        reload = nil
    }

    func cancelLoad() {
        task?.cancel()
        task = nil
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let total = tiles.reduce(CGFloat.zero) { $0 + ($1.image?.size.height ?? 0) }
        var offset: CGFloat = 0
        for tile in tiles {
            let height = contentView.bounds.height * (tile.image?.size.height ?? 0) / max(total, 1)
            tile.frame = CGRect(x: 0, y: offset, width: contentView.bounds.width, height: height)
            offset += height
        }
    }

    func load(source: ReaderImages, index: Int, complete: @escaping (ImagePipeline.Frame) -> Void,
              status: @escaping (EnhanceInfo, Bool) -> Void) {
        cancelLoad()
        reload = { [weak self] in self?.load(source: source, index: index, complete: complete, status: status) }
        retry.isHidden = true
        let cached = source.memory(index)
        if let cached {
            display(cached)
            status(cached.enhanceInfo, source.shouldEnhance(cached))
            complete(cached)
            guard source.shouldEnhance(cached) else { return }
        } else {
            if tiles.count == 1 {
                tiles[0].image = nil
                tiles[0].isHidden = true
            } else {
                tiles.forEach { $0.removeFromSuperview() }
                tiles.removeAll()
            }
            caption.text = "第 \(index + 1) 页 · 加载中…"
        }
        task = Task { [weak self] in
            do {
                let frame: ImagePipeline.Frame
                if let cached { frame = cached }
                else { frame = try await source.load(index) }
                guard !Task.isCancelled, self != nil else { return }
                if cached == nil {
                    self?.display(frame)
                    status(frame.enhanceInfo, source.shouldEnhance(frame))
                    complete(frame)
                }
                if source.shouldEnhance(frame) {
                    let result = await source.enhance(frame, index: index) ?? frame
                    guard !Task.isCancelled else { return }
                    if result.isEnhanced { self?.display(result) }
                    status(result.enhanceInfo, false)
                }
            } catch {
                guard !Task.isCancelled, let self else { return }
                self.caption.text = "第 \(index + 1) 页\n\(error.localizedDescription)"
                self.retry.isHidden = false
            }
        }
    }

    private func display(_ frame: ImagePipeline.Frame) {
        caption.text = nil
        if tiles.count == frame.images.count {
            for (tile, image) in zip(tiles, frame.images) {
                tile.image = image
                tile.isHidden = false
            }
        } else {
            tiles.forEach { $0.removeFromSuperview() }
            tiles = frame.images.map { image in
                let view = UIImageView(image: image)
                view.isOpaque = true
                view.backgroundColor = .black
                view.contentMode = .scaleToFill
                contentView.addSubview(view)
                return view
            }
        }
        setNeedsLayout()
    }
}

private final class NextChapterFooter: UICollectionReusableView {
    var action: (() -> Void)?
    override init(frame: CGRect) {
        super.init(frame: frame)
        let button = UIButton(type: .system)
        button.setTitle("下一话", for: .normal)
        button.addAction(UIAction { [weak self] _ in self?.action?() }, for: .touchUpInside)
        button.translatesAutoresizingMaskIntoConstraints = false
        addSubview(button)
        NSLayoutConstraint.activate([button.centerXAnchor.constraint(equalTo: centerXAnchor),
                                     button.centerYAnchor.constraint(equalTo: centerYAnchor)])
    }
    required init?(coder: NSCoder) { fatalError("init(coder:) is unavailable") }
}
