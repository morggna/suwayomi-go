import Metal
import CoreVideo
import VideoToolbox
import UIKit
#if canImport(MetalFX)
import MetalFX
#endif

actor MetalUpscaler {
    private final class ScrollGate: @unchecked Sendable {
        private let lock = NSLock()
        private var owners: Set<UUID> = []

        var active: Bool { lock.withLock { !owners.isEmpty } }

        func set(_ active: Bool, owner: UUID) {
            lock.withLock {
                if active { owners.insert(owner) }
                else { owners.remove(owner) }
            }
        }

        func submit(_ command: MTLCommandBuffer) -> Bool {
            lock.withLock {
                guard owners.isEmpty else { return false }
                command.commit()
                return true
            }
        }
    }

    private enum RenderResult { case frame(ImagePipeline.Frame?), deferred }

    private struct Output: @unchecked Sendable {
        let texture: MTLTexture
        let pixelBuffer: CVPixelBuffer?
    }

    private struct Renderer {
        private static let io = DispatchQueue(label: "com.example.suwayomigo.metal-io", qos: .userInitiated)
        let device: MTLDevice
        let queue: MTLCommandQueue
        let resize: MTLComputePipelineState
        let sharpen: MTLComputePipelineState

        init?() {
            guard let device = MTLCreateSystemDefaultDevice(), let queue = device.makeCommandQueue(),
                  let library = try? device.makeLibrary(source: MetalUpscaler.shader, options: nil),
                  let scale = library.makeFunction(name: "scaleInk"),
                  let crisp = library.makeFunction(name: "sharpenInk"),
                  let resize = try? device.makeComputePipelineState(function: scale),
                  let sharpen = try? device.makeComputePipelineState(function: crisp) else { return nil }
            self.device = device
            self.queue = queue
            self.resize = resize
            self.sharpen = sharpen
        }

        func output(_ width: Int, _ height: Int) -> Output? {
            let attributes: [String: Any] = [kCVPixelBufferIOSurfacePropertiesKey as String: [:] as [String: Any],
                                             kCVPixelBufferMetalCompatibilityKey as String: true]
            var buffer: CVPixelBuffer?
            if CVPixelBufferCreate(kCFAllocatorDefault, width, height, kCVPixelFormatType_32BGRA,
                                   attributes as CFDictionary, &buffer) == kCVReturnSuccess,
               let buffer, CVPixelBufferGetBytesPerRow(buffer) * height <= 24 * 1024 * 1024,
               let surface = CVPixelBufferGetIOSurface(buffer)?.takeUnretainedValue() {
                let descriptor = MTLTextureDescriptor.texture2DDescriptor(pixelFormat: .bgra8Unorm, width: width, height: height, mipmapped: false)
                descriptor.usage = .shaderWrite
                descriptor.storageMode = .shared
                if let texture = device.makeTexture(descriptor: descriptor, iosurface: surface, plane: 0) {
                    return Output(texture: texture, pixelBuffer: buffer)
                }
            }
            return texture(width, height, usage: .shaderWrite, storage: .shared).map { Output(texture: $0, pixelBuffer: nil) }
        }

        func texture(_ width: Int, _ height: Int, usage: MTLTextureUsage, storage: MTLStorageMode) -> MTLTexture? {
            let descriptor = MTLTextureDescriptor.texture2DDescriptor(pixelFormat: .bgra8Unorm, width: width, height: height, mipmapped: false)
            descriptor.usage = usage
            descriptor.storageMode = storage
            return device.makeTexture(descriptor: descriptor)
        }

        func encode(_ pipeline: MTLComputePipelineState, from input: MTLTexture, to output: MTLTexture,
                    on command: MTLCommandBuffer) -> Bool {
            guard let encoder = command.makeComputeCommandEncoder() else { return false }
            encoder.setComputePipelineState(pipeline)
            encoder.setTexture(input, index: 0)
            encoder.setTexture(output, index: 1)
            let width = pipeline.threadExecutionWidth
            let height = min(8, pipeline.maxTotalThreadsPerThreadgroup / width)
            let groups = MTLSize(width: (output.width + width - 1) / width,
                                 height: (output.height + height - 1) / height, depth: 1)
            encoder.dispatchThreadgroups(groups, threadsPerThreadgroup: MTLSize(width: width, height: height, depth: 1))
            encoder.endEncoding()
            return true
        }

        func render(_ image: CGImage, size: CGSize, submit: (MTLCommandBuffer) -> Bool) async -> RenderResult {
            let started = CFAbsoluteTimeGetCurrent()
            let width = image.width, height = image.height
            guard width > 0, height > 0, width <= 1800, height <= 4096, width * height <= 6_000_000 else { return .frame(nil) }
            let maxOutputWidth = 1600, maxOutputHeight = 2560
            let targetScale = min(2.0, Double(maxOutputWidth) / Double(width), Double(maxOutputHeight) / Double(height))
            let scale = targetScale >= 1.15 ? targetScale : 1
            let outWidth = Int(Double(width) * scale), outHeight = Int(Double(height) * scale)
            let stride = (outWidth * 4 + 63) & ~63
            guard stride * outHeight <= 24 * 1024 * 1024 else { return .frame(nil) }
            let colorSpace = CGColorSpaceCreateDeviceRGB()
            let bitmap = CGBitmapInfo.byteOrder32Little.rawValue | CGImageAlphaInfo.noneSkipFirst.rawValue
            guard let result = output(outWidth, outHeight), let command = queue.makeCommandBuffer() else { return .frame(nil) }
            var inputUsage: MTLTextureUsage = .shaderRead
            #if canImport(MetalFX)
            var retainedScaler: MTLFXSpatialScaler?
            defer { withExtendedLifetime(retainedScaler) {} }
            if scale > 1, MTLFXSpatialScalerDescriptor.supportsDevice(device) {
                let descriptor = MTLFXSpatialScalerDescriptor()
                descriptor.inputWidth = width
                descriptor.inputHeight = height
                descriptor.outputWidth = outWidth
                descriptor.outputHeight = outHeight
                descriptor.colorTextureFormat = .bgra8Unorm
                descriptor.outputTextureFormat = .bgra8Unorm
                descriptor.colorProcessingMode = .perceptual
                if let scaler = descriptor.makeSpatialScaler(device: device) {
                    inputUsage.formUnion(scaler.colorTextureUsage)
                    retainedScaler = scaler
                }
            }
            #endif
            guard let input = texture(width, height, usage: inputUsage, storage: .shared) else { return .frame(nil) }
            let uploaded = await onIO {
                guard let context = CGContext(data: nil, width: width, height: height, bitsPerComponent: 8,
                                              bytesPerRow: 0, space: colorSpace,
                                              bitmapInfo: CGBitmapInfo.byteOrder32Little.rawValue | CGImageAlphaInfo.premultipliedFirst.rawValue),
                      let bytes = context.data else { return false }
                let rect = CGRect(x: 0, y: 0, width: width, height: height)
                context.setFillColor(gray: 1, alpha: 1)
                context.fill(rect)
                context.draw(image, in: rect)
                input.replace(region: MTLRegionMake2D(0, 0, width, height), mipmapLevel: 0, withBytes: bytes, bytesPerRow: context.bytesPerRow)
                return true
            }
            guard uploaded, !Task.isCancelled else { return .frame(nil) }

            var scaled = input
            var usedMetalFX = false
            if scale > 1 {
                var usage: MTLTextureUsage = [.shaderRead, .shaderWrite]
                #if canImport(MetalFX)
                if let retainedScaler { usage.formUnion(retainedScaler.outputTextureUsage) }
                #endif
                guard let intermediate = texture(outWidth, outHeight, usage: usage, storage: .private) else { return .frame(nil) }
                #if canImport(MetalFX)
                if let scaler = retainedScaler {
                    scaler.colorTexture = input
                    scaler.outputTexture = intermediate
                    scaler.inputContentWidth = width
                    scaler.inputContentHeight = height
                    scaler.encode(commandBuffer: command)
                    usedMetalFX = true
                }
                #endif
                if !usedMetalFX && !encode(resize, from: input, to: intermediate, on: command) { return .frame(nil) }
                scaled = intermediate
            }
            guard encode(sharpen, from: scaled, to: result.texture, on: command), !Task.isCancelled else { return .frame(nil) }
            let submitted = await withCheckedContinuation { (completion: CheckedContinuation<Bool, Never>) in
                command.addCompletedHandler { _ in completion.resume(returning: true) }
                if !submit(command) { completion.resume(returning: false) }
            }
            guard submitted else { return .deferred }
            guard command.status == .completed, !Task.isCancelled else { return .frame(nil) }

            let usedSpatialScaler = usedMetalFX
            let frame = await onIO { () -> ImagePipeline.Frame? in
                func enhancedFrame(_ image: UIImage, backing: AnyObject? = nil) -> ImagePipeline.Frame {
                    let ms = max(1, Int(((CFAbsoluteTimeGetCurrent() - started) * 1000).rounded()))
                    let info: EnhanceInfo
                    if scale == 1 {
                        info = .metalSharpen(width: outWidth, height: outHeight, ms: ms)
                    } else if usedSpatialScaler {
                        info = .metalFX(inWidth: width, inHeight: height, outWidth: outWidth, outHeight: outHeight, ms: ms)
                    } else {
                        info = .metalFallback(inWidth: width, inHeight: height, outWidth: outWidth, outHeight: outHeight, ms: ms)
                    }
                    return ImagePipeline.Frame(images: [image], size: size, enhanceInfo: info, backing: backing)
                }
                if let buffer = result.pixelBuffer {
                    var image: CGImage?
                    if VTCreateCGImageFromCVPixelBuffer(buffer, options: nil, imageOut: &image) == noErr, let image {
                        return enhancedFrame(UIImage(cgImage: image), backing: buffer)
                    }
                }
                var bytes = Data(count: stride * outHeight)
                bytes.withUnsafeMutableBytes { (buffer: UnsafeMutableRawBufferPointer) in
                    if let address = buffer.baseAddress {
                        result.texture.getBytes(address, bytesPerRow: stride, from: MTLRegionMake2D(0, 0, outWidth, outHeight), mipmapLevel: 0)
                    }
                }
                guard let provider = CGDataProvider(data: bytes as CFData),
                      let output = CGImage(width: outWidth, height: outHeight, bitsPerComponent: 8, bitsPerPixel: 32,
                                           bytesPerRow: stride, space: colorSpace, bitmapInfo: CGBitmapInfo(rawValue: bitmap),
                                           provider: provider, decode: nil, shouldInterpolate: true, intent: .defaultIntent) else { return nil }
                let prepared = UIImage(cgImage: output, scale: 1, orientation: .up)
                return enhancedFrame(prepared.preparingForDisplay() ?? prepared)
            }
            return .frame(frame)
        }

        private func onIO<T: Sendable>(_ work: @escaping @Sendable () -> T) async -> T {
            await withCheckedContinuation { continuation in
                Self.io.async {
                    continuation.resume(returning: autoreleasepool(invoking: work))
                }
            }
        }
    }

    // One command buffer at a time, including readback and transient textures.
    private lazy var renderer = Renderer()
    private nonisolated let scrolling = ScrollGate()
    private var rendering = false
    private var waiting: [(id: UUID, prefetch: Bool, continuation: CheckedContinuation<Bool, Never>)] = []

    nonisolated func setScrolling(_ active: Bool, owner: UUID) {
        scrolling.set(active, owner: owner)
        if !active { Task { await schedule() } }
    }

    private func schedule() {
        guard !rendering else { return }
        let next = waiting.firstIndex { !$0.prefetch } ?? (scrolling.active ? nil : waiting.indices.first)
        guard let next else { return }
        rendering = true
        waiting.remove(at: next).continuation.resume(returning: true)
    }

    private func cancelWait(_ id: UUID) {
        if let index = waiting.firstIndex(where: { $0.id == id }) {
            waiting.remove(at: index).continuation.resume(returning: false)
        }
    }

    private func acquire(prefetch: Bool) async -> Bool {
        let id = UUID()
        return await withTaskCancellationHandler {
            await withCheckedContinuation { continuation in
                guard !Task.isCancelled else { continuation.resume(returning: false); return }
                waiting.append((id, prefetch, continuation))
                schedule()
            }
        } onCancel: { Task { await self.cancelWait(id) } }
    }

    func upscale(_ original: ImagePipeline.Frame, prefetch: Bool,
                 cached: @Sendable () -> ImagePipeline.Frame?,
                 store: @Sendable (ImagePipeline.Frame) -> Void) async -> ImagePipeline.Frame {
        guard !Task.isCancelled, original.metalEligible, original.images.count == 1,
              let image = original.image.cgImage else { return original }
        while await acquire(prefetch: prefetch) {
            defer { rendering = false; schedule() }
            guard !Task.isCancelled else { return original }
            if let frame = cached() { return frame }
            guard let renderer else { return original }
            let result = await renderer.render(image, size: original.size) { command in
                if prefetch { return scrolling.submit(command) }
                command.commit()
                return true
            }
            if case .frame(let frame) = result {
                guard let frame, !Task.isCancelled else { return original }
                store(frame)
                return frame
            }
        }
        return original
    }

    private static let shader = """
    #include <metal_stdlib>
    using namespace metal;

    float4 pixel(texture2d<float, access::read> image, int2 p) {
        return image.read(uint2(clamp(p, int2(0), int2(image.get_width()-1, image.get_height()-1))));
    }

    float4 cubic(float t) {
        float t2 = t*t, t3 = t2*t;
        return float4(-0.5*t+t2-0.5*t3, 1.0-2.5*t2+1.5*t3, 0.5*t+2.0*t2-1.5*t3, -0.5*t2+0.5*t3);
    }

    kernel void scaleInk(texture2d<float, access::read> src [[texture(0)]],
                         texture2d<float, access::write> dst [[texture(1)]], uint2 p [[thread_position_in_grid]]) {
        if (p.x >= dst.get_width() || p.y >= dst.get_height()) return;
        float2 coord = (float2(p)+0.5) * float2(src.get_width(),src.get_height()) / float2(dst.get_width(),dst.get_height()) - 0.5;
        int2 base = int2(floor(coord));
        float2 fraction = fract(coord);
        float4 wx = cubic(fraction.x), wy = cubic(fraction.y);
        float4 color = 0;
        for (int y = 0; y < 4; ++y)
            for (int x = 0; x < 4; ++x)
                color += pixel(src, base + int2(x-1,y-1)) * wx[x] * wy[y];
        float4 a = pixel(src,base), b = pixel(src,base+int2(1,0));
        float4 c = pixel(src,base+int2(0,1)), d = pixel(src,base+int2(1,1));
        color = clamp(color, min(min(a,b),min(c,d)), max(max(a,b),max(c,d)));
        dst.write(float4(min(color.rgb, color.a), color.a), p);
    }

    kernel void sharpenInk(texture2d<float, access::read> src [[texture(0)]],
                           texture2d<float, access::write> dst [[texture(1)]], uint2 p [[thread_position_in_grid]]) {
        if (p.x >= dst.get_width() || p.y >= dst.get_height()) return;
        float4 center = src.read(p);
        float3 n = pixel(src,int2(p)+int2(0,-1)).rgb, s = pixel(src,int2(p)+int2(0,1)).rgb;
        float3 w = pixel(src,int2(p)+int2(-1,0)).rgb, e = pixel(src,int2(p)+int2(1,0)).rgb;
        float3 low = min(center.rgb,min(min(n,s),min(w,e)));
        float3 high = max(center.rgb,max(max(n,s),max(w,e)));
        float3 detail = center.rgb - (n+s+w+e)*0.25;
        float noise = 1.0 - smoothstep(0.01, 0.07, max(max(abs(detail.r), abs(detail.g)), abs(detail.b)));
        float3 gain = (0.55 * (1.0 - 0.65 * (high-low))) * (1.0-noise) - 0.18 * noise;
        dst.write(float4(clamp(center.rgb + detail * gain, low, high), 1.0), p);
    }
    """
}
