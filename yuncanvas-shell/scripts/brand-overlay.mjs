#!/usr/bin/env node
import { copyFileSync, existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, relative, resolve } from 'node:path'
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

  writeFileSync(MANIFEST_PATH, JSON.stringify(backedUp, null, 2) + '\n', 'utf8')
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

  // 2. scripts/installers/windows.nsi
  const nsiPath = join(REPO_ROOT, 'scripts/installers/windows.nsi')
  if (existsSync(nsiPath)) {
    let nsi = readFileSync(nsiPath, 'utf8')
    nsi = nsi
      .replace(/BeefTV\.exe/g, `${runtime.artifactPrefix}.exe`)
      .replace(/beeftv\.exe/g, `${runtime.artifactPrefix}.exe`)
      .replace(/Local\\BeefTV\.Installation/g, `Local\\${runtime.artifactPrefix}.Installation`)
      .replace(/Uninstall\\BeefTV/g, `Uninstall\\${runtime.artifactPrefix}`)
      .replace(/Classes\\beeftv/g, `Classes\\${runtime.protocolScheme}`)
      .replace(/\$LOCALAPPDATA\\Programs\\BeefTV/g, `$LOCALAPPDATA\\Programs\\${runtime.artifactPrefix}`)
      .replace(/\$LOCALAPPDATA\\BeefTV\\Installer/g, `$LOCALAPPDATA\\${runtime.artifactPrefix}\\Installer`)
      .replace(/Name "BeefTV"/g, `Name "${runtime.productName}"`)
      .replace(/BeefTV/g, runtime.productName)
    writeFileSync(nsiPath, nsi, 'utf8')
  }

  // 3. scripts/package-desktop-installer.py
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
      copyFileSync(src, dst)
    }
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
  rmSync(BACKUP_DIR, { recursive: true, force: true })
  console.log(`[brand-overlay] restored ${backedUp.length} file(s)`)
}
