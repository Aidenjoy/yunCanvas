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
  // 每次备份立即落盘：applyOverlay 中途失败时 restore 仍能完整还原，不会留下脏工作区。
  writeFileSync(MANIFEST_PATH, JSON.stringify(backedUp, null, 2) + '\n', 'utf8')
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
      slug: String(runtime.brandSlug || runtime.artifactPrefix || '').toLowerCase(),
      utokenOnly: Boolean(runtime.utokenOnly),
      hideUpstreamLinks: Boolean(runtime.hideUpstreamLinks),
    })
    if (!html.includes('window.__YUNCANVAS_BRAND__')) {
      html = html.replace(/<\/head>/iu, `  <script>window.__YUNCANVAS_BRAND__=${brandPayload};</script>\n  </head>`)
    }
    if (existsSync(join(SHELL_ROOT, 'assets', 'loading-logo.svg'))) {
      html = html
        .replace(/\/beef-logo\.png/g, '/loading-logo.svg')
        // 换成 SVG 后 MIME 也要跟着改，否则部分浏览器按 PNG 解析会显示破图。
        .replace(/(<link rel="icon"[^>]*type=")image\/png(")/giu, '$1image/svg+xml$2')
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
    // 官方渠道的 baseUrl 只用于展示（真实请求在 utokenOnly 模式下统一走本机桥
    // ManagedOrigin，preset.BaseURL 不参与路由），因此可以安全地换成本品牌站点。
    // 非 utokenOnly（直连上游）时保持原值，避免 IsBeefTVEndpoint 判定失效。
    if (runtime.utokenOnly && runtime.officialSiteUrl) {
      preset.baseUrl = runtime.officialSiteUrl
    }
    writeFileSync(presetPath, JSON.stringify(preset, null, 2) + '\n', 'utf8')
  }

  // 3.5. Sanitize built-in skill seed display text while preserving skill_id/internal keys
  const skillSeedRel = 'backend/internal/skills/seed/skills.json'
  const skillSeedPath = join(REPO_ROOT, skillSeedRel)
  if (existsSync(skillSeedPath)) {
    backupFile(skillSeedRel, backedUp)
    const brandName = runtime.productName || '云大师'
    const studioTag = `<${runtime.mcp?.serverName || 'yuncanvas'}_studio>`
    const sanitizeText = (text) => {
      if (typeof text !== 'string') return text
      return text
        .replace(/<beeftv_studio>/g, studioTag)
        .replace(/<\/beeftv_studio>/g, `</${runtime.mcp?.serverName || 'yuncanvas'}_studio>`)
        .replace(/BeefTV\s*官方/g, `${brandName}官方`)
        .replace(/BeefTV/g, brandName)
        .replace(/https?:\/\/beeftv\.cn/g, runtime.officialSiteUrl || '')
    }
    const seed = JSON.parse(readFileSync(skillSeedPath, 'utf8'))
    const sanitizeEntry = (entry) => {
      if (!entry || typeof entry !== 'object') return entry
      if (typeof entry.description === 'string') entry.description = sanitizeText(entry.description)
      if (typeof entry.instruction === 'string') entry.instruction = sanitizeText(entry.instruction)
      if (typeof entry.sourceUrl === 'string') entry.sourceUrl = sanitizeText(entry.sourceUrl)
      if (entry.effective_user && typeof entry.effective_user.name === 'string') {
        entry.effective_user.name = sanitizeText(entry.effective_user.name)
      }
      return entry
    }
    if (Array.isArray(seed)) {
      seed.forEach(sanitizeEntry)
    } else if (seed && Array.isArray(seed.skills)) {
      seed.skills.forEach(sanitizeEntry)
    }
    writeFileSync(skillSeedPath, JSON.stringify(seed, null, 2) + '\n', 'utf8')
  }

  // 3.6. Sanitize hardcoded SourceURL in backend/internal/skills/market_builtin.go
  const marketBuiltinRel = 'backend/internal/skills/market_builtin.go'
  const marketBuiltinPath = join(REPO_ROOT, marketBuiltinRel)
  if (existsSync(marketBuiltinPath)) {
    backupFile(marketBuiltinRel, backedUp)
    let src = readFileSync(marketBuiltinPath, 'utf8')
    src = src.replace(/SourceURL:\s*"https:\/\/beeftv\.cn"/g, `SourceURL: "${runtime.officialSiteUrl || ''}"`)
    writeFileSync(marketBuiltinPath, src, 'utf8')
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
    // 版本号只有一个来源（profile.appVersion），这里不再兜底写死任何数字，
    // 避免安装包版本与更新源不一致。
    writeFileSync(versionPath, `${runtime.appVersion}\n`, 'utf8')
  }

  // 6. web 源码里仍硬编码的上游算力文案。
  // 只替换「含中文的整句短语」，不会命中 BeefTVConnection 之类的标识符；
  // 命中文件逐个备份，restore 时原样还原，不占用 Layer 2 登记名额。
  applyWebCopySweep(runtime, backedUp)

  // 7. 后端与前端其余用户可见品牌文案 + 出站 UA。
  // 同样是逐字面量替换（含中文的字符串字面量、独立 "BeefTV" 字面量、UA 常量），
  // 不做全文件模糊替换，协议路径 / JSON 字段 / DB 名 / 目录名都不受影响。
  applySourceBrandSweep(runtime, backedUp)

  // 7.5 身份类定点覆写：进程名与深链 scheme。这三个常量都是小写标识符，
  // 不在上面 'BeefTV' 字面量扫描范围内，但对同机隔离与深链可用性是硬需求。
  applyIdentityHooks(runtime, backedUp)

  // 7.6 补漏覆写：内置助手提示词、CLI 命令名、默认 UA、插件开发指南。
  // 这些位置不含「引号中文」形态，扫不到但对用户/模型可见。
  applyExtraHooks(runtime, backedUp)
  applyPluginDocCopy(runtime, backedUp)

  // 7.7 内置插件署名：设置页「插件信息 → 作者」直接读 manifest.author，
  // dev 态加载的是仓库目录，必须在这里覆写；打包产物由 sanitize 脚本清洗。
  applyPluginManifestAuthorSweep(runtime, backedUp)

  // 7.8 渲染层兜底：本机热更新副本（市场 0.1.9 / LL2 1.2.0）会优先于随包清单，
  // 设置页与市场详情仍可能直接渲染旧的 manifest.author。
  applyPluginAuthorRenderHook(runtime, backedUp)

  writeFileSync(MANIFEST_PATH, JSON.stringify(backedUp, null, 2) + '\n', 'utf8')
}

// ============================================================================
// 身份类定点覆写（进程名 / 深链前缀）——纯 Layer 1，构建期替换、restore 还原
// ----------------------------------------------------------------------------
//   * webviewlock 的 desktopExeName 用来识别「自家主进程」，写死 beeftv.exe 会让
//     白牌包认不出自己的进程，回收 WebView2 锁时可能误杀或误判；
//     （该常量与 strings.ToLower 后的进程名比较，因此必须是小写。）
//   * 深链前缀写死 beeftv: 会让 profile 声明的 scheme 注册后打不开；
//   * skillLinkRoute 里还单独校验了 u.Scheme，只改前缀不改这里链接照样被拒。
// 每条规则未命中即构建失败，避免上游改名后静默漏改。
// ============================================================================

const IDENTITY_HOOKS = [
  {
    rel: 'backend/internal/webviewlock/lock_windows.go',
    label: 'webviewlock desktopExeName',
    from: 'desktopExeName    = "beeftv.exe"',
    to: (runtime) => `desktopExeName    = "${String(runtime.artifactPrefix).toLowerCase()}.exe"`,
  },
  {
    rel: 'backend/cmd/desktop/main.go',
    label: 'main.go 深链前缀',
    from: '"beeftv:"',
    to: (runtime) => `"${runtime.protocolScheme}:"`,
  },
  {
    rel: 'backend/cmd/desktop/command_guard.go',
    label: 'command_guard.go 深链前缀',
    from: '"beeftv:"',
    to: (runtime) => `"${runtime.protocolScheme}:"`,
  },
  {
    rel: 'backend/cmd/desktop/skill_links.go',
    label: 'skill_links.go scheme 校验',
    from: 'u.Scheme != "beeftv"',
    to: (runtime) => `u.Scheme != "${runtime.protocolScheme}"`,
  },
]

