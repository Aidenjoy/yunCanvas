#!/usr/bin/env node
import { spawn, spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, readdirSync, readFileSync, rmSync } from 'node:fs'
import { createConnection } from 'node:net'
import { delimiter, join } from 'node:path'
import { prepareBrand, REPO_ROOT, RUNTIME_PATH } from './prepare-brand.mjs'
import { applyOverlay, applyWebOverlay, restoreOverlay } from './brand-overlay.mjs'

const normalizeDrive = p => (process.platform === 'win32' ? p.replace(/^([a-z]):/, (_, d) => `${d.toUpperCase()}:`) : p)
if (process.platform === 'win32') {
  try { process.chdir(REPO_ROOT) } catch { /* ignore */ }
}

const args = process.argv.slice(2)
const cmd = args[0] || 'check'

function cleanDesktopSyso() {
  const desktopDir = join(REPO_ROOT, 'backend/cmd/desktop')
  if (!existsSync(desktopDir)) return
  for (const name of readdirSync(desktopDir)) {
    if (name.endsWith('.syso')) {
      rmSync(join(desktopDir, name), { force: true })
      console.log(`[yuncanvas:desktop] removed stale syso: ${name}`)
    }
  }
}

// 构建产物品牌门禁：dist 里出现上游算力文案就说明 overlay 的短语替换没命中（上游改了措辞），
// 这时必须停下来人工确认，而不是把上游品牌名打进安装包。
function verifyDistBranding(runtime) {
  const distDir = join(REPO_ROOT, 'web', 'dist')
  if (!existsSync(distDir)) {
    console.warn('[yuncanvas:build] web/dist not found; skip branding verification')
    return
  }
  const needles = [
    'BeefTV 官方算力',
    'BeefTV 市場',
    'BeefTV 市场',
    'BeefTV超分',
    'BeefTV 超分',
    '无法连接 BeefTV',
    '连接 BeefTV',
    'BeefTV 账户',
    'BeefTV 官网',
    '请先连接 BeefTV',
    'BeefTV 图片任务',
  ]
  const hits = []
  const walk = (dir) => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const full = join(dir, entry.name)
      if (entry.isDirectory()) {
        walk(full)
        continue
      }
      if (!/\.(?:js|mjs|css|html|json)$/u.test(entry.name)) continue
      const text = readFileSync(full, 'utf8')
      for (const needle of needles) {
        if (text.includes(needle)) hits.push(`${full.slice(REPO_ROOT.length + 1)}: ${needle}`)
      }
    }
  }
  walk(distDir)
  if (hits.length > 0) {
    console.error('[yuncanvas:build] 构建产物仍含上游品牌文案：')
    for (const hit of hits.slice(0, 10)) console.error('  -', hit)
    throw new Error(`branding leftovers in web/dist (${hits.length} hit(s)); update WEB_COPY_PHRASES in yuncanvas-shell/scripts/brand-overlay.mjs`)
  }
  console.log(`[yuncanvas:build] dist branding clean (product=${runtime.productName})`)
}

function resolveEnv(defaultEnv) {
  for (let i = 0; i < args.length; i += 1) {
    if (args[i].startsWith('--env=')) return args[i].slice('--env='.length)
    if (args[i] === '--env' && args[i + 1]) return args[i + 1]
    if (args[i].startsWith('--profile=')) return args[i].slice('--profile='.length)
    if (args[i] === '--profile' && args[i + 1]) return args[i + 1]
  }
  return defaultEnv
}

const defaultEnv = cmd.startsWith('build') || cmd.startsWith('dist') ? 'prod' : 'dev'
const envName = resolveEnv(defaultEnv)

// `--arch=universal|arm64|x64` only affects darwin targets. The default follows the host CPU because
// agent-host (Node) and media-runtime (ffmpeg/ffprobe) ship single-architecture native binaries, so a
// universal bundle cannot actually run everywhere; `universal` stays available for build-only runs.
const DARWIN_PLATFORMS = { universal: 'darwin/universal', arm64: 'darwin/arm64', x64: 'darwin/amd64' }

function resolveArch() {
  for (let i = 0; i < args.length; i += 1) {
    if (args[i].startsWith('--arch=')) return args[i].slice('--arch='.length).toLowerCase()
    if (args[i] === '--arch' && args[i + 1]) return args[i + 1].toLowerCase()
  }
  if (process.platform === 'darwin') return process.arch === 'arm64' ? 'arm64' : 'x64'
  return 'universal'
}

const archName = resolveArch()

