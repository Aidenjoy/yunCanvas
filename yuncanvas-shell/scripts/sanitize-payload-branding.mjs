#!/usr/bin/env node
/**
 * 打包产物（staging payload）品牌清洗 + 反扫（Layer 1）。
 *
 * 为什么放在「产物」而不是「仓库」：
 *   * `plugin-packages/` 有 70+ 个上游插件，manifest 的 `documentation` / `author`
 *     会直接渲染在插件中心的说明弹窗与作者字段里；直接改仓库文件会扩 Layer 2。
 *   * `agent-host/` 的 package.json / media-runtime README 会原样进安装目录，
 *     系统提示词与宿主脚本也会被用户/模型看到。
 * 因此统一在复制到 payload 之后、打安装包之前清洗副本，并立即反扫，
 * 保证「用户能看到的产物」零上游品牌，仓库保持可同步上游。
 *
 * 不动的部分：
 *   * 各插件 LICENSE：许可证归属（「源自影策 Open AI Canvas 社区」）是
 *     法律文本，由应用内「第三方许可与源码」页承接；README 会在插件详情里直接渲染，
 *     已纳入清洗与反扫，正文里的上游归属改成中性表述；
 *   * `replace(/BeefTV/g, …)` 与插件市场的 `UPSTREAM_REPO_PATTERN` 正则：用于筛选远端
 *     上游品牌/仓库地址，属于功能性代码；
 *   * `beeftv.plugin/v2|v3`、`.beeftv-plugin`、`@beeftv/plugin-sdk` 等协议/包名；
 *   * 本品牌自己的域名与标识（canvas.yundashi.com / YundashiCanvas / yuncanvas），
 *     这些是 yun 分支的合法品牌，不属于上游残留。
 *
 * 用法：node sanitize-payload-branding.mjs <payloadDir>
 */