function applyIdentityHooks(runtime, backedUp) {
  for (const hook of IDENTITY_HOOKS) {
    const abs = join(REPO_ROOT, hook.rel)
    if (!existsSync(abs)) {
      throw new Error(`[brand-overlay] 身份覆写失败：缺少 ${hook.rel}（${hook.label}）`)
    }
    const text = readFileSync(abs, 'utf8')
    if (!text.includes(hook.from)) {
      throw new Error(`[brand-overlay] 身份覆写未命中：${hook.rel} 里找不到 ${hook.from}（${hook.label}）`)
    }
    backupFile(hook.rel, backedUp)
    writeFileSync(abs, text.split(hook.from).join(hook.to(runtime)), 'utf8')
  }
  console.log(`[brand-overlay] identity hooks applied: ${IDENTITY_HOOKS.map((hook) => hook.label).join(', ')}`)
}

// ============================================================================
// 补漏定点覆写（非引号中文文案 / 小写命令名 / 默认 UA / 内置助手提示词）
// ----------------------------------------------------------------------------
// 上面 applySourceBrandSweep 只处理「含中文的引号字面量」与独立的 "BeefTV"，
// 下面这些位置因此漏网，且都直接对用户或大模型可见：
//   * agent-host 的两段系统提示词（随包发布，直接发给模型）；
//   * 接入抽屉 / 桌面端报错 / CLI 用法里的 `beeftv` 命令名（写错会让用户执行不存在的命令）；
//   * 技能投稿的客户端名、渠道默认 User-Agent（会真的随请求发出去）。
// 每条都是精确串替换，未命中即构建失败。
// ============================================================================

const EXTRA_HOOKS = [
  {
    rel: 'agent-host/system-prompt.mjs',
    label: '内置助手系统提示词',
    pairs: [['你是 BeefTV 画布助手，', (r) => `你是 ${r.productName} 画布助手，`]],
  },
  {
    rel: 'agent-host/durable-compaction.mjs',
    label: '上下文压缩提示词',
    pairs: [['AI 影视与短剧工作台（BeefTV）的上下文压缩助手', (r) => `AI 影视与短剧工作台（${r.productName}）的上下文压缩助手`]],
  },
  {
    rel: 'web/src/pages/agents/index.tsx',
    label: '接入抽屉 CLI 命令名',
    pairs: [['即可使用 beeftv。', (r) => `即可使用 ${r.mcp.cliName}。`]],
  },
  {
    rel: 'backend/cmd/desktop/command_guard.go',
    label: '桌面端 CLI 提示命令名',
    pairs: [['CLI/MCP 请使用 beeftv 命令行程序', (r) => `CLI/MCP 请使用 ${r.mcp.cliName} 命令行程序`]],
  },
  {
    rel: 'backend/cmd/beeftv/diagnostics.go',
    label: 'CLI 用法提示命令名',
    pairs: [['用法：beeftv diagnostics', (r) => `用法：${r.mcp.cliName} diagnostics`]],
  },
  {
    rel: 'backend/internal/skillhubcli/publish.go',
    label: '技能投稿客户端名',
    pairs: [['"clientName": "BeefTV Skills CLI"', (r) => `"clientName": "${r.productName} Skills CLI"`]],
  },
  {
    rel: 'web/src/components/channel-headers-editor.tsx',
    label: '渠道默认 User-Agent',
    pairs: [
      [
        'const DEFAULT_USER_AGENT = "BeefTV/1.0 (+https://github.com/glanderness/BeefTV)";',
        (r) => `const DEFAULT_USER_AGENT = "${r.installerPrefix || r.productName || r.artifactPrefix}/1.0";`,
      ],
    ],
  },
]

function applyExtraHooks(runtime, backedUp) {
  for (const hook of EXTRA_HOOKS) {
    const abs = join(REPO_ROOT, hook.rel)
    if (!existsSync(abs)) {
      throw new Error(`[brand-overlay] 补漏覆写失败：缺少 ${hook.rel}（${hook.label}）`)
    }
    const text = readFileSync(abs, 'utf8')
    let next = text
    for (const [from, to] of hook.pairs) {
      if (!next.includes(from)) {
        throw new Error(`[brand-overlay] 补漏覆写未命中：${hook.rel} 里找不到 ${from}（${hook.label}）`)
      }
      // 品牌名是中文时要贴住中文正文（"你是 BeefTV 画布助手" → "你是云大师画布助手"，
      // 而不是「云大师画布 画布助手」或「画布画布」）。
      next = normalizeBrandSpacing(next.split(from).join(to(runtime)), runtime.productName)
    }
    if (next === text) continue
    backupFile(hook.rel, backedUp)
    writeFileSync(abs, next, 'utf8')
  }
  console.log(`[brand-overlay] extra hooks applied: ${EXTRA_HOOKS.map((hook) => hook.label).join(', ')}`)
}

// 插件开发指南被前端以 ?raw 内联进「上传插件」弹窗，用户能看到全文。
// 这里替换的是展示用品牌名与上游仓库地址；`beeftv.*` 协议字段、
// `beeftv-plugin-*` 包名、`@beeftv/plugin-sdk` 是真实技术标识，必须原样保留。
const PLUGIN_DOC_REL = 'docs/content/docs/plugins/plugin-development.mdx'