// The repository carries its own Go, Bun, MinGW and Wails toolchain under .local. Prepend them for every child process
// so `npm run yuncanvas:dev` and `yuncanvas:dev:desktop` do not depend on the terminal or IDE having refreshed PATH.
const LOCAL_TOOL_PATHS = [
  join(REPO_ROOT, '.local', 'bin'),
  join(REPO_ROOT, '.local', 'tools', 'go', 'bin'),
  join(REPO_ROOT, '.local', 'tools', 'bun'),
  join(REPO_ROOT, '.local', 'tools', 'mingw64', 'bin'),
].filter(existsSync)

function withLocalTools(env) {
  if (LOCAL_TOOL_PATHS.length === 0) return env
  const pathKey = Object.keys(env).find(key => key.toLowerCase() === 'path') ?? 'PATH'
  const current = env[pathKey] ?? ''
  return { ...env, [pathKey]: [...LOCAL_TOOL_PATHS, current].filter(Boolean).join(delimiter) }
}

function runSync(command, commandArgs, cwd, extraEnv = {}) {
  const normalizedCwd = normalizeDrive(cwd)
  const mergedEnv = withLocalTools({ ...process.env, ...extraEnv })
  if (process.platform === 'win32') {
    for (const key of ['PWD', 'INIT_CWD']) {
      if (typeof mergedEnv[key] === 'string') mergedEnv[key] = normalizeDrive(mergedEnv[key])
    }
  }
  const res = spawnSync(command, commandArgs, {
    cwd: normalizedCwd,
    stdio: 'inherit',
    shell: process.platform === 'win32',
    env: mergedEnv,
  })
  if (res.status !== 0) {
    throw new Error(`Command failed (${res.status}): ${command} ${commandArgs.join(' ')}`)
  }
}

/** Stop the whole child tree: `go run` and Bun both leave a grandchild behind otherwise. */
function stopChild(child) {
  if (!child || child.exitCode !== null) return
  if (process.platform === 'win32' && child.pid !== undefined) {
    spawnSync('taskkill', ['/PID', String(child.pid), '/T', '/F'], { stdio: 'ignore' })
  }
  try { child.kill('SIGTERM') } catch { /* ignore */ }
}

async function backendReady() {
  try {
    return (await fetch('http://127.0.0.1:8080/api/health', { signal: AbortSignal.timeout(1000) })).ok
  } catch {
    return false
  }
}

/** True when anything accepts a TCP connection on the port. Says nothing about which process owns it. */
function portInUse(port) {
  return new Promise((resolve) => {
    const socket = createConnection({ host: '127.0.0.1', port })
    let settled = false
    const finish = (result) => {
      if (settled) return
      settled = true
      socket.destroy()
      resolve(result)
    }
    socket.setTimeout(600)
    socket.once('connect', () => finish(true))
    socket.once('timeout', () => finish(false))
    socket.once('error', () => finish(false))
  })
}

