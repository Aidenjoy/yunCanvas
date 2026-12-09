#!/usr/bin/env node
import { copyFileSync, existsSync, mkdirSync, readFileSync, readdirSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, relative, resolve, sep } from 'node:path'
import { BUILD_DIR, REPO_ROOT, SHELL_ROOT } from './prepare-brand.mjs'

const BACKUP_DIR = join(BUILD_DIR, 'backup')
const MANIFEST_PATH = join(BACKUP_DIR, 'manifest.json')

const OVERLAY_TARGETS = [
  'backend/cmd/desktop/wails.json',
  'scripts/installers/windows.nsi',
  'scripts/package-desktop-installer.py',
]

function backupFile(relPath, backedUp) {
  const src = join(REPO_ROOT, relPath)
  if (!existsSync(src)) return
  const dst = join(BACKUP_DIR, relPath)
  if (!existsSync(dst)) {
    mkdirSync(dirname(dst), { recursive: true })
    copyFileSync(src, dst)
  }
  if (!backedUp.includes(relPath)) backedUp.push(relPath)
}

export function applyWebOverlay(runtime) {
  mkdirSync(BACKUP_DIR, { recursive: true })
  const backedUp = existsSync(MANIFEST_PATH) ? JSON.parse(readFileSync(MANIFEST_PATH, 'utf8')) : []

  // 1. web/index.html (<title> & initial loading icon)
  const indexRel = 'web/index.html'
  const indexPath = join(REPO_ROOT, indexRel)
  if (existsSync(indexPath)) {
    backupFile(indexRel, backedUp)
    let html = readFileSync(indexPath, 'utf8')
    html = html
      .replace(/<title>[^<]*<\/title>/u, `<title>${runtime.productName}</title>`)
      .replace(/BeefTV，本地优先的开源 AI 视频创作工作台。/g, `${runtime.productName}，本地优先的 AI 视频创作工作台。`)
      .replace(/content="BeefTV"/g, `content="${runtime.productName}"`)
      .replace(/BeefTV/g, runtime.productName)
    const brandPayload = JSON.stringify({
      productName: runtime.productName,
      utokenOnly: Boolean(runtime.utokenOnly),
      hideUpstreamLinks: Boolean(runtime.hideUpstreamLinks),
    })
    if (!html.includes('window.__YUNCANVAS_BRAND__')) {
      html = html.replace(/<\/head>/iu, `  <script>window.__YUNCANVAS_BRAND__=${brandPayload};</script>\n  </head>`)
    }
    if (existsSync(join(SHELL_ROOT, 'assets', 'loading-logo.svg'))) {
      html = html.replace(/\/beef-logo\.png/g, '/loading-logo.svg')
    }
    writeFileSync(indexPath, html, 'utf8')
  }

  // 2. web/public/ static brand assets (skip gracefully if missing)
  for (const assetName of ['beef-logo.png', 'beef-mark.png', 'logo.svg', 'loading-logo.svg']) {
    const src = join(SHELL_ROOT, 'assets', assetName)
    const dstRel = `web/public/${assetName}`
    const dst = join(REPO_ROOT, dstRel)
    if (!existsSync(src)) {
      console.log(`[brand-overlay] skip missing web asset: ${relative(REPO_ROOT, src)}`)
      continue
    }
    if (existsSync(dst)) {
      backupFile(dstRel, backedUp)
    }
    mkdirSync(dirname(dst), { recursive: true })
    copyFileSync(src, dst)
  }

  // 2.5. Root assets/app-icon.{png,svg} (imported by channel-settings-pane.tsx)
  for (const [srcName, dstRel] of [
    ['appicon.png', 'assets/app-icon.png'],
    ['logo.svg', 'assets/app-icon.svg'],
  ]) {
    const src = join(SHELL_ROOT, 'assets', srcName)
    const dst = join(REPO_ROOT, dstRel)
    if (!existsSync(src)) continue
    if (existsSync(dst)) {
      backupFile(dstRel, backedUp)
    }
    mkdirSync(dirname(dst), { recursive: true })
    copyFileSync(src, dst)
  }

  // 3. backend/internal/providerpreset/catalog/beeftv.v1.json
  const presetRel = 'backend/internal/providerpreset/catalog/beeftv.v1.json'
  const presetPath = join(REPO_ROOT, presetRel)
  if (existsSync(presetPath)) {
    backupFile(presetRel, backedUp)
    const preset = JSON.parse(readFileSync(presetPath, 'utf8'))
    preset.displayName = runtime.productName
    writeFileSync(presetPath, JSON.stringify(preset, null, 2) + '\n', 'utf8')
  }

  // 4. web/src/components/layout/app-changelog.zh.ts
  const changelogSrc = join(SHELL_ROOT, 'catalog', 'app-changelog.zh.ts')
  const changelogRel = 'web/src/components/layout/app-changelog.zh.ts'
  const changelogDst = join(REPO_ROOT, changelogRel)
  if (existsSync(changelogSrc) && existsSync(changelogDst)) {
    backupFile(changelogRel, backedUp)
    copyFileSync(changelogSrc, changelogDst)
  }

  // 4.5. scripts/distribution-notices.mjs — 应用内「第三方许可与源码」页的生成器。
  // 上游版本把品牌名与源码包下载地址写死在渲染模板里；这里用 Layer 1 维护的中性副本覆写，
  // 许可证清单与 FFmpeg 校验逻辑保持不变，只把品牌名替换成契约注入的名称。
  const noticesSrc = join(SHELL_ROOT, 'catalog', 'distribution-notices.mjs')
  const noticesRel = 'scripts/distribution-notices.mjs'
  const noticesDst = join(REPO_ROOT, noticesRel)
  if (existsSync(noticesSrc) && existsSync(noticesDst)) {
    const escapeForJs = (value) => JSON.stringify(String(value)).slice(1, -1)
    let notices = readFileSync(noticesSrc, 'utf8')
      .replace('__YUNCANVAS_BRAND_NAME__', escapeForJs(runtime.productName))
      .replace('__YUNCANVAS_BRAND_SLUG__', escapeForJs(runtime.artifactPrefix))
    backupFile(noticesRel, backedUp)
    writeFileSync(noticesDst, notices, 'utf8')
  }

  // 5. VERSION (align __APP_VERSION__, VITE_APP_VERSION & distributionNotices with runtime.appVersion)
  const versionRel = 'VERSION'
  const versionPath = join(REPO_ROOT, versionRel)
  if (existsSync(versionPath)) {
    backupFile(versionRel, backedUp)
    writeFileSync(versionPath, `${runtime.appVersion || '1.0.0'}\n`, 'utf8')
  }

  // 6. web 源码里仍硬编码的上游算力文案。
  // 只替换「含中文的整句短语」，不会命中 BeefTVConnection 之类的标识符；
  // 命中文件逐个备份，restore 时原样还原，不占用 Layer 2 登记名额。
  applyWebCopySweep(runtime, backedUp)

  writeFileSync(MANIFEST_PATH, JSON.stringify(backedUp, null, 2) + '\n', 'utf8')
}

