# 友药柜画布品牌素材目录 (`yuncanvas-shell/assets/`)

本目录用于存放打包期覆盖上游 `assets/` 与 `backend/cmd/desktop/build/` 所需的友药柜专属图标与 Logo 资源：

- `appicon.png` — 应用主图标（1024x1024 PNG，用于 Wails / macOS / Linux）
- `icon.ico` — Windows 安装器与桌面快捷方式图标（由 `scripts/app-icon.mjs generate` 从 `appicon.png` 合成 16/24/32/48/64/128/256 全 32bpp 帧）
- `logo.svg` / `loading-logo.svg` — 侧栏/顶栏品牌标与全屏加载标（橙色 U `#FF6809` + 青色胶囊 `#1DADCB`）
- `beef-logo.png` / `beef-mark.png` — 上游按这两个文件名引用的位图位（512x512，保持文件名不变以兼容上游引用）

> **说明**：在正式美术素材就位前，`scripts/brand-overlay.mjs` 检测到对应文件缺失时会自动跳过图标覆写并打印提示，不会中断 `dev` 启动或调试打包。
