# 友药柜画布品牌素材目录 (`yuncanvas-shell/assets/`)

本目录用于存放打包期覆盖上游 `assets/` 与 `backend/cmd/desktop/build/` 所需的友药柜专属图标与 Logo 资源：

- `brand-mark.png` — **用户提供的纯符号标原图**（96x96，透明底，橙色图形 + 青色胶囊），所有方形 logo 槽位的素材源
- `brand-wordmark.png` — 用户提供的横版字标原图（236x86，透明底，图形 + 「友药柜 / Cabinets」），作为宽版素材源保留，供后续需要横向 logo 的场景使用
- `appicon.png` — 应用主图标（1024x1024 透明底，由 `brand-mark.png` 裁掉透明边后等比缩放居中，未新增任何图形）
- `icon.ico` — Windows 安装器与桌面快捷方式图标（由 `scripts/app-icon.mjs generate` 从 `appicon.png` 合成 16/24/32/48/64/128/256 全 32bpp 帧）
- `logo.svg` / `loading-logo.svg` — 侧栏/顶栏品牌标与全屏加载标（直接内嵌 `brand-mark.png` 原始字节，无重绘）
- `beef-logo.png` / `beef-mark.png` — 上游按这两个文件名引用的位图位（512x512 透明底，同样来自纯符号标等比缩放居中，文件名保持不变以兼容上游引用）

> **说明**：在正式美术素材就位前，`scripts/brand-overlay.mjs` 检测到对应文件缺失时会自动跳过图标覆写并打印提示，不会中断 `dev` 启动或调试打包。
