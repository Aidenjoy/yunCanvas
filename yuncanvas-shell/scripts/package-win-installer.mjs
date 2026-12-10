#!/usr/bin/env node
import { createHash } from 'node:crypto'
import { cpSync, existsSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { spawnSync } from 'node:child_process'
import { delimiter, dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { BUILD_DIR, prepareBrand, REPO_ROOT, RUNTIME_PATH } from './prepare-brand.mjs'

const AGENT_HOST_NODE_VERSION = '24.22.1'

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

function findBun() {
  const localBun = join(REPO_ROOT, '.local', 'tools', 'bun', 'bun.exe')
  if (existsSync(localBun)) return localBun
  const probe = spawnSync('bun', ['--version'], { stdio: 'ignore', shell: process.platform === 'win32' })
  if (probe.status === 0) return 'bun'
  throw new Error('[package-win-installer] bun not found; cannot package agent-host')
}

function isValidNodeRuntime(dir) {
  const nodeExe = dir ? join(dir, 'node.exe') : ''
  if (!nodeExe || !existsSync(nodeExe)) return false
  const res = spawnSync(nodeExe, ['-p', 'process.versions.node'], { encoding: 'utf8', shell: false })
  return res.status === 0 && res.stdout.trim() === AGENT_HOST_NODE_VERSION
}

function ensureWindowsNodeRuntime() {
  const envRuntime = (process.env.BEEFTV_NODE_RUNTIME ?? '').trim()
  if (envRuntime && isValidNodeRuntime(envRuntime)) {
    return envRuntime
  }
  const toolsDir = join(REPO_ROOT, '.local', 'tools')
  const cachedDir = join(toolsDir, `node-v${AGENT_HOST_NODE_VERSION}-win-x64`)
  if (isValidNodeRuntime(cachedDir)) {
    return cachedDir
  }
  mkdirSync(toolsDir, { recursive: true })
  const zipName = `node-v${AGENT_HOST_NODE_VERSION}-win-x64.zip`
  const zipPath = join(toolsDir, zipName)
  const mirrors = [
    `https://npmmirror.com/mirrors/node/v${AGENT_HOST_NODE_VERSION}/${zipName}`,
    `https://nodejs.org/dist/v${AGENT_HOST_NODE_VERSION}/${zipName}`,
  ]
  if (!existsSync(zipPath)) {
    let downloaded = false
    for (const url of mirrors) {
      console.log(`[package-win-installer] downloading Node v${AGENT_HOST_NODE_VERSION} from ${url}`)
      const dl = spawnSync(
        'powershell.exe',
        ['-NoProfile', '-NonInteractive', '-Command', `$ProgressPreference='SilentlyContinue'; Invoke-WebRequest -Uri '${url}' -OutFile '${zipPath}'`],
        { stdio: 'inherit', shell: false },
      )
      if (dl.status === 0 && existsSync(zipPath)) {
        downloaded = true
        break
      }
      rmSync(zipPath, { force: true })
    }
    if (!downloaded) {
      throw new Error(`[package-win-installer] failed to download ${zipName}`)
    }
  }
  rmSync(cachedDir, { recursive: true, force: true })
  console.log(`[package-win-installer] extracting ${zipName} -> ${toolsDir}`)
  const ex = spawnSync(
    'powershell.exe',
    ['-NoProfile', '-NonInteractive', '-Command', `$ProgressPreference='SilentlyContinue'; Expand-Archive -LiteralPath '${zipPath}' -DestinationPath '${toolsDir}' -Force`],
    { stdio: 'inherit', shell: false },
  )
  if (ex.status !== 0 || !isValidNodeRuntime(cachedDir)) {
    throw new Error(`[package-win-installer] failed to extract valid Node v${AGENT_HOST_NODE_VERSION} runtime into ${cachedDir}`)
  }
  return cachedDir
}

function ensureWindowsMediaArchive() {
  const envArchive = (process.env.BEEFTV_WINDOWS_MEDIA_ARCHIVE ?? '').trim()
  if (envArchive && existsSync(envArchive)) {
    return envArchive
  }
  const lockPath = join(REPO_ROOT, 'licenses', 'ffmpeg-windows.json')
  const lock = JSON.parse(readFileSync(lockPath, 'utf8'))
  const expectedSha = String(lock.archiveSHA256 || '').toLowerCase()
  const toolsDir = join(REPO_ROOT, '.local', 'tools')
  mkdirSync(toolsDir, { recursive: true })
  const zipName = `${lock.archiveRoot || 'ffmpeg-windows'}.zip`
  const cachedZip = join(toolsDir, zipName)
  if (existsSync(cachedZip)) {
    const actualSha = createHash('sha256').update(readFileSync(cachedZip)).digest('hex').toLowerCase()
    if (!expectedSha || actualSha === expectedSha) {
      return cachedZip
    }
    rmSync(cachedZip, { force: true })
  }
  const urls = [lock.archiveURL, lock.upstreamArchiveURL].filter(Boolean)
  for (const url of urls) {
    console.log(`[package-win-installer] downloading FFmpeg media runtime from ${url}`)
    const dl = spawnSync(
      'powershell.exe',
      ['-NoProfile', '-NonInteractive', '-Command', `$ProgressPreference='SilentlyContinue'; Invoke-WebRequest -Uri '${url}' -OutFile '${cachedZip}' -UseBasicParsing`],
      { stdio: 'inherit', shell: false },
    )
    if (dl.status === 0 && existsSync(cachedZip)) {
      const actualSha = createHash('sha256').update(readFileSync(cachedZip)).digest('hex').toLowerCase()
      if (!expectedSha || actualSha === expectedSha) {
        return cachedZip
      }
      console.warn(`[package-win-installer] checksum mismatch for ${url} (got ${actualSha}, expected ${expectedSha})`)
      rmSync(cachedZip, { force: true })
    } else {
      rmSync(cachedZip, { force: true })
    }
  }
  throw new Error(`[package-win-installer] failed to download verified ${zipName}`)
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
// 必须从空目录开始装配，否则上一轮的残留文件会被一起打进安装包。
// 命令通道的「批量删除守护」会拒绝单次 > 50 个目标的删除，因此删除失败时同盘改名挪走。
try {
  rmSync(payloadDir, { recursive: true, force: true })
} catch {
  const stale = `${payloadDir}-stale-${Date.now()}`
  try {
    renameSync(payloadDir, stale)
    console.warn(`[package-win-installer] stale payload moved to ${stale}`)
  } catch {
    console.error(`[package-win-installer] cannot clear ${payloadDir}; remove it manually and retry`)
    process.exit(1)
  }
}
mkdirSync(payloadDir, { recursive: true })

const stagedExe = join(payloadDir, `${runtime.artifactPrefix}.exe`)
cpSync(exePath, stagedExe)
cpSync(RUNTIME_PATH, join(payloadDir, 'yuncanvas-runtime.json'))
// 部署方模型能力覆盖表：bridge_catalog.go 优先读 <exeDir>/model-capabilities.json，
// 漏拷会让视频模型的能力声明在安装态整体失效（开发态有、装完没有）。
const capabilityOverrideSrc = join(SHELL_ROOT, 'catalog', 'model-capabilities.json')
if (!existsSync(capabilityOverrideSrc)) {
  console.error(`[package-win-installer] missing model capability overrides: ${capabilityOverrideSrc}`)
  process.exit(1)
}
cpSync(capabilityOverrideSrc, join(payloadDir, 'model-capabilities.json'))
cpSync(join(REPO_ROOT, 'plugin-packages'), join(payloadDir, 'plugin-packages'), { recursive: true })

// 随包 CLI：外部 Agent 一键接入执行的是 <exeDir>/cli/<cliName>[.exe]。
// 必须在 overlay 生效期间编译——技能正文是 //go:embed、MCP 元信息是编译期常量，
// 先 restore 再编译会把上游品牌重新打进安装包。
if (runtime.mcp?.cliName) {
  const cliDir = join(payloadDir, 'cli')
  mkdirSync(cliDir, { recursive: true })
  const cliOut = join(cliDir, `${runtime.mcp.cliName}.exe`)
  const toolPaths = [
    join(REPO_ROOT, '.local', 'bin'),
    join(REPO_ROOT, '.local', 'tools', 'go', 'bin'),
    join(REPO_ROOT, '.local', 'tools', 'mingw64', 'bin'),
  ].filter(existsSync)
  const cliEnv = { ...process.env }
  if (toolPaths.length > 0) {
    const pathKey = Object.keys(cliEnv).find(key => key.toLowerCase() === 'path') ?? 'PATH'
    cliEnv[pathKey] = [...toolPaths, cliEnv[pathKey] ?? ''].join(delimiter)
  }
  const cliBuild = spawnSync('go', ['build', '-trimpath', '-o', cliOut, './cmd/beeftv'], {
    cwd: join(REPO_ROOT, 'backend'),
    stdio: 'inherit',
    shell: process.platform === 'win32',
    env: cliEnv,
  })
  if (cliBuild.status !== 0) {
    console.error(`[package-win-installer] failed to build bundled CLI (exit ${cliBuild.status})`)
    process.exit(1)
  }
  if (!existsSync(cliOut) || statSync(cliOut).size === 0) {
    console.error(`[package-win-installer] bundled CLI missing or empty: ${cliOut}`)
    process.exit(1)
  }
  console.log(`[package-win-installer] bundled CLI: cli/${runtime.mcp.cliName}.exe`)
} else {
  console.warn('[package-win-installer] profile has no mcp.cliName; skipping bundled CLI (one-click integration will be unavailable)')
}

const bunBin = findBun()
const nodeRuntimeDir = ensureWindowsNodeRuntime()
const agentHostDest = join(payloadDir, 'agent-host')
const pathKey = Object.keys(process.env).find(k => k.toLowerCase() === 'path') ?? 'PATH'
const childPath = [dirname(bunBin), nodeRuntimeDir, process.env[pathKey] ?? ''].filter(Boolean).join(delimiter)
console.log(`[package-win-installer] packaging agent-host with Node ${AGENT_HOST_NODE_VERSION} -> ${agentHostDest}`)
const ahRes = spawnSync(
  bunBin,
  [join(REPO_ROOT, 'scripts', 'package-agent-host.mjs'), 'windows/amd64', agentHostDest],
  {
    cwd: REPO_ROOT,
    stdio: 'inherit',
    shell: false,
    env: { ...process.env, [pathKey]: childPath, BEEFTV_NODE_RUNTIME: nodeRuntimeDir },
  },
)
if (ahRes.status !== 0) {
  console.error(`[package-win-installer] package-agent-host.mjs failed with exit code ${ahRes.status}`)
  process.exit(ahRes.status ?? 1)
}
const stagedNodeExe = join(agentHostDest, 'runtime', 'node.exe')
const stagedServerMjs = join(agentHostDest, 'server.mjs')
if (!existsSync(stagedNodeExe) || !existsSync(stagedServerMjs)) {
  console.error(`[package-win-installer] agent-host payload incomplete under ${agentHostDest}`)
  process.exit(1)
}
const ahVerify = spawnSync(
  stagedNodeExe,
  ['--input-type=module', '-e', "await import('@earendil-works/pi-coding-agent'); await import('@earendil-works/pi-durable');"],
  { cwd: agentHostDest, stdio: 'inherit', shell: false },
)
if (ahVerify.status !== 0) {
  console.error(`[package-win-installer] staged agent-host dependency verification failed in ${agentHostDest}`)
  process.exit(ahVerify.status ?? 1)
}

const mediaArchive = ensureWindowsMediaArchive()
const mediaRuntimeDest = join(agentHostDest, 'media-runtime')
console.log(`[package-win-installer] packaging media-runtime -> ${mediaRuntimeDest}`)
const mrRes = spawnSync(
  'powershell.exe',
  [
    '-NoProfile',
    '-NonInteractive',
    '-ExecutionPolicy',
    'Bypass',
    '-File',
    join(REPO_ROOT, 'scripts', 'package-media-runtime-windows.ps1'),
    '-Destination',
    mediaRuntimeDest,
    '-ArchivePath',
    mediaArchive,
  ],
  { cwd: REPO_ROOT, stdio: 'inherit', shell: false },
)
if (mrRes.status !== 0) {
  console.error(`[package-win-installer] package-media-runtime-windows.ps1 failed with exit code ${mrRes.status}`)
  process.exit(mrRes.status ?? 1)
}
if (!existsSync(join(mediaRuntimeDest, 'ffmpeg.exe')) || !existsSync(join(mediaRuntimeDest, 'ffprobe.exe'))) {
  console.error(`[package-win-installer] media-runtime incomplete under ${mediaRuntimeDest}`)
  process.exit(1)
}

const rcedit = findRcedit()
if (rcedit) {
  const ver4 = /^\d+\.\d+\.\d+$/.test(version) ? `${version}.0` : version
  // 不再用 rcedit --set-icon：它按「DIB 头 + AND 掩码」计算 128/256 帧的
  // GRPICONDIRENTRY.bytesInRes，漏掉像素区，写出的图标组目录会被 Windows 截断解码，
  // 表现就是任务栏小尺寸图标发黑。exe 的图标由 wails build 从 build/windows/icon.ico
  // 原样嵌入（该文件在 overlay 阶段已被换成 assets/icon.ico），这里只补版本信息。
  const rcArgs = [
    stagedExe,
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
  console.log(`[package-win-installer] applied VersionInfo via ${rcedit}`)
} else {
  console.warn('[package-win-installer] rcedit-x64.exe not found; skipping VersionInfo injection')
}

// 图标防呆：确认 exe 里嵌的是 assets/icon.ico 的 7 个 32bpp 尺寸帧，且图标组目录的
// bytesInRes 与真实资源长度一致。任一不满足都直接失败，避免再把坏图标打进安装包。
const iconVerify = spawnSync('node', [join(SHELL_ROOT, 'scripts', 'app-icon.mjs'), 'verify-exe', stagedExe], {
  cwd: REPO_ROOT,
  stdio: 'inherit',
  shell: false,
})
if (iconVerify.status !== 0) {
  console.error('[package-win-installer] embedded icon verification failed')
  process.exit(iconVerify.status ?? 1)
}

// 覆盖表防呆：必须落到 payload 根目录（安装后就是 exeDir）且是合法的「模型 ID → 能力」对象。
const stagedOverrides = join(payloadDir, 'model-capabilities.json')
if (!existsSync(stagedOverrides)) {
  console.error(`[package-win-installer] model-capabilities.json missing from payload: ${stagedOverrides}`)
  process.exit(1)
}
try {
  const parsed = JSON.parse(readFileSync(stagedOverrides, 'utf8'))
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('root must be an object')
  for (const [model, entry] of Object.entries(parsed)) {
    if (!entry || typeof entry !== 'object' || Array.isArray(entry)) throw new Error(`entry for ${model} must be an object`)
  }
  console.log(`[package-win-installer] model capabilities -> ${stagedOverrides} (${Object.keys(parsed).length} model(s))`)
} catch (err) {
  console.error(`[package-win-installer] invalid model-capabilities.json: ${err.message}`)
  process.exit(1)
}

const rootFilesPath = join(BUILD_DIR, 'win-root-files.txt')

// 产物品牌清洗 + 反扫：插件 manifest 的说明/作者、内置助手宿主的元数据与提示词
// 都会原样进安装目录，这里在 payload 副本上清洗并立即断言零品牌。
// 必须放在「payload 装配完成之后、写 rootfiles 之前」——rootfiles 决定安装包收哪些文件。
const sanitize = spawnSync('node', [join(SHELL_ROOT, 'scripts', 'sanitize-payload-branding.mjs'), payloadDir], {
  cwd: REPO_ROOT,
  stdio: 'inherit',
  shell: false,
})
if (sanitize.status !== 0) {
  console.error('[package-win-installer] payload branding sanitization failed')
  process.exit(sanitize.status ?? 1)
}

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
// 品牌参数全部来自 profile：安装目录 / 卸载注册表键 / 安装互斥量 / 日志目录 /
// 快捷方式 / URL 协议注册都跟着走，保证同机与其它白牌互不干扰。
const res = spawnSync(
  makensis,
  [
    `/DVERSION=${version}`,
    `/DPRODUCT_NAME=${runtime.productName}`,
    `/DARTIFACT_PREFIX=${runtime.artifactPrefix}`,
    `/DAPP_SCHEME=${runtime.protocolScheme}`,
    `/DPAYLOAD=${payloadDir}`,
    `/DROOTFILES=${rootFilesPath}`,
    `/DOUTPUT=${outExe}`,
    `/DICON=${iconPath}`,
    nsiScript,
  ],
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