import { existsSync, readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs'
import { basename, dirname, join, relative, sep } from 'node:path'
import { fileURLToPath } from 'node:url'

const SHELL_ROOT = dirname(dirname(fileURLToPath(import.meta.url)))
const REPO_ROOT = dirname(SHELL_ROOT)

const payloadDir = process.argv[2]
if (!payloadDir || !existsSync(payloadDir)) {
  console.error(`[sanitize-payload] 缺少有效的 payload 目录：${String(payloadDir)}`)
  process.exit(1)
}

const runtimePath = join(payloadDir, 'yuncanvas-runtime.json')
if (!existsSync(runtimePath)) {
  console.error(`[sanitize-payload] payload 里没有 yuncanvas-runtime.json：${runtimePath}`)
  process.exit(1)
}
const runtime = JSON.parse(readFileSync(runtimePath, 'utf8'))
const productName = String(runtime.productName || '').trim()
const artifactPrefix = String(runtime.artifactPrefix || '').trim()
if (!productName || !artifactPrefix) {
  console.error('[sanitize-payload] runtime contract 缺少 productName / artifactPrefix')
  process.exit(1)
}

// 上游贡献者署名：UI 只展示「社区贡献者」，完整归属仍在各包 README 与许可页。
const AUTHOR_REPLACEMENT = '社区贡献者'
const AUTHOR_PATTERNS = [
  /影策\s*\/\s*Open AI Canvas contributors/gu,
  /影策\s*\/\s*Open AI Canvas/gu,
  /BeefTV\s+Contributors/gu,
  /BeefTV\s+contributors/gu,
]
// 「本插件源自影策 Open AI Canvas 社区并由 BeefTV 适配维护」这类正文：
// 归属继续由 README/许可页承接，可见正文改成中性表述。
const UPSTREAM_COMMUNITY_PATTERNS = [[/影策\s*Open AI Canvas\s*社区/gu, '开源社区']]

const BRAND_TOKEN = /(?<![A-Za-z0-9_])BeefTV(?![A-Za-z0-9_])/gu

// 功能性代码/协议常量：清洗时必须原样保留，反扫时按同一口径豁免。
const PROTECTED_LITERALS = [
  'replace(/BeefTV/g',
  // 插件市场用它过滤上游仓库链接；保留正则原文，避免清洗后失去过滤能力。
  'Sunnyender-org|beeftv-plugins|glanderness|github\\.com\\/plugin-market(?:\\/|$)',
  // 渲染层作者兜底（brand-overlay.mjs 注入到内置插件面板与市场详情弹窗）。
  // 这三条 replace 的匹配串里必然写着上游品牌，属于功能性代码：
  // 不清洗它们会把注入代码改坏，不豁免又会被下面的反扫判成「我们自己写的规则」是残留。
  'replace(/影策\\s*\\/\\s*Open AI Canvas contributors/g',
  'replace(/BeefTV\\s+[Cc]ontributors/g',
  'replace(/\\bBeefTV\\b/g',
  'beeftv.plugin/v2',
  'beeftv.plugin/v3',
  '.beeftv-plugin',
  'beeftv.canvas',
  'beeftv.cn',
  'beeftv.app',
  'canvas.yundashi.com',
  'internal/beeftv',
  'X-BeefTV',
  'X-Beeftv',
  '@beeftv/plugin-sdk',
  'beeftv-agent-host',
  'BEEFTV_PROVISION_CANCELLED',
  'infinite-canvas/backend/internal/yundashi',
  'YUNCANVAS_RUNTIME_CONFIG',
  'yuncanvas-runtime.json',
]

const MASK = '\u0000'

function escapeRegExp(value) {
  return value.replace(/[.*+?^${}()|[\]\\]/gu, '\\$&')
}

// 用占位符把功能性字面量挖出来，替换完再原样放回。
// 注意必须保留原文：直接替换成空串会把 `replace(/BeefTV/g` 这类代码整段吃掉。
function protectLiterals(text) {
  const store = []
  const pattern = new RegExp(PROTECTED_LITERALS.map(escapeRegExp).join('|'), 'gu')
  let out = ''
  let last = 0
  let match
  while ((match = pattern.exec(text)) !== null) {
    out += text.slice(last, match.index) + `${MASK}${store.length}${MASK}`
    store.push(match[0])
    last = match.index + match[0].length
  }
  return { out: out + text.slice(last), store }
}

function restoreLiterals(text, store) {
  return text.replace(new RegExp(`${MASK}(\\d+)${MASK}`, 'gu'), (_, index) => store[Number(index)] ?? '')
}

// 中文品牌名要贴住中文正文（"该目录是 BeefTV 声明式…" → "该目录是云大师画布声明式…"）。
function tightenCjkSpacing(text, brand) {
  if (!/[\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff]/u.test(brand)) return text
  const escaped = escapeRegExp(brand)
  return text
    .replace(new RegExp(`([\\u3400-\\u4dbf\\u4e00-\\u9fff\\uf900-\ufaff])[ \\t]+${escaped}`, 'gu'), `$1${brand}`)
    .replace(new RegExp(`${escaped}[ \\t]+([\\u3400-\\u4dbf\\u4e00-\\u9fff\\uf900-\ufaff])`, 'gu'), `${brand}$1`)
}

function cleanText(text) {
  const { out, store } = protectLiterals(text)
  let next = out
  // 1. 打包后的 .app 路径必须跟着产物名走，不能换成中文产品名。
  next = next.split('BeefTV.app').join(`${artifactPrefix}.app`)
  // 2. 真正会发出去的 HTTP 头必须是 ASCII，用产物前缀。
  next = next.split('"User-Agent": "BeefTV"').join(`"User-Agent": "${artifactPrefix}"`)
  // 3. 社区归属正文先中性化，再处理作者署名。
  for (const [pattern, replacement] of UPSTREAM_COMMUNITY_PATTERNS) next = next.replace(pattern, replacement)
  for (const pattern of AUTHOR_PATTERNS) next = next.replace(pattern, AUTHOR_REPLACEMENT)
  // 3.5 上游插件仓库地址中性化（README / registry / 客户端兜底里都可能直接出现）。
  next = next.split('Sunnyender-org/beeftv-plugins').join('plugin-market')
  // 3.6 上游媒体归档/发行页地址改为自有发布域；版本、校验值与许可证元数据保持不变。
  const releaseBase = String(runtime.canvasBaseUrl || '').trim().replace(/\/+$/u, '')
  if (releaseBase) {
    next = next.split('https://github.com/glanderness/BeefTV').join(releaseBase)
    next = next.split(`https://github.com/glanderness/${productName}`).join(releaseBase)
    next = next.split('https://github.com/glanderness').join(releaseBase)
  }
  // 4. 其余独立出现的品牌名（注释、文案、展示名）换成本产品名。
  next = next.replace(BRAND_TOKEN, productName)
  return restoreLiterals(tightenCjkSpacing(next, productName), store)
}

// 只拦上游品牌与上游专属标识：BeefTV / 影策 / Open AI Canvas / Sunnyender / glanderness 等。
// 本品牌（云大师 / Yundashi / yuncanvas / canvas.yundashi.com）在 yun 分支是合法内容，
// 绝不能出现在禁词表里，否则会把自己的产物判成残留。
const SCAN_PATTERNS = [
  /(?<![A-Za-z0-9_])BeefTV(?![A-Za-z0-9_])/gu,
  /影策/gu,
  /Open AI Canvas/gu,
  /Sunnyender-org/gu,
  /glanderness/gu,
  /beeftv-plugin-example/gu,
  /BEEF CREATIVE/gu,
  /(?<![A-Za-z0-9_-])beeftv-media(?![A-Za-z0-9_-])/gu,
]

function brandHits(text) {
  const masked = protectLiterals(text).out
  const hits = []
  for (const pattern of SCAN_PATTERNS) {
    pattern.lastIndex = 0
    let match
    while ((match = pattern.exec(masked)) !== null) {
      hits.push(masked.slice(Math.max(0, match.index - 30), match.index + 30).replace(/\s+/gu, ' '))
      if (hits.length >= 5) return hits
    }
  }
  return hits
}

const TEXT_EXT = /\.(?:json|mjs|js|cjs|ts|md|txt|yml|yaml|toml)$/u
// node_modules 是第三方依赖；runtime/media-runtime 是二进制与上游许可文本。
const SKIP_DIRS = new Set(['node_modules', 'runtime', 'media-runtime', 'licenses', 'dist'])
// 许可证文本保留上游归属，不属于 UI 泄露；README 会被插件详情渲染，必须纳入清洗与反扫。
const SKIP_FILES = /^(?:license.*|changelog\.md)$/iu

// 内置插件清单的 author 会直接显示在「设置 → 内置插件 → 插件信息 → 作者」。
// 泛化反扫已经能命中 BeefTV/影策，这里再按清单字段单独断言一次：
// 清洗后只要还有 author 带上游品牌，就失败并指出具体清单，避免又出现
// 「描述已替换、作者还是 BeefTV」这种只改了一半的情况。
const PLUGIN_MANIFEST_FILE = /^(?:package\.json|manifest\.json|registry\.json)$/u
const PLUGIN_AUTHOR_VALUE_PATTERNS = [
  /"author"\s*:\s*"((?:[^"\\]|\\.)*)"/gu,
  /"author"\s*:\s*\{[^{}]*?"name"\s*:\s*"((?:[^"\\]|\\.)*)"/gu,
]
const UPSTREAM_AUTHOR_BRAND = /(?<![A-Za-z0-9_])(?:BeefTV|影策|Open AI Canvas)(?![A-Za-z0-9_])/u

