#!/usr/bin/env node
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const normalizeDrive = p => (process.platform === 'win32' ? p.replace(/^([a-z]):/, (_, d) => `${d.toUpperCase()}:`) : p)
const __dirname = normalizeDrive(dirname(fileURLToPath(import.meta.url)))
export const SHELL_ROOT = normalizeDrive(resolve(__dirname, '..'))
export const REPO_ROOT = normalizeDrive(resolve(SHELL_ROOT, '..'))
export const BUILD_DIR = join(SHELL_ROOT, '.yuncanvas-build')
export const RUNTIME_PATH = join(BUILD_DIR, 'yuncanvas-runtime.json')

const REQUIRED_STRINGS = [
  'env',
  'productName',
  'shortName',
  'appId',
  'protocolScheme',
  'artifactPrefix',
  'dataDirName',
  'runtimeDirName',
  'utokenBaseUrl',
  // 登录域名与业务域名分开声明：登录链路（浏览器授权页/换票）走 authBaseUrl，
  // 模型目录、媒体、额度、代理等业务接口走 apiBaseUrl。utokenBaseUrl 作为旧字段
  // 保留，语义等同 apiBaseUrl，供旧契约与 Layer 2 回退使用。
  'authBaseUrl',
  'apiBaseUrl',
]

// MCP 品牌标识：构建期由 brand-overlay 精确覆写源码里的上游标识符，因此必须是
// 可安全嵌入命令行 / JSON 键 / 环境变量名的稳定 slug。白牌分支（如 uyaogui）只改
// profile，不需要再动任何源码。
const MCP_STRING_FIELDS = ['serverName', 'cliName', 'skillPrefix', 'envPrefix', 'displayName']
const MCP_SLUG_PATTERN = /^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$/u
const MCP_ENV_PATTERN = /^[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)*$/u

function validateMcp(profileName, mcp) {
  if (mcp === undefined) return
  if (!mcp || typeof mcp !== 'object' || Array.isArray(mcp)) {
    throw new Error(`Profile ${profileName} has invalid mcp section`)
  }
  for (const key of MCP_STRING_FIELDS) {
    if (typeof mcp[key] !== 'string' || mcp[key].trim() === '') {
      throw new Error(`Profile ${profileName} mcp missing required string field: ${key}`)
    }
  }
  for (const key of ['serverName', 'cliName', 'skillPrefix']) {
    if (!MCP_SLUG_PATTERN.test(mcp[key])) {
      throw new Error(`Profile ${profileName} mcp.${key} must be a lowercase slug (a-z, 0-9, -): ${mcp[key]}`)
    }
  }
  if (!MCP_ENV_PATTERN.test(mcp.envPrefix)) {
    throw new Error(`Profile ${profileName} mcp.envPrefix must be UPPER_SNAKE: ${mcp.envPrefix}`)
  }
  // envPrefix 会拼成 YUNCANVAS_CLIENT_TOKEN 之类的变量名；下划线结尾会拼出双下划线。
  if (mcp.envPrefix.endsWith('_')) {
    throw new Error(`Profile ${profileName} mcp.envPrefix must not end with "_"`)
  }
  // serverName 直接进 MCP 键名与工具名前缀（<serverName>.discover），不能带点或斜杠。
  if (mcp.serverName.includes('.') || mcp.serverName.includes('/')) {
    throw new Error(`Profile ${profileName} mcp.serverName must not contain "." or "/"`)
  }
}

export function prepareBrand(profileName = 'dev') {
  const profilePath = join(SHELL_ROOT, 'profiles', `${profileName}.json`)
  const raw = JSON.parse(readFileSync(profilePath, 'utf8'))

  if (raw.version !== 1) {
    throw new Error(`Unsupported profile version: ${String(raw.version)}`)
  }
  for (const key of REQUIRED_STRINGS) {
    if (typeof raw[key] !== 'string' || raw[key].trim() === '') {
      throw new Error(`Profile ${profileName} missing required string field: ${key}`)
    }
  }
  if (typeof raw.insecure !== 'boolean' || typeof raw.utokenOnly !== 'boolean' || typeof raw.hideUpstreamLinks !== 'boolean') {
    throw new Error(`Profile ${profileName} has invalid boolean flags`)
  }
  validateMcp(profileName, raw.mcp)
  // 双域名一致性：旧字段 utokenBaseUrl 与 apiBaseUrl 必须指向同一个业务站点，
  // 否则「回退路径」和「显式路径」会打到不同后端，排查时极难发现。
  if (raw.utokenBaseUrl.replace(/\/+$/u, '') !== raw.apiBaseUrl.replace(/\/+$/u, '')) {
    throw new Error(
      `Profile ${profileName} utokenBaseUrl must equal apiBaseUrl (legacy alias), got: ${raw.utokenBaseUrl} vs ${raw.apiBaseUrl}`,
    )
  }
  if (raw.env === 'prod') {
    for (const key of ['utokenBaseUrl', 'authBaseUrl', 'apiBaseUrl']) {
      if (!raw[key].startsWith('https://')) {
        throw new Error(`prod profile requires https:// ${key}, got: ${raw[key]}`)
      }
    }
    if (raw.insecure !== false) {
      throw new Error('prod profile requires insecure === false')
    }
  }

  if (typeof raw.appVersion !== 'string' || raw.appVersion.trim() === '') {
    // 生产包必须显式声明版本：写死兜底会让安装包版本与更新源悄悄错位。
    if (raw.env === 'prod') {
      throw new Error(`Profile ${profileName} missing required appVersion (prod builds must declare it explicitly)`)
    }
    raw.appVersion = '0.0.0-dev'
  }

  mkdirSync(BUILD_DIR, { recursive: true })
  writeFileSync(RUNTIME_PATH, JSON.stringify(raw, null, 2) + '\n', 'utf8')
  return raw
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const idx = process.argv.indexOf('--profile')
  const profile = idx !== -1 && process.argv[idx + 1] ? process.argv[idx + 1] : 'dev'
  const runtime = prepareBrand(profile)
  console.log(`[prepare-brand] wrote ${RUNTIME_PATH} (env=${runtime.env}, authBaseUrl=${runtime.authBaseUrl}, apiBaseUrl=${runtime.apiBaseUrl})`)
}
