# Suwayomi Go

[English](README_EN.md) · [项目主页](https://github.com/morggna/suwayomi-go)

Suwayomi Go 是一个自托管漫画服务，兼容 Suwayomi 的 `/api/graphql` 和 `/api/v1/*`。纯 Go 单文件内置 React 深色 WebUI，无需 JVM。轻量部署空闲内存可低至约 17 MiB，实际占用取决于书架和请求负载。

- 内置 10 个中文图源及 Local（`0`）。部分图源需要用户配置账号或协议参数。
- WebUI 条漫使用原生滚动，兼容 Vimium 常用按键和上一话、下一话链接。
- 可选 Vulkan 常驻 2× 超分，按需启动，空闲 5 分钟后释放 GPU 资源。
- SwiftUI iOS 客户端支持 ProMotion 条漫、MetalFX 或 Metal 本地增强，以及服务端 AI 渐进加载。

## 为什么选择 Suwayomi Go（与原版对比）

相比基于 JVM / Kotlin / Android 扩展运行时的原版 Java Suwayomi-Server，Suwayomi Go 用纯 Go 单二进制 + 轻量嵌入式 React 前端 + 可选原生 C++ Vulkan 超分进程重构了整个链路（以下为 x86_64 Linux + Intel Arc A380 实测参考数据）：

| 维度 | 原版 Java Suwayomi + 官方 WebUI | Suwayomi Go |
| --- | --- | --- |
| 空载内存 | 400–800 MiB（扫库/阅读常超 1 GiB） | **~15–17 MiB**（超分进程空闲 5 分钟自动释放） |
| 满载内存 | 1–1.5 GiB+（伴随 JVM GC 抖动） | **~110–120 MiB**（含 GPU 2× 实时超分热缓存） |
| 冷启动时间 | 10–30 秒（JVM 预热与扩展加载） | **< 1 秒**（单二进制直启） |
| 接口与读图延迟 | 受 JVM/Jetty 影响，无服务端 GPU 超分 | 书架 GraphQL **~10–16 ms**；缓存页 **~1.5–2.2 ms** |
| WebUI 体积 | 重型 MUI SPA（首屏数百 KB–MB 级） | **~91 KB（Brotli）**，零外部运行时依赖 |
| 阅读与画质体验 | 仅原图、翻到再拉 | **Vulkan AnimeVideo v3 2× 硬件超分**、整话后台预算与顺序预拉（翻相邻页不中止在途下载）、离屏解码零闪白替换、`skipped` 静默补升 |
| 缓存与安全隔离 | 反向代理/CDN 易误缓鉴权接口 | 默认输出 `CDN-Cache-Control: no-store` + `Vary: Authorization`，同时对封面/原图/真 2× 放开浏览器 `private` 缓存与 `ETag`/`304` 协商 |

**取舍边界**：Suwayomi Go 使用原生 Go 图源适配器而非运行 Android Tachiyomi/Mihon APK 扩展——用放弃“任意安装数百个第三方 APK 插件”的通用性，换取更低一个数量级的内存开销、秒级冷启动、原生 GPU 超分管线与长期稳定性。

## 快速启动

安装 Docker 与 Compose v2.24 或更高版本，在仓库根目录运行。

```sh
docker compose up -d
```

打开 `http://localhost:4567`。默认 `lite` 镜像只监听本机端口，使用命名卷并关闭 GPU 超分。默认 `NONE` 验证模式用于本机体验。对外开放前复制 `.env.example` 为 `.env`，配置 `SUWAYOMI_GO_AUTH_MODE=UI_LOGIN`、账号及强密码。使用 HTTPS，并在反向代理与 CDN 上关闭认证接口及图片的共享缓存。

如果 HTTPS 由反向代理终止，在 `.env` 设置 `SUWAYOMI_GO_PUBLIC_ORIGIN` 为浏览器访问的源地址，例如 `https://manga.example.com`，末尾不加斜杠。如需 Vulkan，设置渲染设备的数字组 ID `SUWAYOMI_RENDER_GID`。按需调整覆盖文件中的设备路径。Intel 或 AMD 的 Mesa 驱动可直接使用该示例。NVIDIA 需要匹配宿主驱动的 Vulkan 和容器运行环境。

```sh
stat -c %g /dev/dri/renderD128
docker compose -f docker-compose.yml -f docker-compose.vulkan.yml up -d
```

## 迁移 Suwayomi

先备份数据。迁移通过旧实例的 GraphQL 读取书架与阅读进度，并匹配目标下载目录中已有的 CBZ。迁移期间保持旧实例在线。认证迁移建议走 HTTPS。需要旧实例密码时，通过 `MIGRATE_PASSWORD` 环境变量提供。

```sh
docker compose stop suwayomi-go
docker compose run --rm -e MIGRATE_PASSWORD suwayomi-go \
  migrate --from-url https://old-manga.example.com --username your-user
docker compose up -d
```

## 开发与 iOS 构建

```sh
(cd web && npm ci && npm run build)
go test -race ./...
CGO_ENABLED=0 go build ./cmd/suwayomi-go
```

在 macOS 安装 Xcode 和 XcodeGen，进入 `ios/` 运行 `xcodegen generate`，然后打开 `SuwayomiGo.xcodeproj`。最低支持 iOS 17。真机运行时请配置签名团队。登录页填写服务器 URL，更多页可选填同一服务的局域网地址。HTTP 仅支持匿名连接，主站登录、续期与管理需要 HTTPS。需要认证的局域网地址使用独立的 HTTPS 登录。URL 和账号存入本机偏好，主站令牌存入钥匙串。

## 环境变量

| 配置 | 环境变量 |
| --- | --- |
| Compose 端口 | `SUWAYOMI_BIND_IP`、`SUWAYOMI_HOST_PORT` |
| 服务监听 | `SUWAYOMI_GO_BIND_ADDR`、`SUWAYOMI_GO_PORT` |
| 持久化 | `SUWAYOMI_GO_DATA_DIR`、`SUWAYOMI_GO_CACHE_DIR`、`SUWAYOMI_GO_DOWNLOADS_DIR`、`SUWAYOMI_GO_DATABASE_PATH` |
| 登录 | `SUWAYOMI_GO_AUTH_MODE`、`SUWAYOMI_GO_AUTH_USERNAME`、`SUWAYOMI_GO_AUTH_PASSWORD`、`SUWAYOMI_GO_AUTH_PASSWORD_HASH` |
| 出站网络 | `SUWAYOMI_GO_HTTP_PROXY`、`SUWAYOMI_GO_SOURCE_DOT_ADDR`、`SUWAYOMI_GO_SOURCE_DOT_NAME`。默认使用系统 DNS。 |
| 超分 | `SUWAYOMI_GO_UPSCALE_ENABLED`、`SUWAYOMI_GO_UPSCALE_MAX_WIDTH`、`SUWAYOMI_GO_UPSCALE_MAX_PIXELS`、`SUWAYOMI_GO_UPSCALE_WEBP_QUALITY`（默认 `84`，同时设置 `SUWAYOMI_GO_UPSCALE_QUALITY` 时以后者为准） |
| 超时与缓存 | `SUWAYOMI_GO_UPSCALE_FG_TIMEOUT_SECS`、`SUWAYOMI_GO_UPSCALE_TIMEOUT_SECS`、`SUWAYOMI_GO_UPSCALE_IDLE_TTL_SECS`、`SUWAYOMI_GO_UPSCALE_CACHE_MAX_MB` |

## 许可

项目原创代码使用 [Apache-2.0](LICENSE)，上游与第三方署名见 [NOTICE](NOTICE)。本项目独立维护，部署者自行管理内容和访问权限，并遵守图源条款及当地法律。