async function runDev(runtime) {
  const backendDir = join(REPO_ROOT, 'backend')
  const webDir = join(REPO_ROOT, 'web')
  const dataDir = join(REPO_ROOT, '.local', 'project-workbench-debug')
  const goBuildCache = join(REPO_ROOT, '.local', 'cache', 'go-build')
  const goModuleCache = join(REPO_ROOT, '.local', 'cache', 'go-mod')
  for (const d of [dataDir, goBuildCache, goModuleCache]) {
    mkdirSync(d, { recursive: true })
  }

  console.log(`[yuncanvas:dev] env=${runtime.env} utoken=${runtime.utokenBaseUrl}`)
  console.log(`[yuncanvas:dev] backend: http://127.0.0.1:8080 | frontend: http://localhost:3000`)

  const children = []
  let stopping = false
  const stopAll = () => {
    if (stopping) return
    stopping = true
    for (const child of children) stopChild(child)
    try { restoreOverlay() } catch { /* ignore */ }
  }

  process.on('SIGINT', () => { stopAll(); process.exit(130) })
  process.on('SIGTERM', () => { stopAll(); process.exit(143) })

  const reuseBackend = await backendReady()
  if (reuseBackend) {
    console.log('[yuncanvas:dev] backend already healthy at http://127.0.0.1:8080; reusing it')
  } else if (await portInUse(8080)) {
    throw new Error('端口 8080 已被占用，但 http://127.0.0.1:8080/api/health 不响应：该端口被非本项目进程占用，请先关闭占用进程后重试。')
  }

  const reuseWeb = await frontendReady()
  if (reuseWeb) {
    console.log('[yuncanvas:dev] frontend already listening at http://127.0.0.1:3000; reusing it')
  } else if (await portInUse(3000)) {
    throw new Error('端口 3000 已被占用，但 http://127.0.0.1:3000 不响应：该端口被非本项目进程占用，请先关闭占用进程后重试。')
  }

  const backend = reuseBackend
    ? undefined
    : spawn('go', ['run', './cmd/server'], {
      cwd: backendDir,
      stdio: 'inherit',
      shell: process.platform === 'win32',
      env: withLocalTools({
        ...process.env,
        CANVAS_BACKEND_ADDR: '127.0.0.1:8080',
        CANVAS_BACKEND_DATA_DIR: dataDir,
        YUNCANVAS_RUNTIME_CONFIG: RUNTIME_PATH,
        GOCACHE: goBuildCache,
        GOMODCACHE: goModuleCache,
      }),
    })
  if (backend) {
    children.push(backend)
    console.log('[yuncanvas:dev] starting backend: go run ./cmd/server (logs stream below)')
  }

  const web = reuseWeb
    ? undefined
    : spawn('bun', ['run', 'dev'], {
      cwd: webDir,
      stdio: 'inherit',
      shell: process.platform === 'win32',
      env: withLocalTools({
        ...process.env,
        VITE_API_PROXY_TARGET: 'http://127.0.0.1:8080',
        VITE_OWNER_TOKEN_FILE: join(dataDir, 'agent_owner_token'),
        YUNCANVAS_RUNTIME_CONFIG: RUNTIME_PATH,
      }),
    })
  if (web) {
    children.push(web)
    console.log('[yuncanvas:dev] starting frontend: bun run dev (logs stream below)')
  }

  const supervised = [['backend', backend], ['frontend', web]].filter(([, child]) => child)
  if (supervised.length === 0) {
    console.log('[yuncanvas:dev] nothing to start; keeping web brand overlay active (run `npm run yuncanvas:restore` when done)')
    return { keepOverlay: true }
  }

  process.once('exit', () => { for (const child of children) stopChild(child) })

  await new Promise((resolve, reject) => {
    const onExit = (name) => (code) => {
      if (!stopping) {
        stopAll()
        if (code && code !== 0) {
          reject(new Error(`${name} exited with code ${code}`))
          return
        }
      }
      resolve()
    }
    for (const [name, child] of supervised) {
      child.on('exit', onExit(name))
      child.on('error', (err) => { stopAll(); reject(err) })
    }
  })
}

async function frontendReady() {
  try {
    return (await fetch('http://127.0.0.1:3000', { signal: AbortSignal.timeout(1000) })).ok
  } catch {
    return false
  }
}

async function waitForFrontend(child) {
  let failure
  child.once('error', (error) => { failure = error })
  const deadline = Date.now() + 30_000
  while (Date.now() < deadline) {
    if (failure) throw failure
    if (child.exitCode !== null) throw new Error(`frontend dev server exited with code ${child.exitCode}`)
    if (await frontendReady()) return
    await new Promise(resolve => setTimeout(resolve, 500))
  }
  throw new Error('frontend dev server did not become ready at http://127.0.0.1:3000')
}

async function runDesktop() {
  const webDir = join(REPO_ROOT, 'web')
  let web
  const stopFrontend = () => stopChild(web)
  process.once('exit', stopFrontend)
  try {
    if (!await frontendReady()) {
      web = spawn('bun', ['run', 'dev'], {
        cwd: webDir,
        stdio: 'inherit',
        shell: process.platform === 'win32',
        env: withLocalTools({ ...process.env }),
      })
      await waitForFrontend(web)
    }
    // The external Vite DevServer already serves the frontend; `-s` keeps Wails from rebuilding it into web/dist.
    cleanDesktopSyso()
    runSync('wails', ['dev', '-s'], join(REPO_ROOT, 'backend/cmd/desktop'), {
      YUNCANVAS_RUNTIME_CONFIG: RUNTIME_PATH,
    })
  } finally {
    process.removeListener('exit', stopFrontend)
    stopFrontend()
  }
}

const cleanup = () => {
  try { restoreOverlay() } catch (err) { console.error('[run] restoreOverlay failed:', err) }
}
process.on('SIGINT', () => { cleanup(); process.exit(130) })
process.on('SIGTERM', () => { cleanup(); process.exit(143) })