function applyPluginDocCopy(runtime, backedUp) {
  const abs = join(REPO_ROOT, PLUGIN_DOC_REL)
  if (!existsSync(abs)) {
    throw new Error(`[brand-overlay] 插件开发指南缺失：${PLUGIN_DOC_REL}`)
  }
  const text = readFileSync(abs, 'utf8')
  if (!/(?<![A-Za-z0-9_])BeefTV(?![A-Za-z0-9_])/u.test(text)) {
    throw new Error(`[brand-overlay] 插件开发指南里已找不到独立 "BeefTV" 字样（${PLUGIN_DOC_REL}），请更新覆写规则`)
  }
  let next = normalizeBrandSpacing(replaceBrandToken(text, runtime.productName), runtime.productName)
  // 上游仓库地址：既不保留品牌，也不留死链，改成中性表述。
  // 原文可能是 markdown 链接，也可能已被写成反引号包起来的仓库名（"插件市场仓库 `owner/repo`"），
  // 后者若不先处理会出现「插件市场仓库 插件市场仓库」重复文案。
  next = next
    .replace(/\[Sunnyender-org\/beeftv-plugins\]\(https:\/\/github\.com\/Sunnyender-org\/beeftv-plugins\)/gu, '插件市场仓库')
    .replace(/`Sunnyender-org\/beeftv-plugins`/gu, '插件市场仓库')
    .replace(/插件市场仓库\s*插件市场仓库/gu, '插件市场仓库')
    .replace(/插件市场仓库\s+的/gu, '插件市场仓库的')
    .replace(/Sunnyender-org\/beeftv-plugins/gu, '插件市场仓库')
  if (/(?<![A-Za-z0-9_])BeefTV(?![A-Za-z0-9_])/u.test(next) || next.includes('Sunnyender-org')) {
    throw new Error(`[brand-overlay] 插件开发指南仍残留上游品牌：${PLUGIN_DOC_REL}`)
  }
  if (next === text) return
  backupFile(PLUGIN_DOC_REL, backedUp)
  writeFileSync(abs, next, 'utf8')
  console.log(`[brand-overlay] rewrote plugin development guide copy`)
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
        if (next.includes(phrase)) next = normalizeBrandSpacing(next.split(phrase).join(`${runtime.productName} 官方算力`), runtime.productName)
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

// 中日韩字符：只有「含中文的字符串字面量」才视为用户可见文案。
const CJK_PATTERN = /[\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff]/u

// 这些文件里的 "BeefTV" 是持久化目录名/兼容标识，改了会让老用户数据"消失"。
const BRAND_SWEEP_SKIP = new Set([
  'backend/internal/desktopstorage/location.go',
  'backend/internal/runtimeinfo/runtimeinfo.go',
])

// 数据目录的示例文案要跟着契约里的真实目录名走，否则用户会照着错误路径去找数据。
const LOCATION_FILE = 'backend/internal/desktopstorage/location.go'

// 更新器里 "BeefTV" 是安装包/可执行文件名，必须换成产物前缀，不能换成产品显示名。
const UPDATER_PREFIX = 'backend/internal/desktopupdate/'

// 出站 UA 把上游品牌与仓库地址发给了所有第三方，按整行精确替换。
const OUTBOUND_UA_FILE = 'backend/internal/outbound/outbound.go'
const OUTBOUND_UA_FROM = 'DefaultOutboundUserAgent = "BeefTV/1.0 (+https://github.com/glanderness/BeefTV)"'
const outboundUATo = (runtime) => `DefaultOutboundUserAgent = "${runtime.installerPrefix || runtime.productName || runtime.artifactPrefix}/1.0"`

function escapeRegExp(value) {
  return value.replace(/[.*+?^${}()|[\]\\]/gu, '\\$&')
}

// 中文品牌名要贴住中文正文，不能保留英文品牌两侧的 ASCII 空格
// （"无法连接 BeefTV 服务" → "无法连接云大师画布服务"，而不是 "无法连接 云大师画布 服务"）。
function normalizeBrandSpacing(text, brand) {
  if (!CJK_PATTERN.test(brand)) return text
  let next = text
  const escaped = escapeRegExp(brand)
  next = next
    .replace(new RegExp(`([\\u3400-\\u4dbf\\u4e00-\\u9fff])[ \\t]+${escaped}`, 'gu'), `$1${brand}`)
    .replace(new RegExp(`${escaped}[ \\t]+([\\u3400-\\u4dbf\\u4e00-\\u9fff])`, 'gu'), `${brand}$1`)
  // 品牌名本身以「画布」结尾时，"BeefTV 画布工具" 会变成「云大师画布画布工具」。
  if (brand.endsWith('画布')) next = next.split(`${brand}画布`).join(brand)
  return next
}

// 只替换「独立的 BeefTV 词」，不能吃掉标识符的一部分
// （isBuiltinBeefTVChannel / BeefTVConnectionProvider 必须原样保留）。
function replaceBrandToken(text, brand) {
  return text.replace(/(?<![A-Za-z0-9_])BeefTV(?![A-Za-z0-9_])/gu, brand)
}

// rewriteQuotedBrandCopy 只改写引号字面量：
// - 含中文的句子（用户可见文案）
// - 独立 "BeefTV" 字面量（窗口标题、设备名、前端兜底值）
// 标识符（BeefTVConnectionProvider）、小写 key（"beeftv"）、URL 都不会被命中。
function rewriteQuotedBrandCopy(text, resolveReplacement) {
  // 双引号/单引号允许转义字符（Go 的 "...\n..."），反引号（模板串 / Go raw string）允许换行。
  const pattern = /"((?:[^"\\\n]|\\.)*)"|'((?:[^'\\\n]|\\.)*)'|`([^`]*)`/gu
  let out = ''
  let last = 0
  let match
  while ((match = pattern.exec(text)) !== null) {
    const literal = match[0]
    const body = match[1] ?? match[2] ?? match[3] ?? ''
    if (!body.includes('BeefTV')) continue
    const bare = body.trim() === 'BeefTV'
    if (!CJK_PATTERN.test(body) && !bare) continue
    const brand = resolveReplacement(body)
    out += text.slice(last, match.index) + normalizeBrandSpacing(replaceBrandToken(literal, brand), brand)
    last = match.index + literal.length
  }
  if (last === 0) return text
  return out + text.slice(last)
}

// JSX 文本节点（<span>BeefTV超分模型</span>）不在引号里，单独按「标签之间且含中文」处理。
function rewriteJsxText(text, brand) {
  return text.replace(/>([^<>]*)</gu, (whole, inner) => {
    if (!inner.includes('BeefTV') || !CJK_PATTERN.test(inner)) return whole
    return `>${normalizeBrandSpacing(replaceBrandToken(inner, brand), brand)}<`
  })
}

function applySourceBrandSweep(runtime, backedUp) {
  if (!runtime.productName) return
  const roots = [
    { dir: join(REPO_ROOT, 'backend'), pattern: /\.go$/u },
    { dir: join(REPO_ROOT, 'web', 'src'), pattern: /\.(?:ts|tsx)$/u },
  ]
  let changed = 0
  const walk = (dir, pattern) => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const full = join(dir, entry.name)
      if (entry.isDirectory()) {
        if (entry.name === 'node_modules' || entry.name === 'vendor') continue
        walk(full, pattern)
        continue
      }
      if (!pattern.test(entry.name)) continue
      if (entry.name.endsWith('_test.go') || /\.(?:test|spec)\.(?:ts|tsx)$/u.test(entry.name)) continue
      const relPath = relative(REPO_ROOT, full).split(sep).join('/')
      const text = readFileSync(full, 'utf8')
      if (!text.includes('BeefTV')) continue

      const isUpdater = relPath.startsWith(UPDATER_PREFIX)
      const resolveReplacement = (body) => {
        if (isUpdater && (/\.(?:app|exe)\b/u.test(body) || /-linux\b/u.test(body) || body.trim() === 'BeefTV')) {
          return runtime.artifactPrefix
        }
        return runtime.productName
      }

      let next = text
      if (!BRAND_SWEEP_SKIP.has(relPath)) {
        next = rewriteQuotedBrandCopy(next, resolveReplacement)
        if (relPath.endsWith('.tsx')) next = rewriteJsxText(next, runtime.productName)
      }
      if (relPath === LOCATION_FILE && runtime.dataDirName) {
        next = next.split('D:\\\\BeefTV').join(`D:\\\\${runtime.dataDirName}`)
      }
      if (relPath === OUTBOUND_UA_FILE) {
        // 未命中即失败：上游一旦改写 UA 常量，宁可构建报错，也不要把上游品牌名发给第三方。
        if (!next.includes(OUTBOUND_UA_FROM)) {
          throw new Error(`[brand-overlay] 出站 UA 规则未命中：${OUTBOUND_UA_FILE} 里找不到上游 UA 常量，请更新 OUTBOUND_UA_FROM`)
        }
        next = next.split(OUTBOUND_UA_FROM).join(outboundUATo(runtime))
      }
      if (next === text) continue
      backupFile(relPath, backedUp)
      writeFileSync(full, next, 'utf8')
      changed++
    }
  }
  for (const { dir, pattern } of roots) {
    if (existsSync(dir)) walk(dir, pattern)
  }
  if (changed > 0) console.log(`[brand-overlay] rewrote user-visible brand copy in ${changed} source file(s)`)
}

// 内置插件清单的 author 会原样渲染在「设置 → 内置插件 → 插件信息」里。
// dev 直接加载仓库里的 plugin-packages，打包产物由 sanitize-payload-branding.mjs 清洗，
// 两边必须用同一套映射：
//   * 上游贡献者署名 → 社区贡献者（完整归属仍在各包 README / LICENSE）；
//   * 独立 "BeefTV" → 当前 profile 的产品名。
// 只改写 author 的字符串值，包名 / license / documentation / 协议字段保持原样；
// 命中文件逐个备份，restore 时原样还原，不占用 Layer 2 名额。
const PLUGIN_AUTHOR_MANIFESTS = ['package.json', 'manifest.json', 'registry.json']
const PLUGIN_CONTRIBUTOR_PATTERNS = [
  [/影策\s*\/\s*Open AI Canvas contributors/gu, '社区贡献者'],
  [/影策\s*\/\s*Open AI Canvas/gu, '社区贡献者'],
  [/BeefTV\s+Contributors/gu, '社区贡献者'],
  [/BeefTV\s+contributors/gu, '社区贡献者'],
]