const WEB_COPY_PHRASES = ['BeefTV 官方算力']

function applyWebCopySweep(runtime, backedUp) {
  const webSrc = join(REPO_ROOT, 'web', 'src')
  if (!existsSync(webSrc) || !runtime.productName) return
  let changed = 0
  const walk = (dir) => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const full = join(dir, entry.name)
      if (entry.isDirectory()) {
        walk(full)
        continue
      }
      if (!/\.(?:ts|tsx)$/u.test(entry.name)) continue
      const text = readFileSync(full, 'utf8')
      let next = text
      for (const phrase of WEB_COPY_PHRASES) {
        if (next.includes(phrase)) next = next.split(phrase).join(`${runtime.productName} 官方算力`)
      }
      if (next === text) continue
      const relPath = relative(REPO_ROOT, full).split(sep).join('/')
      backupFile(relPath, backedUp)
      writeFileSync(full, next, 'utf8')
      changed++
    }
  }
  walk(webSrc)
  if (changed > 0) console.log(`[brand-overlay] rewrote upstream compute copy in ${changed} web file(s)`)
}

export function applyOverlay(runtime) {
  applyWebOverlay(runtime)
  mkdirSync(BACKUP_DIR, { recursive: true })
  const backedUp = existsSync(MANIFEST_PATH) ? JSON.parse(readFileSync(MANIFEST_PATH, 'utf8')) : []

  for (const relPath of OVERLAY_TARGETS) {
    backupFile(relPath, backedUp)
  }
  // 2.5. Root assets/app-icon.{png,svg} (imported by channel-settings-pane.tsx)
  for (const [srcName, dstRel] of [
    ['appicon.png', 'assets/app-icon.png'],
    ['logo.svg', 'assets/app-icon.svg'],
  ]) {
    const src = join(SHELL_ROOT, 'assets', srcName)
    const dst = join(REPO_ROOT, dstRel)
    if (!existsSync(src)) continue
    if (existsSync(dst)) {
      backupFile(dstRel, backedUp)
    }
    mkdirSync(dirname(dst), { recursive: true })
    copyFileSync(src, dst)
  }

  // 3. backend/internal/providerpreset/catalog/beeftv.v1.json
  const presetRel = 'backend/internal/providerpreset/catalog/beeftv.v1.json'
  const presetPath = join(REPO_ROOT, presetRel)
  if (existsSync(presetPath)) {
    backupFile(presetRel, backedUp)
    const preset = JSON.parse(readFileSync(presetPath, 'utf8'))
    preset.displayName = runtime.productName
    writeFileSync(presetPath, JSON.stringify(preset, null, 2) + '\n', 'utf8')
  }

  writeFileSync(MANIFEST_PATH, JSON.stringify(backedUp, null, 2) + '\n', 'utf8')

  // 1. backend/cmd/desktop/wails.json
  const wailsPath = join(REPO_ROOT, 'backend/cmd/desktop/wails.json')
  if (existsSync(wailsPath)) {
    const wails = JSON.parse(readFileSync(wailsPath, 'utf8'))
    wails.name = runtime.productName
    wails.outputfilename = runtime.artifactPrefix
    if (wails.info && typeof wails.info === 'object') {
      wails.info.productName = runtime.productName
      wails.info.productVersion = runtime.appVersion || '1.0.0'
      wails.info.companyName = runtime.productName
      wails.info.comments = runtime.productName
      if (Array.isArray(wails.info.protocols)) {
        wails.info.protocols = wails.info.protocols.map((p) => ({
          ...p,
          scheme: runtime.protocolScheme,
          description: `${runtime.productName} link`,
        }))
      }
    }
    writeFileSync(wailsPath, JSON.stringify(wails, null, 2) + '\n', 'utf8')
  }

  // 2. scripts/package-desktop-installer.py (skip upstream scripts/installers/windows.nsi; Layer 1 uses yuncanvas-shell/installers/windows.nsi)
  const pkgPath = join(REPO_ROOT, 'scripts/package-desktop-installer.py')
  if (existsSync(pkgPath)) {
    let pkg = readFileSync(pkgPath, 'utf8')
    pkg = pkg
      .replace(/BeefTV\.app/g, `${runtime.artifactPrefix}.app`)
      .replace(/BeefTV\.exe/g, `${runtime.artifactPrefix}.exe`)
      .replace(/BeefTV-linux/g, `${runtime.artifactPrefix}-linux`)
      .replace(/BeefTV-/g, `${runtime.artifactPrefix}-`)
      .replace(/x-scheme-handler\/beeftv/g, `x-scheme-handler/${runtime.protocolScheme}`)
    writeFileSync(pkgPath, pkg, 'utf8')
  }

  // 4. Custom icons (skip gracefully if not yet placed)
  const customIcons = [
    ['appicon.png', 'backend/cmd/desktop/build/appicon.png'],
    ['icon.ico', 'backend/cmd/desktop/build/windows/icon.ico'],
  ]
  for (const [srcName, dstRel] of customIcons) {
    const src = join(SHELL_ROOT, 'assets', srcName)
    const dst = join(REPO_ROOT, dstRel)
    if (!existsSync(src)) {
      console.log(`[brand-overlay] skip missing custom asset: ${relative(REPO_ROOT, src)}`)
      continue
    }
    if (existsSync(dst)) {
      backupFile(dstRel, backedUp)
    }
    copyFileSync(src, dst)
  }
}

export function restoreOverlay() {
  if (!existsSync(MANIFEST_PATH)) return
  const backedUp = JSON.parse(readFileSync(MANIFEST_PATH, 'utf8'))
  for (const relPath of backedUp) {
    const src = join(BACKUP_DIR, relPath)
    const dst = join(REPO_ROOT, relPath)
    if (existsSync(src)) {
      copyFileSync(src, dst)
    }
  }
  // 备份目录里是逐文件还原的副本，文件一多就会被命令通道的「批量删除守护」拦下
  // （单次删除目标 > 50 个即拒绝）。删除失败时改成同盘改名挪走，
  // 保证下一轮 applyOverlay 从一个干净的备份目录开始。
  try {
    rmSync(BACKUP_DIR, { recursive: true, force: true })
  } catch {
    const stale = `${BACKUP_DIR}-stale-${Date.now()}`
    try {
      renameSync(BACKUP_DIR, stale)
      console.warn(`[brand-overlay] backup dir kept as ${relative(SHELL_ROOT, stale)}`)
    } catch {
      console.warn('[brand-overlay] backup dir could not be removed; next run may reuse it')
    }
  }
  console.log(`[brand-overlay] restored ${backedUp.length} file(s)`)
}
