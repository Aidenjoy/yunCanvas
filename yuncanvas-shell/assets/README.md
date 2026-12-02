# 云大师画布品牌素材目录 (`yuncanvas-shell/assets/`)

本目录用于存放打包期覆盖上游 `assets/` 与 `backend/cmd/desktop/build/` 所需的云大师专属图标与 Logo 资源：

- `appicon.png` — 应用主图标（1024x1024 PNG，用于 Wails / macOS / Linux）
- `icon.ico` — Windows 安装器与桌面快捷方式图标
- `icon.icns` — macOS `.app` 捆绑包图标

> **说明**：在正式美术素材就位前，`scripts/brand-overlay.mjs` 检测到对应文件缺失时会自动跳过图标覆写并打印提示，不会中断 `dev` 启动或调试打包。