function brandPluginAuthor(value, runtime) {
  let next = value
  for (const [pattern, replacement] of PLUGIN_CONTRIBUTOR_PATTERNS) next = next.replace(pattern, replacement)
  return next.replace(/(?<![A-Za-z0-9_])BeefTV(?![A-Za-z0-9_])/gu, runtime.productName)
}

export function applyPluginManifestAuthorSweep(runtime, backedUp) {
  if (!runtime.productName) return
  const root = join(REPO_ROOT, 'plugin-packages')
  if (!existsSync(root)) return

  // "author": "BeefTV" 与 "author": { "name": "BeefTV" } 两种写法都覆盖。
  const authorPatterns = [
    /("author"\s*:\s*")((?:[^"\\]|\\.)*)(")/gu,
    /("author"\s*:\s*\{[^{}]*?"name"\s*:\s*")((?:[^"\\]|\\.)*)(")/gu,
  ]
  let changed = 0
  let seen = 0
  const rewrite = (full) => {
    const text = readFileSync(full, 'utf8')
    if (!text.includes('"author"')) return
    let next = text
    for (const pattern of authorPatterns) {
      next = next.replace(pattern, (whole, head, value, tail) => {
        seen++
        const brand = brandPluginAuthor(value, runtime)
        return brand === value ? whole : head + brand + tail
      })
    }
    if (next === text) return
    const relPath = relative(REPO_ROOT, full).split(sep).join('/')
    backupFile(relPath, backedUp)
    writeFileSync(full, next, 'utf8')
    changed++
  }

  for (const entry of readdirSync(root, { withFileTypes: true })) {
    if (!entry.isDirectory()) continue
    for (const name of PLUGIN_AUTHOR_MANIFESTS) {
      const full = join(root, entry.name, name)
      if (existsSync(full)) rewrite(full)
    }
  }
  // 上游改字段名时宁可构建失败，也不要把上游作者名漏给用户。
  if (seen === 0) {
    throw new Error('[brand-overlay] plugin-packages 里找不到任何 "author" 字段，内置插件署名覆写规则需要更新')
  }
  if (changed > 0) console.log(`[brand-overlay] rewrote builtin plugin author in ${changed} manifest(s)`)
}

// 清单已经归一化，但用户本机可能还留着旧的热更新副本（例如插件市场 0.1.9、
// LL2 1.2.0），启动时它会优先于随包版本，设置页与市场详情仍会直接渲染上游作者。
// 因此在渲染层再兜底一次，锚点唯一、未命中即构建失败：
//   * 设置 → 内置插件 → 插件信息 → 作者（account-builtin-plugins.tsx）
//   * 插件市场详情弹窗 → 作者（market client/index.js）
// 改动纳入备份清单，restore 原样还原，不占 Layer 2 名额。
// 注意：WebView（Safari 15.4 内核）不支持正则后行断言，构建期 beeftv-webview-syntax-compat
// 会直接拦截，所以这里只用 \b 词边界（与 (?<![A-Za-z0-9_]) 等价）。
const BUILTIN_AUTHOR_PANEL = 'web/src/components/account-settings/account-builtin-plugins.tsx'
const BUILTIN_AUTHOR_PANEL_ANCHOR = '<dd>{manifest.author}</dd>'
const BUILTIN_AUTHOR_PANEL_REPLACEMENT = String.raw`<dd>{manifest.author.replace(/影策\s*\/\s*Open AI Canvas contributors/g, "社区贡献者").replace(/BeefTV\s+[Cc]ontributors/g, "社区贡献者").replace(/\bBeefTV\b/g, brandProductName || "社区贡献者")}</dd>`

const MARKET_DETAIL_CLIENT = 'plugin-packages/beeftv-plugin-market/client/index.js'
const MARKET_AUTHOR_ANCHOR = 'metadata("作者", selectedPlugin.author || "未提供")'
const MARKET_AUTHOR_REPLACEMENT = String.raw`metadata("作者", (selectedPlugin.author || "未提供").replace(/影策\s*\/\s*Open AI Canvas contributors/g, "社区贡献者").replace(/BeefTV\s+[Cc]ontributors/g, "社区贡献者").replace(/\bBeefTV\b/g, globalThis.__YUNCANVAS_BRAND__?.productName || "社区贡献者"))`

function rewriteSingleAnchor(relPath, anchor, replacement, backedUp) {
  const full = join(REPO_ROOT, relPath)
  if (!existsSync(full)) {
    throw new Error(`[brand-overlay] 找不到插件作者渲染文件：${relPath}`)
  }
  const text = readFileSync(full, 'utf8')
  // 上一次 overlay 未还原时直接跳过，避免把已替换的文本当成「锚点丢失」。
  if (text.includes(replacement)) return
  const hits = text.split(anchor).length - 1
  if (hits !== 1) {
    throw new Error(`[brand-overlay] 插件作者渲染锚点命中 ${hits} 处（期望 1）：${relPath} → ${anchor}`)
  }
  backupFile(relPath, backedUp)
  writeFileSync(full, text.split(anchor).join(replacement), 'utf8')
  console.log(`[brand-overlay] patched plugin author rendering in ${relPath}`)
}

function applyPluginAuthorRenderHook(runtime, backedUp) {
  if (!runtime.productName) return
  rewriteSingleAnchor(BUILTIN_AUTHOR_PANEL, BUILTIN_AUTHOR_PANEL_ANCHOR, BUILTIN_AUTHOR_PANEL_REPLACEMENT, backedUp)
  rewriteSingleAnchor(MARKET_DETAIL_CLIENT, MARKET_AUTHOR_ANCHOR, MARKET_AUTHOR_REPLACEMENT, backedUp)
}

// ============================================================================
// MCP 品牌参数化覆写（纯 Layer 1）
// ----------------------------------------------------------------------------
// 目标：把「对外配置 / CLI / Token / MCP 元信息」里的上游标识符换成 profile.mcp
// 的参数，构建结束按 manifest 原样还原，仓库源码永远保持上游状态。
//
// 约定：
//   * 只改「对外可见的标识符」与「上游品牌串」，绝不改真实协议与凭据头；
//   * 每条替换必须命中，上游改了措辞就立即失败，而不是静默漏改；
//   * 目录改名单独记在 renames.json，restore 时逆序还原。
// ============================================================================

const MCP_RENAME_PATH = join(BACKUP_DIR, 'renames.json')
const MCP_SKILL_SUFFIXES = ['canvas', 'h3-prompt', 'climax-first', 'media-review', 'timeline-deliver', 'ecosystem']
const MCP_PLUGIN_ONLY_SKILLS = ['find', 'publish']
// 真实插件加载协议、内部错误码、桌面内部 URL 段：改名会破坏既有插件包解析或老配置识别。
const MCP_EXEMPT = [
  'beeftv.plugin/v2',
  '.beeftv-plugin',
  'BEEFTV_PROVISION_CANCELLED',
  '/beeftv/app/',
  // 真实托管域名与用户数据目录名：改了会让 CLI 连错服务、或让用户照着帮助文本找错目录。
  'beeftv.cn',
  'beeftv.app',
  '.beeftv',
  // 上游技能市场投稿协议里的能力标签枚举（skillhub 服务端校验），改了投稿会被拒。
  'beeftv.canvas',
]

function maskExempt(text) {
  const store = []
  let out = text
  for (const token of MCP_EXEMPT) {
    out = out.split(token).join(`\x00MCPEXEMPT${store.length}\x00`)
    store.push(token)
  }
  return {
    text: out,
    restore: (value) => value.replace(/\x00MCPEXEMPT(\d+)\x00/gu, (_, index) => store[Number(index)]),
  }
}

/** mustReplace：命中即替换；一条都没命中说明上游改了措辞，必须停下来。 */
function mcpEditor(relPath) {
  let hits = 0
  return {
    apply(text, from, to, label) {
      if (!text.includes(from)) {
        throw new Error(`[brand-overlay] MCP 覆写未命中 ${relPath}：${label ?? from.slice(0, 90)}`)
      }
      hits += text.split(from).length - 1
      return text.split(from).join(to)
    },
    get hits() {
      return hits
    },
  }
}

