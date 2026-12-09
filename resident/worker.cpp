#include <array>
#include <cerrno>
#include <csignal>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <poll.h>
#include <string>
#include <vector>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>
#include <webp/decode.h>
#include <webp/encode.h>

#define STB_IMAGE_IMPLEMENTATION
#include "stb_image.h"
#include "realesrgan.h"

namespace {
constexpr uint32_t limit = 30u << 20;
constexpr int scale = 2;
constexpr int tile_size = 640;
constexpr int webp_method = 2;

bool transfer(int fd, uint8_t* data, size_t size, bool send) {
    while (size) {
        const ssize_t n = send ? write(fd, data, size) : read(fd, data, size);
        if (n < 0 && errno == EINTR) continue;
        if (n <= 0) return false;
        data += n;
        size -= n;
    }
    return true;
}

uint32_t length(const uint8_t* bytes) {
    return (uint32_t(bytes[0]) << 24) | (uint32_t(bytes[1]) << 16) |
           (uint32_t(bytes[2]) << 8) | uint32_t(bytes[3]);
}

void reply(int fd, uint8_t status, uint8_t* data = nullptr, uint32_t size = 0) {
    std::array<uint8_t, 5> header{status, uint8_t(size >> 24), uint8_t(size >> 16), uint8_t(size >> 8), uint8_t(size)};
    if (transfer(fd, header.data(), header.size(), true) && size) transfer(fd, data, size, true);
}

bool disconnected(int fd) {
    pollfd socket{fd, POLLRDHUP, 0};
    return poll(&socket, 1, 0) > 0 && (socket.revents & (POLLRDHUP | POLLHUP | POLLERR));
}

void encode(int fd, const ncnn::Mat& output, int quality) {
    WebPConfig config;
    WebPPicture picture;
    if (!WebPConfigInit(&config) || !WebPPictureInit(&picture)) {
        reply(fd, 2);
        return;
    }
    config.method = webp_method;
    config.quality = quality;
    config.thread_level = 1;
    WebPMemoryWriter writer;
    WebPMemoryWriterInit(&writer);
    picture.width = output.w;
    picture.height = output.h;
    picture.writer = WebPMemoryWrite;
    picture.custom_ptr = &writer;
    const auto* pixels = static_cast<const uint8_t*>(output.data);
    const bool ok = WebPPictureImportRGB(&picture, pixels, output.w * 3) && WebPEncode(&config, &picture);
    if (ok && writer.size > 0 && writer.size <= limit) reply(fd, 0, writer.mem, uint32_t(writer.size));
    else reply(fd, 2);
    WebPPictureFree(&picture);
    WebPMemoryWriterClear(&writer);
}

void request(int fd, const RealESRGAN& engine) {
    std::array<uint8_t, 7> header{};
    if (!transfer(fd, header.data(), header.size(), false)) return;
    const uint32_t size = length(header.data() + 3);
    const int quality = header[0];
    const int noise = int8_t(header[2]);
    if (size == 0 || size > limit || quality < 1 || quality > 100 || header[1] != scale || noise < -1 || noise > 3) {
        reply(fd, 1);
        return;
    }
    std::vector<uint8_t> input(size);
    if (!transfer(fd, input.data(), input.size(), false)) return;
    int width = 0, height = 0, channels = 0;
    const bool webp = WebPGetInfo(input.data(), input.size(), &width, &height);
    if (!webp && !stbi_info_from_memory(input.data(), size, &width, &height, &channels)) {
        reply(fd, 1);
        return;
    }
    if (width <= 0 || height <= 0 || int64_t(width) * height > 16000000 || width * scale > WEBP_MAX_DIMENSION || height * scale > WEBP_MAX_DIMENSION) {
        reply(fd, 1);
        return;
    }
    uint8_t* rgb = webp ? WebPDecodeRGB(input.data(), size, &width, &height)
                        : stbi_load_from_memory(input.data(), size, &width, &height, &channels, 3);
    if (!rgb) { reply(fd, 1); return; }
    ncnn::Mat image(width, height, rgb, size_t(3), 3);
    ncnn::Mat output(width * scale, height * scale, size_t(3), 3);
    const bool success = !output.empty() && engine.process(image, output, [fd] { return disconnected(fd); }) == 0;
    if (webp) WebPFree(rgb); else stbi_image_free(rgb);
    if (disconnected(fd)) return;
    if (!success) { reply(fd, 1); return; }
    encode(fd, output, quality);
}

void serve(int listener, const RealESRGAN& engine) {
    for (;;) {
        const int fd = accept(listener, nullptr, nullptr);
        if (fd < 0 && errno == EINTR) continue;
        if (fd < 0) return;
        const timeval timeout{30, 0};
        setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &timeout, sizeof(timeout));
        setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &timeout, sizeof(timeout));
        request(fd, engine);
        close(fd);
    }
}
} // namespace

int main(int argc, char** argv) {
    if (argc != 3) return 1;
    std::signal(SIGPIPE, SIG_IGN);
    const std::string model = std::string(argv[2]) + "/realesr-animevideov3-x2";
    if (access((model + ".param").c_str(), R_OK) || access((model + ".bin").c_str(), R_OK)) return 1;
    ncnn::create_gpu_instance();
    if (ncnn::get_gpu_count() < 1) return 1;
    RealESRGAN engine(0, false);
    engine.scale = scale;
    engine.tilesize = tile_size;
    engine.prepadding = 10;
    if (engine.load(model + ".param", model + ".bin") != 0) return 1;

    const int listener = socket(AF_UNIX, SOCK_STREAM, 0);
    sockaddr_un address{};
    address.sun_family = AF_UNIX;
    if (listener < 0 || std::strlen(argv[1]) >= sizeof(address.sun_path)) return 1;
    std::strcpy(address.sun_path, argv[1]);
    umask(0177);
    if (bind(listener, reinterpret_cast<sockaddr*>(&address), sizeof(address)) || listen(listener, 8)) return 1;
    serve(listener, engine);
    close(listener);
    return 0;
}
