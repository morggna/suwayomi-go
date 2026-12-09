import SwiftUI
import UIKit

struct PagedReaderView: UIViewControllerRepresentable {
    let source: ReaderImages
    let chapterID: Int
    let index: Int
    let jumpID: UUID
    let rtl: Bool
    let onPage: (Int) -> Void
    let onImage: (Int, Int) -> Void
    let onStatus: (Int, Int, EnhanceInfo, Bool) -> Void
    let onToggle: () -> Void
    let onBoundary: (Int) -> Void

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    func makeUIViewController(context: Context) -> UIPageViewController {
        let controller = UIPageViewController(transitionStyle: .scroll, navigationOrientation: .horizontal)
        controller.view.backgroundColor = .black
        controller.dataSource = context.coordinator
        controller.delegate = context.coordinator
        context.coordinator.controller = controller
        context.coordinator.show(index, animated: false)
        return controller
    }

    func updateUIViewController(_ controller: UIPageViewController, context: Context) {
        let previous = context.coordinator.input
        context.coordinator.input = self
        let reset = previous.chapterID != chapterID || previous.source.paths != source.paths
        let jump = previous.jumpID != jumpID
        if reset || jump || previous.rtl != rtl || previous.source.route != source.route || previous.source.mode != source.mode {
            let current = (controller.viewControllers?.first as? ZoomPageController)?.index
            context.coordinator.show(reset || jump ? index : current ?? index, animated: false, report: jump)
        }
    }

    @MainActor
    final class Coordinator: NSObject, UIPageViewControllerDataSource, UIPageViewControllerDelegate {
        var input: PagedReaderView
        weak var controller: UIPageViewController?
        private var turning = false
        private var transition = UUID()
        private var pending: (index: Int, report: Bool)?
        private var preload: [Int: Task<Void, Never>] = [:]

        init(_ input: PagedReaderView) { self.input = input }

        private func page(_ index: Int) -> ZoomPageController? {
            guard input.source.paths.indices.contains(index) else { return nil }
            let chapter = input.chapterID
            let source = input.source
            return ZoomPageController(index: index, source: input.source, onReady: { [weak self] in
                self?.input.onImage(index, chapter)
            }, onStatus: { [weak self] info, pending in
                guard let self, self.input.chapterID == chapter,
                      self.input.source.route == source.route, self.input.source.mode == source.mode else { return }
                self.input.onStatus(index, chapter, info, pending)
            }) { [weak self] region in
                guard let self, !self.turning, self.input.chapterID == chapter,
                      (self.controller?.viewControllers?.first as? ZoomPageController)?.index == index else { return }
                if region == 0 { self.input.onToggle(); return }
                let delta = self.input.rtl ? -region : region
                let next = index + delta
                if self.input.source.paths.indices.contains(next) {
                    self.show(next, animated: true, report: true)
                } else { self.input.onBoundary(delta) }
            }
        }

        func show(_ index: Int, animated: Bool, report: Bool = false) {
            if turning { pending = (index, report); return }
            guard let next = page(index), let controller else { return }
            let current = (controller.viewControllers?.first as? ZoomPageController)?.index ?? index
            let forward = input.rtl ? index < current : index > current
            let id = UUID()
            transition = id
            turning = animated
            controller.setViewControllers([next], direction: forward ? .forward : .reverse, animated: animated) { [weak self] finished in
                DispatchQueue.main.async {
                    guard let self, self.transition == id else { return }
                    self.turning = false
                    if let pending = self.pending {
                        self.pending = nil
                        self.show(pending.index, animated: false, report: pending.report)
                    } else if finished, report, self.controller?.viewControllers?.first === next { self.input.onPage(index) }
                }
            }
            prefetch(around: index)
        }

        private func prefetch(around index: Int) {
            preload.values.forEach { $0.cancel() }
            preload = input.source.prefetch([index + 1, index + 2, index - 1, index - 2])
        }

        deinit { preload.values.forEach { $0.cancel() } }

        func pageViewController(_ pageViewController: UIPageViewController, viewControllerBefore viewController: UIViewController) -> UIViewController? {
            guard let page = viewController as? ZoomPageController else { return nil }
            return self.page(page.index + (input.rtl ? 1 : -1))
        }

        func pageViewController(_ pageViewController: UIPageViewController, viewControllerAfter viewController: UIViewController) -> UIViewController? {
            guard let page = viewController as? ZoomPageController else { return nil }
            return self.page(page.index + (input.rtl ? -1 : 1))
        }

        func pageViewController(_ pageViewController: UIPageViewController, didFinishAnimating finished: Bool,
                                previousViewControllers: [UIViewController], transitionCompleted completed: Bool) {
            turning = false
            if let pending {
                self.pending = nil
                show(pending.index, animated: false, report: pending.report)
                return
            }
            guard finished, completed, let page = pageViewController.viewControllers?.first as? ZoomPageController else { return }
            prefetch(around: page.index)
            input.onPage(page.index)
        }

        func pageViewController(_ pageViewController: UIPageViewController, willTransitionTo pendingViewControllers: [UIViewController]) {
            turning = true
        }
    }
}

@MainActor
private final class ZoomPageController: UIViewController, UIScrollViewDelegate {
    let index: Int
    private let source: ReaderImages
    private let onTap: (Int) -> Void
    private let onReady: () -> Void
    private let onStatus: (EnhanceInfo, Bool) -> Void
    private let scroll = UIScrollView()
    private let imageView = UIImageView()
    private var task: Task<Void, Never>?
    private var fittedBounds: CGSize = .zero
    private let caption = UILabel()
    private let retry = UIButton(type: .system)
    private let spinner = UIActivityIndicatorView(style: .medium)

