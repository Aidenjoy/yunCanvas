#!/usr/bin/env node
import { createHash } from 'node:crypto'
import { cpSync, existsSync, mkdirSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { spawnSync } from 'node:child_process'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { BUILD_DIR, prepareBrand, REPO_ROOT, RUNTIME_PATH } from './prepare-brand.mjs'

const __dirname = dirname(fileURLToPath(import.meta.url))
const SHELL_ROOT = resolve(__dirname, '..')

function findInDir(baseDir, targetName, maxDepth = 4) {
  if (!baseDir || !existsSync(baseDir) || maxDepth < 0) return null
  const lower = targetName.toLowerCase()
  let entries
  try {
    entries = readdirSync(baseDir, { withFileTypes: true })
  } catch {
    return null
  }
  for (const e of entries) {
    if (e.isFile() && e.name.toLowerCase() === lower) {
      return join(baseDir, e.name)
    }
  }
  for (const e of entries) {
    if (e.isDirectory()) {
      const found = findInDir(join(baseDir, e.name), targetName, maxDepth - 1)
      if (found) return found
    }
  }
  return null
}

function findMakensis() {
  const ebCache = process.env.LOCALAPPDATA ? join(process.env.LOCALAPPDATA, 'electron-builder', 'Cache') : ''
  const direct = [
    process.env.NSIS_MAKENSIS,
    process.env.MAKENSIS_PATH,
    join(REPO_ROOT, '.local', 'tools', 'nsis', 'makensis.exe'),
    'C:\\Program Files (x86)\\NSIS\\makensis.exe',
    'C:\\Program Files\\NSIS\\makensis.exe',
  ].filter(Boolean)
  for (const c of direct) {
    if (existsSync(c)) return c
  }
  const probe = spawnSync('makensis', ['/VERSION'], { stdio: 'ignore', shell: process.platform === 'win32' })
  if (probe.status === 0) return 'makensis'
  if (ebCache) {
    const found = findInDir(ebCache, 'makensis.exe', 4)
    if (found) return found
  }
  return null
}

function findRcedit() {
  if (process.env.RCEDIT_PATH && existsSync(process.env.RCEDIT_PATH)) return process.env.RCEDIT_PATH
  const ebCache = process.env.LOCALAPPDATA ? join(process.env.LOCALAPPDATA, 'electron-builder', 'Cache', 'winCodeSign') : ''
  return findInDir(ebCache, 'rcedit-x64.exe', 3)
}

function readArg(flag) {
  const idx = process.argv.indexOf(flag)
  return idx !== -1 && process.argv[idx + 1] ? process.argv[idx + 1] : undefined
}

const envName = readArg('--profile') ?? readArg('--env') ?? 'prod'
const runtime = prepareBrand(envName)
const version = runtime.appVersion || '1.0.0'

const exePath = join(REPO_ROOT, 'backend', 'cmd', 'desktop', 'build', 'bin', `${runtime.artifactPrefix}.exe`)
if (!existsSync(exePath)) {
  console.error(`[package-win-installer] missing executable: ${exePath}`)
  console.error('Run `npm run yuncanvas:build:win` first (or `npm run yuncanvas:dist:win`, which builds then packages).')
  process.exit(1)
}

const payloadDir = join(BUILD_DIR, 'win-payload')
rmSync(payloadDir, { recursive: true, force: true })
mkdirSync(payloadDir, { recursive: true })

const stagedExe = join(payloadDir, `${runtime.artifactPrefix}.exe`)
cpSync(exePath, stagedExe)
cpSync(RUNTIME_PATH, join(payloadDir, 'yuncanvas-runtime.json'))
cpSync(join(REPO_ROOT, 'plugin-packages'), join(payloadDir, 'plugin-packages'), { recursive: true })

const rcedit = findRcedit()
if (rcedit) {
  const iconPath = join(SHELL_ROOT, 'assets', 'icon.ico')
  const ver4 = /^\d+\.\d+\.\d+$/.test(version) ? `${version}.0` : version
  const rcArgs = [
    stagedExe,
    ...(existsSync(iconPath) ? ['--set-icon', iconPath] : []),
    '--set-file-version', ver4,
    '--set-product-version', ver4,
    '--set-version-string', 'ProductName', runtime.productName,
    '--set-version-string', 'FileDescription', runtime.productName,
    '--set-version-string', 'CompanyName', runtime.productName,
  ]
  const rcRes = spawnSync(rcedit, rcArgs, { stdio: 'inherit', shell: false })
  if (rcRes.status !== 0) {
    console.error(`[package-win-installer] rcedit failed with exit code ${rcRes.status}`)
    process.exit(rcRes.status ?? 1)
  }
  console.log(`[package-win-installer] applied VersionInfo & icon via ${rcedit}`)
} else {
  console.warn('[package-win-installer] rcedit-x64.exe not found; skipping VersionInfo injection')
}

const rootFilesPath = join(BUILD_DIR, 'win-root-files.txt')
writeFileSync(rootFilesPath, readdirSync(payloadDir).sort().join('\n') + '\n', 'utf8')
console.log(`[package-win-installer] assembled payload at ${payloadDir}`)

const makensis = findMakensis()
if (!makensis) {
  console.error('[package-win-installer] makensis.exe not found.')
  process.exit(1)
}

const installerPrefix = runtime.installerPrefix || runtime.protocolScheme || runtime.artifactPrefix
const outExe = join(BUILD_DIR, `${installerPrefix}-${version}-x64-Setup.exe`)
const nsiScript = join(SHELL_ROOT, 'installers', 'windows.nsi')
const iconPath = join(SHELL_ROOT, 'assets', 'icon.ico')
console.log(`[package-win-installer] compiling NSIS via ${makensis}`)
const res = spawnSync(
  makensis,
  [`/DVERSION=${version}`, `/DPAYLOAD=${payloadDir}`, `/DROOTFILES=${rootFilesPath}`, `/DOUTPUT=${outExe}`, `/DICON=${iconPath}`, nsiScript],
  { stdio: 'inherit', shell: false },
)
if (res.status !== 0) {
  process.exit(res.status ?? 1)
}

const bytes = readFileSync(outExe)
const sha256 = createHash('sha256').update(bytes).digest('hex')
const sizeMB = (statSync(outExe).size / (1024 * 1024)).toFixed(2)
console.log(`[package-win-installer] built: ${outExe}`)
console.log(`[package-win-installer] size: ${sizeMB} MB | sha256: ${sha256}`)
