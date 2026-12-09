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
]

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
  if (raw.env === 'prod') {
    if (!raw.utokenBaseUrl.startsWith('https://')) {
      throw new Error(`prod profile requires https:// utokenBaseUrl, got: ${raw.utokenBaseUrl}`)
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
  console.log(`[prepare-brand] wrote ${RUNTIME_PATH} (env=${runtime.env}, utokenBaseUrl=${runtime.utokenBaseUrl})`)
}