    init(index: Int, source: ReaderImages, onReady: @escaping () -> Void,
         onStatus: @escaping (EnhanceInfo, Bool) -> Void, onTap: @escaping (Int) -> Void) {
        self.index = index
        self.source = source
        self.onTap = onTap
        self.onReady = onReady
        self.onStatus = onStatus
        super.init(nibName: nil, bundle: nil)
    }

    required init?(coder: NSCoder) { fatalError("init(coder:) is unavailable") }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .black
        scroll.frame = view.bounds
        scroll.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        scroll.contentInsetAdjustmentBehavior = .never
        scroll.minimumZoomScale = 1
        scroll.maximumZoomScale = 4
        scroll.showsHorizontalScrollIndicator = false
        scroll.showsVerticalScrollIndicator = false
        scroll.delegate = self
        imageView.contentMode = .scaleAspectFit
        scroll.addSubview(imageView)
        view.addSubview(scroll)

        let tap = UITapGestureRecognizer(target: self, action: #selector(singleTap(_:)))
        let double = UITapGestureRecognizer(target: self, action: #selector(doubleTap(_:)))
        double.numberOfTapsRequired = 2
        tap.require(toFail: double)
        scroll.addGestureRecognizer(tap)
        scroll.addGestureRecognizer(double)
        caption.textColor = .lightGray
        caption.textAlignment = .center
        caption.numberOfLines = 0
        retry.setTitle("点击重试", for: .normal)
        retry.addAction(UIAction { [weak self] _ in self?.loadImage() }, for: .touchUpInside)
        let status = UIStackView(arrangedSubviews: [spinner, caption, retry])
        status.axis = .vertical
        status.spacing = 8
        status.translatesAutoresizingMaskIntoConstraints = false
        view.addSubview(status)
        NSLayoutConstraint.activate([status.centerXAnchor.constraint(equalTo: view.centerXAnchor),
                                     status.centerYAnchor.constraint(equalTo: view.centerYAnchor),
                                     status.widthAnchor.constraint(lessThanOrEqualTo: view.widthAnchor, multiplier: 0.8)])
    }

    override func viewWillAppear(_ animated: Bool) {
        super.viewWillAppear(animated)
        loadImage()
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        task?.cancel()
    }

    private func loadImage() {
        task?.cancel()
        retry.isHidden = true
        let cached = source.memory(index)
        if let cached {
            display(cached)
            guard source.shouldEnhance(cached) else { return }
        }
        else {
            caption.text = "第 \(index + 1) 页 · 加载中…"
            spinner.startAnimating()
        }
        task = Task { [weak self, source, index] in
            do {
                let frame: ImagePipeline.Frame
                if let cached { frame = cached }
                else { frame = try await source.load(index) }
                guard !Task.isCancelled else { return }
                if cached == nil { self?.display(frame) }
                if source.shouldEnhance(frame) {
                    let result = await source.enhance(frame, index: index) ?? frame
                    guard !Task.isCancelled else { return }
                    if result.isEnhanced { self?.display(result, reportReady: false) }
                    else { self?.onStatus(result.enhanceInfo, false) }
                }
            } catch {
                guard !Task.isCancelled, let self else { return }
                self.spinner.stopAnimating()
                self.caption.text = "第 \(index + 1) 页\n\(error.localizedDescription)"
                self.retry.isHidden = false
            }
        }
    }

    private func display(_ frame: ImagePipeline.Frame, reportReady: Bool = true) {
        spinner.stopAnimating()
        caption.text = nil
        imageView.image = frame.image
        onStatus(frame.enhanceInfo, reportReady && source.shouldEnhance(frame))
        if reportReady {
            fit()
            DispatchQueue.main.async { [weak self] in self?.onReady() }
        }
    }

    deinit { task?.cancel() }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        if fittedBounds != scroll.bounds.size { fit() }
    }

    private func fit() {
        fittedBounds = scroll.bounds.size
        guard let image = imageView.image, fittedBounds.width > 0, fittedBounds.height > 0 else { return }
        let previousZoom = scroll.zoomScale
        scroll.setZoomScale(1, animated: false)
        let scale = min(fittedBounds.width / image.size.width, fittedBounds.height / image.size.height)
        imageView.frame = CGRect(origin: .zero, size: CGSize(width: image.size.width * scale, height: image.size.height * scale))
        scroll.contentSize = imageView.bounds.size
        scroll.setZoomScale(previousZoom, animated: false)
        scrollViewDidZoom(scroll)
    }

    func viewForZooming(in scrollView: UIScrollView) -> UIView? { imageView }

    func scrollViewDidZoom(_ scrollView: UIScrollView) {
        let x = max(0, (scroll.bounds.width - imageView.frame.width) / 2)
        let y = max(0, (scroll.bounds.height - imageView.frame.height) / 2)
        scroll.contentInset = UIEdgeInsets(top: y, left: x, bottom: y, right: x)
    }

    @objc private func singleTap(_ gesture: UITapGestureRecognizer) {
        let x = gesture.location(in: view).x / max(1, view.bounds.width)
        if scroll.zoomScale > 1.05, x < 0.23 || x > 0.77 { return }
        onTap(x < 0.23 ? -1 : (x > 0.77 ? 1 : 0))
    }

    @objc private func doubleTap(_ gesture: UITapGestureRecognizer) {
        if scroll.zoomScale > 1.01 { scroll.setZoomScale(1, animated: true); return }
        guard imageView.image != nil else { return }
        let center = gesture.location(in: imageView)
        let width = scroll.bounds.width / 2.2
        let height = scroll.bounds.height / 2.2
        scroll.zoom(to: CGRect(x: center.x - width / 2, y: center.y - height / 2, width: width, height: height), animated: true)
    }
}