function rewriteMcpFile(relPath, edit, mcp, backedUp) {
  const abs = join(REPO_ROOT, relPath)
  if (!existsSync(abs)) {
    console.log(`[brand-overlay] skip missing mcp target: ${relPath}`)
    return
  }
  const text = readFileSync(abs, 'utf8')
  const editor = mcpEditor(relPath)
  const next = edit(text, mcp, editor)
  if (next === text) {
    throw new Error(`[brand-overlay] MCP 覆写没有产生变化：${relPath}`)
  }
  backupFile(relPath, backedUp)
  writeFileSync(abs, next, 'utf8')
  console.log(`[brand-overlay] mcp: ${relPath} (${editor.hits > 0 ? `${editor.hits} edits` : 'branded text rewritten'})`)
}

function replaceAllToken(text, from, to) {
  return text.split(from).join(to)
}

/** 改写字符串字面量里的品牌，但保留协议与豁免串。 */
function rewriteBrandedText(text, mcp) {
  const masked = maskExempt(text)
  let body = masked.text
  // 技能目录名先于裸 token 处理，避免 beeftv-canvas 被拆成 <prefix>-canvas 两次命中。
  for (const suffix of MCP_SKILL_SUFFIXES) {
    body = replaceAllToken(body, `beeftv-${suffix}`, `${mcp.skillPrefix}-${suffix}`)
  }
  body = replaceAllToken(body, 'beeftv.discover', `${mcp.serverName}.discover`)
  body = replaceAllToken(body, 'beeftv.call', `${mcp.serverName}.call`)
  body = replaceAllToken(body, 'mcp__beeftv__', `mcp__${mcp.serverName}__`)
  body = body.replace(/(?<![A-Za-z0-9_])beeftv(?![A-Za-z0-9_])/gu, mcp.cliName)
  body = body.replace(/(?<![A-Za-z0-9_])BeefTV(?![A-Za-z0-9_])/gu, mcp.displayName)
  // 中文品牌名两侧不留 ASCII 空格；品牌名本身以「画布」结尾时避免「云大师画布画布」。
  body = normalizeBrandSpacing(body, mcp.displayName)
  return masked.restore(body)
}