function checkPluginManifestAuthors(dir) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name)
    if (entry.isDirectory()) {
      if (entry.name === 'node_modules') continue
      checkPluginManifestAuthors(full)
      continue
    }
    if (!PLUGIN_MANIFEST_FILE.test(entry.name)) continue
    const text = readFileSync(full, 'utf8')
    const values = []
    for (const pattern of PLUGIN_AUTHOR_VALUE_PATTERNS) {
      pattern.lastIndex = 0
      let match
      while ((match = pattern.exec(text)) !== null) values.push(match[1])
    }
    for (const value of values) {
      if (!UPSTREAM_AUTHOR_BRAND.test(value)) continue
      problems.push(`${relative(payloadDir, full).split(sep).join('/')}: 内置插件 author 仍含上游品牌「${value}」`)
      break
    }
  }
}

const touched = []
const problems = []
let scanned = 0

function processFile(file, { clean }) {
  const raw = readFileSync(file, 'utf8')
  let text = raw
  if (clean) {
    text = cleanText(raw)
    if (text !== raw) {
      // JSON 文件写完必须是合法 JSON，避免清洗把结构改坏。
      if (file.endsWith('.json')) JSON.parse(text)
      writeFileSync(file, text, 'utf8')
      touched.push(relative(payloadDir, file).split(sep).join('/'))
    }
  }
  scanned++
  const hits = brandHits(text)
  if (hits.length > 0) problems.push(`${relative(payloadDir, file).split(sep).join('/')}: ${hits[0]}`)
}

