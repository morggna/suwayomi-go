# Suwayomi Go

[简体中文](README.md) · [Project](https://github.com/morggna/suwayomi-go)

Suwayomi Go is a self-hosted manga server with a Suwayomi-compatible `/api/graphql` and `/api/v1/*` API. It embeds a dark React WebUI and runs as one Go binary with no JVM. Lean installations can idle around 17 MiB of RAM. Actual usage depends on the library and active requests.

- Ten built-in Chinese sources plus Local (`0`). Some source adapters need credentials or protocol settings supplied by the operator.
- Native document scrolling in Webtoon mode, keyboard shortcuts that leave Vimium letter bindings available, and `rel=prev` and `rel=next` chapter links.
- Optional Vulkan AnimeVideo 2× worker that starts on demand and releases its GPU resources after five idle minutes. Results also stay in a bounded disk cache.
- SwiftUI iOS reader with native Webtoon scrolling, ProMotion support, on-device MetalFX or Metal enhancement, and optional progressive server AI.

## Quick start

Install Docker with Compose v2.24 or newer, then run from the repository root.

```sh
docker compose up -d
```

Open `http://localhost:4567`. The default `lite` target binds to loopback, uses named volumes, and leaves GPU upscaling disabled. It uses `NONE` authentication for local evaluation. Copy `.env.example` to `.env` and set `SUWAYOMI_GO_AUTH_MODE=UI_LOGIN`, a username, and a strong password before exposing the service. Use HTTPS and configure any reverse proxy or CDN to bypass authenticated API and image paths. Keep `.env` and the volumes private.

When a reverse proxy terminates HTTPS, set `SUWAYOMI_GO_PUBLIC_ORIGIN` to the exact public origin, such as `https://manga.example.com`, without a trailing slash. For Intel or AMD GPUs using Mesa, set `SUWAYOMI_RENDER_GID` to the numeric group of `/dev/dri/renderD128`, adjusting the device path if needed. NVIDIA setups require the host's compatible Vulkan ICD and driver/runtime configuration.

```sh
stat -c %g /dev/dri/renderD128
docker compose -f docker-compose.yml -f docker-compose.vulkan.yml up -d
```

## Migrate from Suwayomi

Back up your data. The migration command reads the old server's GraphQL API, imports the library and progress, and matches CBZs already present in the destination downloads directory. Keep the prior service running while importing. Use HTTPS for authenticated migration and supply the old password through `MIGRATE_PASSWORD` when needed.

```sh
docker compose stop suwayomi-go
docker compose run --rm -e MIGRATE_PASSWORD suwayomi-go \
  migrate --from-url https://old-manga.example.com --username your-user
docker compose up -d
```

## Build and test

```sh
(cd web && npm ci && npm run build)
go test -race ./...
CGO_ENABLED=0 go build ./cmd/suwayomi-go
```

On macOS, install Xcode and XcodeGen, enter `ios/`, run `xcodegen generate`, and open `SuwayomiGo.xcodeproj`. The app targets iOS 17+. Choose your signing team for device builds. Enter your Server URL in the login screen and optionally configure a LAN URL for **the same server** in Manage. HTTP supports anonymous connections only. Login, token refresh, and admin operations use the primary HTTPS URL. An authenticated LAN endpoint requires its own HTTPS login. The URL and username are remembered locally, primary session tokens use Keychain, and the password is transient.

## Environment variables

| Variable | Purpose |
| --- | --- |
| `SUWAYOMI_BIND_IP`, `SUWAYOMI_HOST_PORT` | Compose host address and port, default `127.0.0.1:4567` |
| `SUWAYOMI_GO_BIND_ADDR`, `SUWAYOMI_GO_PORT` | Application listen address and port |
| `SUWAYOMI_GO_DATA_DIR`, `SUWAYOMI_GO_CACHE_DIR`, `SUWAYOMI_GO_DOWNLOADS_DIR`, `SUWAYOMI_GO_DATABASE_PATH` | Persistent storage paths |
| `SUWAYOMI_GO_AUTH_MODE`, `SUWAYOMI_GO_AUTH_USERNAME`, `SUWAYOMI_GO_AUTH_PASSWORD`, `SUWAYOMI_GO_AUTH_PASSWORD_HASH` | Login mode and credentials |
| `SUWAYOMI_GO_JWT_SECRET` | Optional session-signing override. The server creates a private secret file by default. |
| `SUWAYOMI_GO_HTTP_PROXY`, `SUWAYOMI_GO_SOURCE_DOT_ADDR`, `SUWAYOMI_GO_SOURCE_DOT_NAME` | Optional outbound proxy and DNS-over-TLS resolver. The system resolver is the default. |
| `SUWAYOMI_GO_UPSCALE_ENABLED`, `SUWAYOMI_GO_UPSCALE_MAX_WIDTH`, `SUWAYOMI_GO_UPSCALE_MAX_PIXELS`, `SUWAYOMI_GO_UPSCALE_WEBP_QUALITY` | Upscale switch and image limits. `lite` defaults to off and `vulkan` to on. WebP quality defaults to `84`. `SUWAYOMI_GO_UPSCALE_QUALITY` also sets quality and takes precedence when both are set. |
| `SUWAYOMI_GO_UPSCALE_FG_TIMEOUT_SECS`, `SUWAYOMI_GO_UPSCALE_TIMEOUT_SECS`, `SUWAYOMI_GO_UPSCALE_IDLE_TTL_SECS`, `SUWAYOMI_GO_UPSCALE_CACHE_MAX_MB` | Foreground deadline, background timeout, worker idle timeout, and upscale cache cap |
| `SUWAYOMI_RENDER_GID` | Render-device group for Vulkan Compose |

## License

Original code is available under [Apache-2.0](LICENSE). See [NOTICE](NOTICE) for upstream credits and third-party terms. Suwayomi Go is an independent self-hosted project. Operators are responsible for their content, access controls, and compliance with source terms and local law.