let keepOverlay = false
try {
  if (cmd === 'restore') {
    restoreOverlay()
  } else if (cmd === 'check') {
    runSync('node', ['yuncanvas-shell/scripts/verify-layer2.mjs'], REPO_ROOT)
  } else if (cmd === 'prepare') {
    const runtime = prepareBrand(envName)
    console.log(`[yuncanvas:prepare] ${RUNTIME_PATH} (env=${runtime.env})`)
  } else if (cmd === 'test') {
    runSync('go', ['test', './internal/yundashi/...', './internal/runtimeinfo/...', './internal/channelurl/...', './internal/beeftv/...', './internal/platform/...', './internal/handler/...'], join(REPO_ROOT, 'backend'))
  } else if (cmd === 'dev') {
    const runtime = prepareBrand(envName)
    applyWebOverlay(runtime)
    const devResult = await runDev(runtime)
    keepOverlay = Boolean(devResult?.keepOverlay)
  } else if (cmd === 'dev:desktop') {
    const runtime = prepareBrand(envName)
    applyOverlay(runtime)
    await runDesktop()
  } else if (cmd.startsWith('build') || cmd.startsWith('dist')) {
    const runtime = prepareBrand(envName)
    // Windows 任务栏会按 DPI 取 24/32/48 等小尺寸帧：构建前统一从高清源图重新合成
    // assets/icon.ico，再由 overlay 覆写 build/windows/icon.ico，避免 Wails 用 PNG 自行生成。
    runSync('node', ['yuncanvas-shell/scripts/app-icon.mjs', 'generate'], REPO_ROOT)
    applyOverlay(runtime)
    if (!Object.hasOwn(DARWIN_PLATFORMS, archName)) {
      throw new Error(`Unsupported --arch "${archName}". Expected: universal, arm64, x64`)
    }
    const forcedPlatform = cmd.endsWith(':win')
      ? 'windows/amd64'
      : cmd.endsWith(':mac')
        ? DARWIN_PLATFORMS[archName]
        : null
    const platformFlag = forcedPlatform ?? (process.platform === 'win32' ? 'windows/amd64' : DARWIN_PLATFORMS[archName])
    // Fail before the (multi-minute) wails build: package-mac-app.mjs can only bundle single-arch
    // agent-host/media-runtime, so a universal dist would be rejected after the build.
    if (cmd.startsWith('dist') && !platformFlag.startsWith('windows') && archName === 'universal') {
      throw new Error(
        'dist:mac requires a single architecture (agent-host Node and media-runtime ffmpeg are single-arch); pass --arch=arm64 or --arch=x64',
      )
    }
    // Intentionally omit desktopupdate.FeedURL / PublicKey ldflags to keep upstream auto-update disabled.
    cleanDesktopSyso()
    const appVer = runtime.appVersion
    const ldflags = `"-X infinite-canvas/backend/internal/buildinfo.Version=${appVer}"`
    runSync('wails', ['build', '-platform', platformFlag, '-clean', '-ldflags', ldflags], join(REPO_ROOT, 'backend/cmd/desktop'))

    // 直接校验 wails 产物里的图标资源：尺寸帧、32bpp、图标组 bytesInRes 与真实资源长度、
    // 以及与 assets/icon.ico 的像素一致性。坏图标不进安装包。
    if (platformFlag.startsWith('windows')) {
      runSync('node', ['yuncanvas-shell/scripts/app-icon.mjs', 'verify-exe', `backend/cmd/desktop/build/bin/${runtime.artifactPrefix}.exe`], REPO_ROOT)
    }

    // 品牌残留门禁：overlay 之后 dist 里不应再有上游算力文案，否则说明短语替换没命中。
    verifyDistBranding(runtime)

    // MCP 零品牌门禁：编译 <cliName> 并实测 stdio 协议（serverInfo / tools / agent.guide / env 双读）。
    // 必须在 overlay 仍生效时跑，所以放在 applyOverlay 之后、finally 的 restore 之前。
    if (!args.includes('--skip-mcp-gate')) {
      runSync('node', ['yuncanvas-shell/scripts/mcp-brand-gate.mjs', `--env=${runtime.env}`], REPO_ROOT)
    }

    // `dist*` wraps the freshly built payload into the platform installer, so one command is enough.
    // `build*` stops at the bare executable.
    if (cmd.startsWith('dist')) {
      const packager = platformFlag.startsWith('windows')
        ? 'yuncanvas-shell/scripts/package-win-installer.mjs'
        : 'yuncanvas-shell/scripts/package-mac-app.mjs'
      const packagerArgs = [packager, '--env', runtime.env]
      if (!platformFlag.startsWith('windows')) packagerArgs.push('--arch', archName)
      runSync('node', packagerArgs, REPO_ROOT)
    }
  } else {
    throw new Error(`Unknown command: ${cmd}. Expected: dev, dev:desktop, prepare, check, test, build, build:win, build:mac, dist, dist:win, dist:mac, restore`)
  }
} finally {
  if (!keepOverlay) cleanup()
}