function walk(dir, { clean }) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name)
    if (entry.isDirectory()) {
      if (SKIP_DIRS.has(entry.name)) continue
      walk(full, { clean })
      continue
    }
    if (!TEXT_EXT.test(entry.name) || SKIP_FILES.test(entry.name)) continue
    processFile(full, { clean })
  }
}

// 1. 插件包：manifest / package.json / registry.json / client 代码 / docs
const pluginRoot = join(payloadDir, 'plugin-packages')
if (existsSync(pluginRoot)) {
  walk(pluginRoot, { clean: true })
  checkPluginManifestAuthors(pluginRoot)
}

// 2. 内置助手宿主：package.json、顶层脚本、extensions、media-runtime 说明。
//    media-runtime 是 Windows 专属目录，macOS 包里不存在——必须存在才处理。
const agentHost = join(payloadDir, 'agent-host')
if (existsSync(agentHost)) {
  walk(agentHost, { clean: true })
  for (const rel of ['media-runtime/README.txt', 'media-runtime/manifest.json']) {
    const file = join(agentHost, rel)
    if (existsSync(file)) processFile(file, { clean: true })
  }
}

// 3. 路径泄露断言：-trimpath 生效后产物里不应再有本机源码路径片段。
//    Windows 是 PE，macOS 是 Mach-O；两种格式里的字符串都是 ASCII/UTF-16，
//    因此 utf8 + utf16le 双读对两个平台都成立，不需要按平台分支。
const repoName = basename(REPO_ROOT)
const parentName = basename(dirname(REPO_ROOT))
const binaries = []
for (const candidate of [
  join(payloadDir, `${artifactPrefix}.exe`),
  join(payloadDir, 'cli', `${runtime.mcp?.cliName ?? 'cli'}.exe`),
  join(payloadDir, artifactPrefix),
  join(payloadDir, 'cli', runtime.mcp?.cliName ?? 'cli'),
]) {
  // 只做文件级检查：.app 是目录，跳过即可（其内部二进制由 run.mjs 的门禁覆盖）。
  if (existsSync(candidate) && statSync(candidate).isFile()) binaries.push(candidate)
}
for (const binary of binaries) {
  const bytes = readFileSync(binary)
  const utf8 = bytes.toString('utf8')
  const utf16 = bytes.toString('utf16le')
  for (const needle of [repoName, parentName].filter((name) => name && name.length >= 3)) {
    if (utf8.includes(needle) || utf16.includes(needle)) {
      problems.push(`${relative(payloadDir, binary).split(sep).join('/')}: 含本机源码路径 "${needle}"（缺少 -trimpath）`)
    }
  }
}

if (problems.length > 0) {
  console.error(`[sanitize-payload] 产物仍有品牌/路径泄露（${problems.length} 处，扫描 ${scanned} 个文本文件）：`)
  for (const problem of problems.slice(0, 20)) console.error('  -', problem)
  process.exit(1)
}

console.log(
  `[sanitize-payload] OK：清洗 ${touched.length} 个文件，反扫 ${scanned} 个文本文件 + ${binaries.length} 个二进制，零上游品牌零路径`,
)
