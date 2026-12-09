FROM node:22-alpine AS frontend
WORKDIR /web
COPY web/package*.json ./
RUN npm ci
COPY web/ ./
RUN npm run build
RUN mkdir -p /licenses && find node_modules -type f \( -iname 'license*' -o -iname 'notice*' -o -iname 'copying*' \) -exec cp --parents '{}' /licenses/ \;

FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY assets ./assets
COPY cmd ./cmd
COPY internal ./internal
COPY web/embed.go ./web/embed.go
COPY --from=frontend /web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/suwayomi-go ./cmd/suwayomi-go
RUN mkdir -p /runtime/data /runtime/downloads/mangas
COPY LICENSE NOTICE /licenses/
COPY third_party/publicsuffix-LICENSE.txt /licenses/
COPY --from=frontend /licenses/ /licenses/web/
RUN cp "$(go env GOROOT)/LICENSE" /licenses/Go-LICENSE \
    && go list -deps -f '{{with .Module}}{{.Dir}}{{end}}' ./cmd/suwayomi-go | sort -u | while IFS= read -r dir; do \
    case "$dir" in /go/pkg/mod/*) find "$dir" -maxdepth 1 -type f \( -iname 'license*' -o -iname 'notice*' -o -iname 'copying*' -o -iname 'copyright*' -o -iname 'authors*' \) -exec cp --parents '{}' /licenses/ \; ;; esac; \
    done \
    && suffix_dir="$(go list -f '{{.Dir}}' golang.org/x/net/publicsuffix)" \
    && find "$suffix_dir" -type f \( -iname 'license*' -o -iname 'notice*' -o -iname 'copying*' -o -iname 'copyright*' \) -exec cp --parents '{}' /licenses/ \;

FROM debian:trixie-slim AS resident
RUN apt-get update && apt-get install -y --no-install-recommends build-essential cmake ninja-build libvulkan-dev libwebp-dev pkg-config glslang-tools git ca-certificates curl unzip
RUN git clone -q https://github.com/xinntao/Real-ESRGAN-ncnn-vulkan.git /src \
    && git -C /src checkout -q 37026f49824c5cf84062e7c6a5dd71445dcf610f \
    && git -C /src -c url.https://github.com/.insteadOf=git@github.com: submodule update --init --recursive --depth 1 -- src/ncnn
COPY resident/worker.cpp /src/src/main.cpp
COPY resident/cancel.patch /tmp/cancel.patch
RUN git -C /src apply --directory=src /tmp/cancel.patch \
    && cmake -S /src/src -B /build -G Ninja -DCMAKE_INTERPROCEDURAL_OPTIMIZATION=OFF -DUSE_SYSTEM_WEBP=ON \
    && cmake --build /build --target realesrgan-ncnn-vulkan -j 8 \
    && strip /build/realesrgan-ncnn-vulkan \
    && nm -D /build/realesrgan-ncnn-vulkan | grep -E ' U WebPDecodeRGB(@.*)?$'
RUN curl -fsSL --retry 2 https://github.com/xinntao/Real-ESRGAN/releases/download/v0.2.5.0/realesrgan-ncnn-vulkan-20220424-ubuntu.zip -o /tmp/models.zip \
    && echo 'e5aa6eb131234b87c0c51f82b89390f5e3e642b7b70f2b9bbe95b6a285a40c96  /tmp/models.zip' | sha256sum -c - \
    && unzip -q /tmp/models.zip 'models/realesr-animevideov3-x2.*' -d /opt
RUN mkdir -p /licenses && cp /src/LICENSE /licenses/Real-ESRGAN-ncnn-vulkan.txt \
    && cp /src/src/ncnn/LICENSE.txt /licenses/ncnn.txt \
    && curl -fsSL --retry 2 https://raw.githubusercontent.com/xinntao/Real-ESRGAN/v0.2.5.0/LICENSE -o /licenses/Real-ESRGAN.txt

FROM debian:trixie-slim AS vulkan
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata mesa-vulkan-drivers libvulkan1 libgomp1 libwebp7 wget \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd -g 65532 suwayomi \
    && useradd -u 65532 -g 65532 -M suwayomi \
    && install -d -o 65532 -g 65532 /data /downloads/mangas
COPY --from=build /out/suwayomi-go /usr/local/bin/suwayomi-go
COPY --from=resident /build/realesrgan-ncnn-vulkan /usr/local/bin/suwayomi-upscale-worker
COPY --from=resident /opt/models/ /usr/local/share/suwayomi-upscale/
COPY --from=build /licenses/ /usr/share/licenses/suwayomi-go/
COPY --from=resident /licenses/ /usr/share/licenses/suwayomi-go/vulkan/
USER 65532:65532
ENV SUWAYOMI_GO_BIND_ADDR=0.0.0.0 SUWAYOMI_GO_DATA_DIR=/data SUWAYOMI_GO_DOWNLOADS_DIR=/downloads/mangas SUWAYOMI_GO_UPSCALE_ENABLED=true
EXPOSE 4567
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s CMD wget -q -O /dev/null http://127.0.0.1:4567/health || exit 1
ENTRYPOINT ["/usr/local/bin/suwayomi-go"]

FROM gcr.io/distroless/static-debian12:nonroot AS lite
COPY --from=build /out/suwayomi-go /usr/local/bin/suwayomi-go
COPY --from=build /licenses/ /usr/share/licenses/suwayomi-go/
COPY --chown=65532:65532 --from=build /runtime/ /
ENV SUWAYOMI_GO_BIND_ADDR=0.0.0.0 SUWAYOMI_GO_DATA_DIR=/data SUWAYOMI_GO_DOWNLOADS_DIR=/downloads/mangas SUWAYOMI_GO_UPSCALE_ENABLED=false
EXPOSE 4567
ENTRYPOINT ["/usr/local/bin/suwayomi-go"]
