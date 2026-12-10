#!/usr/bin/env node
/**
 * wails build 的前端构建入口（Layer 1 包装，由 brand-overlay 写入 wails.json 的 frontend:build）。
 *
 * 为什么需要它：`web/public/` 下有两张上游二维码图（`beeftv-wechat-qr.png`、
 * `beeftv-donation-qr.png`）已经没有任何代码引用，但 vite 会把 publicDir 原样拷进
 * `web/dist`，而 dist 会被 `//go:embed` 进 exe —— 用户能直接从安装目录里翻出带
 * 上游品牌的图片。仓库里的原图不能删（会扩 Layer 2），所以只能在「vite 构建完、
 * go 编译前」这个窗口里把 dist 中的副本删掉。
 *
 * 用法：wails 在 `frontend:dir`（即 web/）下执行本脚本。
 */
import { spawnSync } from 'node:child_process'
import { existsSync, readdirSync, rmSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const SHELL_ROOT = dirname(dirname(fileURLToPath(import.meta.url)))
const REPO_ROOT = dirname(SHELL_ROOT)
const WEB_DIR = join(REPO_ROOT, 'web')
const DIST_DIR = join(WEB_DIR, 'dist')

// 无引用但仍会被拷进 dist 的上游品牌静态资源。
const PRUNE_ASSETS = ['beeftv-wechat-qr.png', 'beeftv-donation-qr.png']

function runUpstreamBuild() {
  const result = spawnSync('bun', ['run', 'build:desktop'], {
    cwd: WEB_DIR,
    stdio: 'inherit',
    shell: process.platform === 'win32',
  })
  if (result.error) {
    console.error(`[web-build-desktop] 无法启动 bun：${result.error.message}`)
    process.exit(1)
  }
  if (result.status !== 0) {
    process.exit(result.status ?? 1)
  }
}

function pruneDist() {
  if (!existsSync(DIST_DIR)) {
    console.error(`[web-build-desktop] 未找到 dist：${DIST_DIR}`)
    process.exit(1)
  }
  let removed = 0
  for (const name of PRUNE_ASSETS) {
    const target = join(DIST_DIR, name)
    if (!existsSync(target)) continue
    rmSync(target, { force: true })
    removed++
    console.log(`[web-build-desktop] pruned dist asset: ${name}`)
  }
  const leftover = readdirSync(DIST_DIR).filter((name) => PRUNE_ASSETS.includes(name))
  if (leftover.length > 0) {
    console.error(`[web-build-desktop] dist 清洗失败，仍存在：${leftover.join(', ')}`)
    process.exit(1)
  }
  if (removed === 0) {
    console.warn('[web-build-desktop] 未找到待清洗的 dist 资源（上游可能已移除，可同步删除本规则）')
  }
}

runUpstreamBuild()
pruneDist()