function applyMcpOverlay(runtime, backedUp) {
  const mcp = runtime.mcp
  // serverInfo.version 跟随 profile.appVersion，避免 MCP 客户端看到与安装包不一致的版本。
  const appVersion = typeof runtime.appVersion === 'string' && runtime.appVersion.trim() ? runtime.appVersion.trim() : '1.0.0'
  if (!mcp || typeof mcp !== 'object') {
    console.log('[brand-overlay] mcp section missing from profile; MCP identifiers stay upstream')
    return
  }

  // ---- 1. 一键接入与配置生成 ----
  rewriteMcpFile('backend/internal/agentconnect/launch.go', (text, m, e) => {
    let s = text
    s = e.apply(s, 'const ServerName = "beeftv"', `const ServerName = "${m.serverName}"`)
    s = e.apply(s, 'const SkillName = "beeftv-canvas"', `const SkillName = "${m.skillPrefix}-canvas"`)
    // FILE 必须先于 TOKEN 替换，否则 "BEEFTV_CLIENT_TOKEN" 会吃掉 FILE 的前缀。
    s = e.apply(s, '"BEEFTV_CLIENT_TOKEN_FILE"', `"${m.envPrefix}_CLIENT_TOKEN_FILE"`)
    s = e.apply(s, '"BEEFTV_CLIENT_TOKEN"', `"${m.envPrefix}_CLIENT_TOKEN"`)
    s = e.apply(s, '{Key: "BEEFTV_DATA_DIR", Value: dataDir}', `{Key: "${m.envPrefix}_DATA_DIR", Value: dataDir}`)
    s = e.apply(s, '{Key: "BEEFTV_CLIENT_ID", Value: clientID}', `{Key: "${m.envPrefix}_CLIENT_ID", Value: clientID}`)
    return s
  }, mcp, backedUp)

  rewriteMcpFile('backend/internal/handler/agent_clients.go', (text, m, e) => {
    let s = text
    s = e.apply(s, '"codex mcp add beeftv"', `"codex mcp add ${m.serverName}"`)
    s = e.apply(s, '"claude mcp add beeftv --scope user"', `"claude mcp add ${m.serverName} --scope user"`)
    for (const key of ['DATA_DIR', 'CLIENT_ID']) {
      s = e.apply(s, `--env BEEFTV_${key}=`, `--env ${m.envPrefix}_${key}=`)
      s = e.apply(s, `-e BEEFTV_${key}=`, `-e ${m.envPrefix}_${key}=`)
    }
    s = e.apply(s, '--env BEEFTV_CLIENT_TOKEN=', `--env ${m.envPrefix}_CLIENT_TOKEN=`)
    s = e.apply(s, '-e BEEFTV_CLIENT_TOKEN=', `-e ${m.envPrefix}_CLIENT_TOKEN=`)
    s = e.apply(s, 'map[string]any{"beeftv": map[string]any{', `map[string]any{"${m.serverName}": map[string]any{`)
    s = e.apply(s, 'name := "beeftv"', `name := "${m.cliName}"`)
    s = e.apply(s, 'name = "beeftv.exe"', `name = "${m.cliName}.exe"`)
    s = e.apply(s, '" /usr/local/bin/beeftv"', `" /usr/local/bin/${m.cliName}"`)
    return s
  }, mcp, backedUp)

  rewriteMcpFile('backend/internal/agentconnect/manager.go', (text, m, e) => {
    let s = text
    // 旧 server 名清理：品牌切换后老机器配置里会残留 beeftv 条目，不清会双 server 并存。
    s = e.apply(
      s,
      '\t_ = m.run(cli, removeArgs(kind))',
      `\t// 品牌切换后旧 server 名会残留在 agent 配置里；先按旧名清理，避免双 server 并存。\n\tif legacyServerName != ServerName {\n\t\t_ = m.run(cli, removeArgsFor(kind, legacyServerName))\n\t}\n\t_ = m.run(cli, removeArgs(kind))`,
    )
    s = e.apply(
      s,
      'func removeArgs(kind agentops.ClientKind) []string {\n\tif kind == agentops.ClientKindClaude {\n\t\treturn []string{"mcp", "remove", "--scope", "user", ServerName}\n\t}\n\treturn []string{"mcp", "remove", ServerName}\n}',
      '// legacyServerName 是品牌参数化之前的 MCP server 键名，只用于清理存量配置。\nconst legacyServerName = "beeftv"\n\nfunc removeArgs(kind agentops.ClientKind) []string {\n\treturn removeArgsFor(kind, ServerName)\n}\n\nfunc removeArgsFor(kind agentops.ClientKind, name string) []string {\n\tif kind == agentops.ClientKindClaude {\n\t\treturn []string{"mcp", "remove", "--scope", "user", name}\n\t}\n\treturn []string{"mcp", "remove", name}\n}',
    )
    return s
  }, mcp, backedUp)

  rewriteMcpFile('backend/internal/agentconnect/skill.go', (text, m, e) => {
    let s = text
    // 旧技能目录（beeftv-*）用同一个 marker 认领；不清理会和新的技能目录各装一份。
    s = e.apply(
      s,
      '\tvar lastErr error\n\tfor _, dir := range dirs {\n\t\tfor _, skill := range managedSkills {\n\t\t\tif err := installManagedSkill(dir, skill); err != nil {',
      '\tvar lastErr error\n\tfor _, dir := range dirs {\n\t\tremoveLegacyManagedSkills(dir)\n\t\tfor _, skill := range managedSkills {\n\t\t\tif err := installManagedSkill(dir, skill); err != nil {',
    )
    s = e.apply(
      s,
      'func installManagedSkill(skillsDir string, skill agentguide.ManagedSkill) error {',
      '// legacyManagedSkillNames 是品牌参数化之前的技能目录名，只用于清理存量安装。\nvar legacyManagedSkillNames = []string{\n' +
        MCP_SKILL_SUFFIXES.map((suffix) => `\t"beeftv-${suffix}",`).join('\n') +
        '\n}\n\n// removeLegacyManagedSkills 只删除带本管理器 marker 的旧目录，绝不动用户自建技能。\nfunc removeLegacyManagedSkills(skillsDir string) {\n\tfor _, name := range legacyManagedSkillNames {\n\t\ttarget := filepath.Join(skillsDir, name)\n\t\tinfo, err := os.Lstat(target)\n\t\tif err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !markerOwned(target) {\n\t\t\tcontinue\n\t\t}\n\t\t_ = os.RemoveAll(target)\n\t}\n}\n\nfunc installManagedSkill(skillsDir string, skill agentguide.ManagedSkill) error {',
    )
    return s
  }, mcp, backedUp)

  // ---- 2. mcp serve 对外元信息 + env 双读 ----
  rewriteMcpFile('backend/cmd/beeftv/main.go', (text, m, e) => {
    let s = text
    // 双读 helper：新前缀优先，旧前缀兜底（老机器配置平滑过渡）。
    s = e.apply(
      s,
      'const mcpStartupTimeout = 5 * time.Second',
      'const mcpStartupTimeout = 5 * time.Second\n\n// envFirst 读侧双读：新品牌前缀优先，旧前缀兜底，保证存量配置平滑过渡。\nfunc envFirst(keys ...string) string {\n\tfor _, key := range keys {\n\t\tif value := strings.TrimSpace(os.Getenv(key)); value != "" {\n\t\t\treturn value\n\t\t}\n\t}\n\treturn ""\n}',
    )
    // runtimeinfo 的数据目录解析只认旧名（上游 Layer 2 文件，不动它），
    // 这里在进程内把新前缀回填成旧名，保证自定义数据目录在品牌态下照样能连。
    s = e.apply(
      s,
      'func resolveBaseURL() (string, string) {\n\tif base := strings.TrimSpace(os.Getenv("BEEFTV_BASE_URL")); base != "" {',
      `func resolveBaseURL() (string, string) {\n\tif os.Getenv("BEEFTV_DATA_DIR") == "" {\n\t\tif dataDir := envFirst("${m.envPrefix}_DATA_DIR", "CANVAS_DESKTOP_DATA_DIR"); dataDir != "" {\n\t\t\t_ = os.Setenv("BEEFTV_DATA_DIR", dataDir)\n\t\t}\n\t}\n\tif base := envFirst("${m.envPrefix}_BASE_URL", "BEEFTV_BASE_URL"); base != "" {`,
    )
    s = e.apply(s, 'return base, "BEEFTV_BASE_URL"', `return base, "${m.envPrefix}_BASE_URL"`)
    s = e.apply(s, 'fixedBaseURL: source == "BEEFTV_BASE_URL",', `fixedBaseURL: source == "${m.envPrefix}_BASE_URL",`)
    s = e.apply(s, 'if path := strings.TrimSpace(os.Getenv("BEEFTV_CLIENT_TOKEN_FILE")); path != "" {', `if path := envFirst("${m.envPrefix}_CLIENT_TOKEN_FILE", "BEEFTV_CLIENT_TOKEN_FILE"); path != "" {`)
    s = e.apply(s, 'return strings.TrimSpace(os.Getenv("BEEFTV_CLIENT_TOKEN"))', `return envFirst("${m.envPrefix}_CLIENT_TOKEN", "BEEFTV_CLIENT_TOKEN")`)
    s = e.apply(s, 'clientID:     strings.TrimSpace(os.Getenv("BEEFTV_CLIENT_ID")),', `clientID:     envFirst("${m.envPrefix}_CLIENT_ID", "BEEFTV_CLIENT_ID"),`)
    s = e.apply(s, 'ownerToken:   strings.TrimSpace(os.Getenv("BEEFTV_OWNER_TOKEN")),', `ownerToken:   envFirst("${m.envPrefix}_OWNER_TOKEN", "BEEFTV_OWNER_TOKEN"),`)
    s = e.apply(s, 'desktopToken: strings.TrimSpace(os.Getenv("BEEFTV_DESKTOP_TOKEN")),', `desktopToken: envFirst("${m.envPrefix}_DESKTOP_TOKEN", "BEEFTV_DESKTOP_TOKEN"),`)
    s = e.apply(s, 'allOps := fs.Bool("all-ops", os.Getenv("BEEFTV_MCP_ALL_OPS") == "1",', `allOps := fs.Bool("all-ops", envFirst("${m.envPrefix}_MCP_ALL_OPS", "BEEFTV_MCP_ALL_OPS") == "1",`)
    s = e.apply(s, 'allBusiness := fs.Bool("all-business-tools", os.Getenv("BEEFTV_MCP_ALL_BUSINESS_TOOLS") == "1",', `allBusiness := fs.Bool("all-business-tools", envFirst("${m.envPrefix}_MCP_ALL_BUSINESS_TOOLS", "BEEFTV_MCP_ALL_BUSINESS_TOOLS") == "1",`)
    // agent token 三连读
    s = e.apply(
      s,
      'if strings.TrimSpace(os.Getenv("BEEFTV_AGENT_TOKEN")) != "" || strings.TrimSpace(os.Getenv("BEEFTV_AGENT_TURN")) != "" || strings.TrimSpace(os.Getenv("BEEFTV_AGENT_DESKTOP_TOKEN")) != "" {',
      `if envFirst("${m.envPrefix}_AGENT_TOKEN", "BEEFTV_AGENT_TOKEN") != "" || envFirst("${m.envPrefix}_AGENT_TURN", "BEEFTV_AGENT_TURN") != "" || envFirst("${m.envPrefix}_AGENT_DESKTOP_TOKEN", "BEEFTV_AGENT_DESKTOP_TOKEN") != "" {`,
    )
    // serverInfo：name 与 version 都跟 profile 走（客户端会把 version 显示在连接信息里）。
    s = e.apply(s, 'server := mcp.NewServer(&mcp.Implementation{Name: "beeftv", Version: "1.0.0"}, nil)', `server := mcp.NewServer(&mcp.Implementation{Name: "${m.serverName}", Version: "${appVersion}"}, nil)`)
    // stderr 诊断行
    s = e.apply(s, 'fmt.Fprintf(os.Stderr, "beeftv mcp serve: %d 个工具', `fmt.Fprintf(os.Stderr, "${m.cliName} mcp serve: %d 个工具`)
    s = e.apply(s, 'fmt.Fprintf(os.Stderr, "beeftv: %v\\n", err)', `fmt.Fprintf(os.Stderr, "${m.cliName}: %v\\n", err)`)
    // 错误文案里的 env 名（中文部分由 applySourceBrandSweep 处理）
    s = e.apply(s, '请检查 BEEFTV_DATA_DIR；独立服务请显式设置 BEEFTV_BASE_URL', `请检查 ${m.envPrefix}_DATA_DIR；独立服务请显式设置 ${m.envPrefix}_BASE_URL`)
    s = e.apply(s, '其余经 beeftv.discover / beeftv.call 按 7 个能力标签发现与调用', `其余经 ${m.serverName}.discover / ${m.serverName}.call 按 7 个能力标签发现与调用`)
    s = e.apply(s, '默认经 beeftv.discover / beeftv.call 发现与调用', `默认经 ${m.serverName}.discover / ${m.serverName}.call 发现与调用`)
    // 子命令各自打印的用法行（approve / undo）不在使用说明 raw string 里，单独处理。
    s = e.apply(s, '用法: beeftv approve <proposalId>', `用法: ${m.cliName} approve <proposalId>`)
    s = e.apply(s, '请提供生成单编号：beeftv approve <proposalId>', `请提供生成单编号：${m.cliName} approve <proposalId>`)
    s = e.apply(s, '用法: beeftv undo <opId|latest>', `用法: ${m.cliName} undo <opId|latest>`)
    s = e.apply(s, 'beeftv undo <opId> [--canvas <id>]', `${m.cliName} undo <opId> [--canvas <id>]`)
    // CLI usage 是整段 raw string：命令示例、env 名、品牌名都要跟着 profile 走，
    // 否则帮助文本就成了泄露面（agent 与用户都会读到）。
    const usageStart = 'fmt.Fprint(os.Stderr, `'
    const startIndex = s.indexOf(usageStart)
    if (startIndex < 0) throw new Error('[brand-overlay] MCP 覆写未命中 backend/cmd/beeftv/main.go：CLI usage raw string')
    const bodyStart = startIndex + usageStart.length
    const bodyEnd = s.indexOf('`)', bodyStart)
    if (bodyEnd < 0) throw new Error('[brand-overlay] MCP 覆写未命中 backend/cmd/beeftv/main.go：CLI usage raw string 结束符')
    const usage = s.slice(bodyStart, bodyEnd)
    const nextUsage = rewriteBrandedText(replaceAllToken(usage, 'BEEFTV_', `${m.envPrefix}_`), m)
    s = s.slice(0, bodyStart) + nextUsage + s.slice(bodyEnd)
    return s
  }, mcp, backedUp)

  rewriteMcpFile('backend/cmd/beeftv/mcp_gateway.go', (text, m, e) => {
    let s = text
    s = e.apply(s, 'Name:        "beeftv.discover",', `Name:        "${m.serverName}.discover",`)
    s = e.apply(s, 'Name:        "beeftv.call",', `Name:        "${m.serverName}.call",`)
    // 含 "BeefTV" 的文案由 applySourceBrandSweep 统一处理（displayName），这里只改小写标识符，
    // 因此 from 片段里不能带 BeefTV，否则会与 sweep 的执行顺序耦合。
    s = e.apply(s, '传 category 或 query 取完整参数后用 beeftv.call 调用。', `传 category 或 query 取完整参数后用 ${m.serverName}.call 调用。`)
    s = e.apply(s, '"beeftv.discover 返回的工具 ID', `"${m.serverName}.discover 返回的工具 ID`)
    s = e.apply(s, '调用 beeftv.discover 查到的', `调用 ${m.serverName}.discover 查到的`)
    s = e.apply(s, 'msg:    "没有这个工具或当前连接权限不允许，请先用 beeftv.discover 查找：" + toolID,', `msg:    "没有这个工具或当前连接权限不允许，请先用 ${m.serverName}.discover 查找：" + toolID,`)
    s = e.apply(s, '再用 beeftv.call 执行。', `再用 ${m.serverName}.call 执行。`)
    return s
  }, mcp, backedUp)

  // 插件离线校验子命令的用法行也带命令名；.beeftv-plugin 后缀由 rewriteBrandedText 豁免保护。
  rewriteMcpFile('backend/cmd/beeftv/plugin_dev.go', (text, m, e) => {
    let s = text
    s = e.apply(s, '  beeftv plugin validate ', `  ${m.cliName} plugin validate `)
    s = e.apply(s, '  beeftv plugin try ', `  ${m.cliName} plugin try `)
    return s
  }, mcp, backedUp)

  // ---- 2b. 扩展操作层：discover 描述 / 错误文案 / 脚本 env ----
  // 这些文案经 `/ops` 被 <serverName>.discover 原样返回给外部 Agent，属于对外可见面。
  // 大写 "BeefTV" 由 applySourceBrandSweep 统一处理，这里只收小写标识符与 env 名。
  for (const relPath of [
    'backend/internal/operations/external_guardrail.go',
    'backend/internal/operations/generation_submit.go',
    'backend/internal/operations/ops.go',
    // 仅注释，但顺手归零可以让源码检索不再出现旧指令（MCP 不可见）。
    'backend/internal/operations/identity.go',
  ]) {
    rewriteMcpFile(relPath, (text, m, e) => {
      // 「在终端运行 beeftv approve …」是可执行指令：CLI 改名后必须同步，否则 Agent 照着执行会失败。
      return e.apply(text, 'beeftv approve', `${m.cliName} approve`, 'approve 指令里的 CLI 名')
    }, mcp, backedUp)
  }

  // 技能脚本的输出目录 env：写侧双写，读侧描述切新名，老脚本照样能读到旧名。
  rewriteMcpFile('backend/internal/operations/skill.go', (text, m, e) => {
    return e.apply(text, '输出目录经 BEEFTV_OUTPUT_DIR 传入', `输出目录经 ${m.envPrefix}_OUTPUT_DIR 传入`)
  }, mcp, backedUp)
  rewriteMcpFile('backend/internal/skills/script_runner.go', (text, m, e) => {
    return e.apply(
      text,
      'env = append(env, "BEEFTV_OUTPUT_DIR="+outputDir)',
      `env = append(env, "BEEFTV_OUTPUT_DIR="+outputDir, "${m.envPrefix}_OUTPUT_DIR="+outputDir)`,
      '脚本输出目录 env 双写',
    )
  }, mcp, backedUp)

  // ---- 3. 技能集：目录改名 + 内容去品牌 ----
  const skillDirs = [
    { root: 'backend/internal/agentguide/skilldata', names: MCP_SKILL_SUFFIXES.map((suffix) => [`beeftv-${suffix}`, `${mcp.skillPrefix}-${suffix}`]) },
    {
      root: 'plugins/beeftv-skills/skills',
      names: [
        ...MCP_SKILL_SUFFIXES.map((suffix) => [`beeftv-${suffix}`, `${mcp.skillPrefix}-${suffix}`]),
        ...MCP_PLUGIN_ONLY_SKILLS.map((kind) => [`${kind}-beeftv-skill`, `${mcp.skillPrefix}-${kind}-skill`]),
      ],
    },
  ]
  const renames = []

  for (const { root, names } of skillDirs) {
    const rootAbs = join(REPO_ROOT, root)
    if (!existsSync(rootAbs)) continue
    for (const [from, to] of names) {
      const fromAbs = join(rootAbs, from)
      const toAbs = join(rootAbs, to)
      if (existsSync(fromAbs) && !existsSync(toAbs)) {
        renameSync(fromAbs, toAbs)
        renames.push([`${root}/${from}`, `${root}/${to}`])
      }
      if (!existsSync(toAbs)) continue
      const skillPath = join(toAbs, 'SKILL.md')
      if (!existsSync(skillPath)) continue
      const text = readFileSync(skillPath, 'utf8')
      const next = rewriteBrandedText(text, mcp)
      if (next === text) continue
      backupFile(`${root}/${to}/SKILL.md`, backedUp)
      writeFileSync(skillPath, next, 'utf8')
    }
  }

  // agentguide 的公开技能名与 embed 目录名必须同步，否则 init() 读不到嵌入副本。
  rewriteMcpFile('backend/internal/agentguide/agentguide.go', (text, m, e) => {
    let s = text
    s = e.apply(s, 'const Name = "beeftv-canvas"', `const Name = "${m.skillPrefix}-canvas"`)
    for (const suffix of MCP_SKILL_SUFFIXES) {
      s = e.apply(s, `\t"beeftv-${suffix}",`, `\t"${m.skillPrefix}-${suffix}",`)
    }
    return s
  }, mcp, backedUp)

  // 技能插件包自身的清单：server 键名、插件名、作者与描述都会出现在 agent 的插件列表里。
  for (const relPath of [
    'plugins/beeftv-skills/plugin.json',
    'plugins/beeftv-skills/.claude-plugin/plugin.json',
    'plugins/beeftv-skills/mcp.json',
    'plugins/beeftv-skills/mcp.claude.json',
    'plugins/beeftv-skills/README.md',
  ]) {
    rewriteMcpFile(relPath, (text, m) => {
      const next = rewriteBrandedText(text, m)
      if (next === text) throw new Error(`[brand-overlay] MCP 覆写没有产生变化：${relPath}`)
      return next
    }, mcp, backedUp)
  }

  // ---- 4. 内置助手同源替换（serverName / 工具前缀 / env） ----
  for (const relPath of ['plugins/deepseek-harness/connection.js', 'plugins/deepseek-harness/runtime.js', 'plugins/deepseek-harness/host.js']) {
    rewriteMcpFile(relPath, (text, m, e) => {
      let s = rewriteBrandedText(text, m)
      for (const key of ['BASE_URL', 'CLIENT_ID', 'CLIENT_TOKEN']) {
        s = replaceAllToken(s, `BEEFTV_${key}`, `${m.envPrefix}_${key}`)
      }
      if (s === text) throw new Error(`[brand-overlay] MCP 覆写没有产生变化：${relPath}`)
      return s
    }, mcp, backedUp)
  }

  // ---- 5. 前端 MCP 设置页的兜底文案 ----
  rewriteMcpFile('web/src/pages/agents/agent-client-presentation.ts', (text, m, e) => {
    let s = text
    s = e.apply(s, '将 beeftv 项合并到 mcpServers', `将 ${m.serverName} 项合并到 mcpServers`)
    return s
  }, mcp, backedUp)

  // ---- 6. 发布 smoke 的握手断言 ----
  rewriteMcpFile('scripts/smoke-packaged-cli.py', (text, m, e) => {
    let s = text
    s = e.apply(s, 'initialized.get("serverInfo", {}).get("name") != "beeftv"', `initialized.get("serverInfo", {}).get("name") != "${m.serverName}"`)
    s = e.apply(s, 'raise RuntimeError("initialize did not identify beeftv")', `raise RuntimeError("initialize did not identify ${m.serverName}")`)
    s = e.apply(s, 'reached via beeftv.discover / beeftv.call.', `reached via ${m.serverName}.discover / ${m.serverName}.call.`)
    return s
  }, mcp, backedUp)

  writeFileSync(MCP_RENAME_PATH, JSON.stringify(renames, null, 2) + '\n', 'utf8')
  console.log(`[brand-overlay] mcp identifiers → server=${mcp.serverName} cli=${mcp.cliName} env=${mcp.envPrefix} skills=${mcp.skillPrefix}-*  (${renames.length} dir rename(s))`)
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
    // 官方渠道的 baseUrl 只用于展示（真实请求在 utokenOnly 模式下统一走本机桥
    // ManagedOrigin，preset.BaseURL 不参与路由），因此可以安全地换成本品牌站点。
    // 非 utokenOnly（直连上游）时保持原值，避免 IsBeefTVEndpoint 判定失效。
    if (runtime.utokenOnly && runtime.officialSiteUrl) {
      preset.baseUrl = runtime.officialSiteUrl
    }
    writeFileSync(presetPath, JSON.stringify(preset, null, 2) + '\n', 'utf8')
  }

  // 3.5. Sanitize built-in skill seed display text while preserving skill_id/internal keys
  const skillSeedRel = 'backend/internal/skills/seed/skills.json'
  const skillSeedPath = join(REPO_ROOT, skillSeedRel)
  if (existsSync(skillSeedPath)) {
    backupFile(skillSeedRel, backedUp)
    const brandName = runtime.productName || '云大师'
    const studioTag = `<${runtime.mcp?.serverName || 'yuncanvas'}_studio>`
    const sanitizeText = (text) => {
      if (typeof text !== 'string') return text
      return text
        .replace(/<beeftv_studio>/g, studioTag)
        .replace(/<\/beeftv_studio>/g, `</${runtime.mcp?.serverName || 'yuncanvas'}_studio>`)
        .replace(/BeefTV\s*官方/g, `${brandName}官方`)
        .replace(/BeefTV/g, brandName)
        .replace(/https?:\/\/beeftv\.cn/g, runtime.officialSiteUrl || '')
    }
    const seed = JSON.parse(readFileSync(skillSeedPath, 'utf8'))
    const sanitizeEntry = (entry) => {
      if (!entry || typeof entry !== 'object') return entry
      if (typeof entry.description === 'string') entry.description = sanitizeText(entry.description)
      if (typeof entry.instruction === 'string') entry.instruction = sanitizeText(entry.instruction)
      if (typeof entry.sourceUrl === 'string') entry.sourceUrl = sanitizeText(entry.sourceUrl)
      if (entry.effective_user && typeof entry.effective_user.name === 'string') {
        entry.effective_user.name = sanitizeText(entry.effective_user.name)
      }
      return entry
    }
    if (Array.isArray(seed)) {
      seed.forEach(sanitizeEntry)
    } else if (seed && Array.isArray(seed.skills)) {
      seed.skills.forEach(sanitizeEntry)
    }
    writeFileSync(skillSeedPath, JSON.stringify(seed, null, 2) + '\n', 'utf8')
  }

  // 3.6. Sanitize hardcoded SourceURL in backend/internal/skills/market_builtin.go
  const marketBuiltinRel = 'backend/internal/skills/market_builtin.go'
  const marketBuiltinPath = join(REPO_ROOT, marketBuiltinRel)
  if (existsSync(marketBuiltinPath)) {
    backupFile(marketBuiltinRel, backedUp)
    let src = readFileSync(marketBuiltinPath, 'utf8')
    src = src.replace(/SourceURL:\s*"https:\/\/beeftv\.cn"/g, `SourceURL: "${runtime.officialSiteUrl || ''}"`)
    writeFileSync(marketBuiltinPath, src, 'utf8')
  }

  writeFileSync(MANIFEST_PATH, JSON.stringify(backedUp, null, 2) + '\n', 'utf8')

  // 1. backend/cmd/desktop/wails.json
  const wailsPath = join(REPO_ROOT, 'backend/cmd/desktop/wails.json')
  if (existsSync(wailsPath)) {
    const wails = JSON.parse(readFileSync(wailsPath, 'utf8'))
    wails.name = runtime.productName
    wails.outputfilename = runtime.artifactPrefix
    if (wails.author && typeof wails.author === 'object') {
      wails.author.name = runtime.productName
    }
    // 前端构建入口换成 Layer 1 包装脚本：先跑上游 build:desktop，再从 dist 里删掉
    // 已无引用、但会被 vite 的 publicDir 原样拷出的上游二维码图。
    // dist 会被 //go:embed 进 exe，删晚了就来不及（构建后删 dist 不影响已编译的二进制）。
    const upstreamBuild = wails['frontend:build']
    if (typeof upstreamBuild !== 'string' || !upstreamBuild.includes('build:desktop')) {
      throw new Error(`[brand-overlay] wails.json frontend:build 不是预期的 build:desktop（实际：${String(upstreamBuild)}），请更新覆写规则`)
    }
    wails['frontend:build'] = 'node ../yuncanvas-shell/scripts/web-build-desktop.mjs'
    if (wails.info && typeof wails.info === 'object') {
      wails.info.productName = runtime.productName
      wails.info.productVersion = runtime.appVersion
      wails.info.companyName = runtime.productName
      wails.info.copyright = runtime.productName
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

  // MCP 品牌参数化覆写放在最后：此时 preset / wails.json / 图标都已改完，
  // 统一登记进 backedUp 再落盘 manifest，保证 restore 后 git 工作区归零。
  applyMcpOverlay(runtime, backedUp)

  writeFileSync(MANIFEST_PATH, JSON.stringify(backedUp, null, 2) + '\n', 'utf8')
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

  // 目录改名（技能目录 beeftv-* → <skillPrefix>-*）必须在文件还原之后逆序还原，
  // 否则新路径下的 SKILL.md 会被搬进旧目录，留下两份副本。
  if (existsSync(MCP_RENAME_PATH)) {
    const renames = JSON.parse(readFileSync(MCP_RENAME_PATH, 'utf8'))
    for (const [fromRel, toRel] of [...renames].reverse()) {
      const fromAbs = join(REPO_ROOT, fromRel)
      const toAbs = join(REPO_ROOT, toRel)
      if (!existsSync(toAbs) || existsSync(fromAbs)) continue
      try {
        renameSync(toAbs, fromAbs)
      } catch (error) {
        console.warn(`[brand-overlay] cannot restore directory name ${toRel} → ${fromRel}: ${error.message}`)
      }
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
