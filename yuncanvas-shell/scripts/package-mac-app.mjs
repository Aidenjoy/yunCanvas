#!/usr/bin/env node
/**
 * Package the macOS .app produced by `wails build -platform darwin/<arch>` into a branded .dmg.
 *
 * Mirrors package-win-installer.mjs: it never compiles, it only wraps the existing build output.
 * Steps without a Windows counterpart live here:
 *   1. the runtime contract (yuncanvas-runtime.json) and the official plugin-packages are copied into
 *      Contents/Resources, which is the bundle path backend probes (<exeDir>/../Resources/<name>);
 *   2. Info.plist is pinned to our own bundle identifier, display name, version and URL scheme;
 *   3. the bundle is re-signed after those mutations, because changing resources or the plist
 *      invalidates an earlier signature;
 *   4. the .app plus an /Applications shortcut is wrapped into a UDZO disk image.
 */
import { createHash } from 'node:crypto'
import { cpSync, existsSync, mkdirSync, readdirSync, readFileSync, rmSync, statSync } from 'node:fs'
import { spawnSync } from 'node:child_process'
import { delimiter, dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { BUILD_DIR, prepareBrand, REPO_ROOT, RUNTIME_PATH } from './prepare-brand.mjs'

const SHELL_ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const APP_NAME_SUFFIX = '.app'
const VOLUME_NAME_FALLBACK = 'YundashiCanvas'
const PLIST_BUDDY = '/usr/libexec/PlistBuddy'
const MINIMUM_SYSTEM_VERSION = '11.0'
const AGENT_HOST_NODE_VERSION = '24.22.1'

// `--arch` mirrors `wails -platform darwin/<arch>` and must stay single-architecture: the bundled
// agent-host Node runtime and media-runtime ffmpeg/ffprobe are per-arch binaries. The dmg name matches
// the updater release type (yuncanvas-macos-arm64 / -x64).
const ARCH_TARGETS = {
  arm64: ['arm64'],
  x64: ['x86_64'],
}
const AGENT_TARGET_BY_ARCH = {
  arm64: 'darwin/arm64',
  x64: 'darwin/amd64',
}
const FEED_TYPE_BY_ARCH = {
  arm64: 'yuncanvas-macos-arm64',
  x64: 'yuncanvas-macos-x64',
}

function findBun() {
  const localBun = join(REPO_ROOT, '.local', 'tools', 'bun', 'bun')
  if (existsSync(localBun)) return localBun
  const probe = spawnSync('bun', ['--version'], { stdio: 'ignore' })
  if (probe.status === 0) return 'bun'
  throw new Error('[package-mac-app] bun not found; cannot package agent-host')
}

function isValidMacNodeRuntime(dir) {
  const nodeBin = dir ? join(dir, 'bin', 'node') : ''
  if (!nodeBin || !existsSync(nodeBin)) return false
  const res = spawnSync(nodeBin, ['-p', 'process.versions.node'], { encoding: 'utf8' })
  return res.status === 0 && res.stdout.trim() === AGENT_HOST_NODE_VERSION
}

function ensureMacNodeRuntime(arch) {
  const envRuntime = (process.env.BEEFTV_NODE_RUNTIME ?? '').trim()
  if (envRuntime && isValidMacNodeRuntime(envRuntime)) {
    return envRuntime
  }
  const nodeArch = arch === 'arm64' ? 'arm64' : 'x64'
  const toolsDir = join(REPO_ROOT, '.local', 'tools')
  const folderName = `node-v${AGENT_HOST_NODE_VERSION}-darwin-${nodeArch}`
  const cachedDir = join(toolsDir, folderName)
  if (isValidMacNodeRuntime(cachedDir)) {
    return cachedDir
  }
  mkdirSync(toolsDir, { recursive: true })
  const tarName = `${folderName}.tar.gz`
  const tarPath = join(toolsDir, tarName)
  const mirrors = [
    `https://npmmirror.com/mirrors/node/v${AGENT_HOST_NODE_VERSION}/${tarName}`,
    `https://nodejs.org/dist/v${AGENT_HOST_NODE_VERSION}/${tarName}`,
  ]
  if (!existsSync(tarPath)) {
    let downloaded = false
    for (const url of mirrors) {
      console.log(`[package-mac-app] downloading Node v${AGENT_HOST_NODE_VERSION} from ${url}`)
      const dl = spawnSync('curl', ['--fail', '--location', '--retry', '2', url, '-o', tarPath], { stdio: 'inherit' })
      if (dl.status === 0 && existsSync(tarPath)) {
        downloaded = true
        break
      }
      rmSync(tarPath, { force: true })
    }
    if (!downloaded) {
      throw new Error(`[package-mac-app] failed to download ${tarName}`)
    }
  }
  rmSync(cachedDir, { recursive: true, force: true })
  run('tar', ['-xzf', tarPath, '-C', toolsDir])
  if (!isValidMacNodeRuntime(cachedDir)) {
    throw new Error(`[package-mac-app] failed to extract valid Node v${AGENT_HOST_NODE_VERSION} runtime into ${cachedDir}`)
  }
  return cachedDir
}

function ensureMacMediaRuntime(arch, agentTarget, destination) {
  const envMedia = (process.env.BEEFTV_MEDIA_RUNTIME ?? '').trim()
  if (envMedia && existsSync(join(envMedia, 'ffmpeg')) && existsSync(join(envMedia, 'ffprobe'))) {
    rmSync(destination, { recursive: true, force: true })
    cpSync(envMedia, destination, { recursive: true, dereference: true })
    return
  }
  const toolsDir = join(REPO_ROOT, '.local', 'tools')
  const cachedDir = join(toolsDir, `media-runtime-darwin-${arch}`)
  if (!existsSync(join(cachedDir, 'ffmpeg')) || !existsSync(join(cachedDir, 'ffprobe'))) {
    rmSync(cachedDir, { recursive: true, force: true })
    mkdirSync(toolsDir, { recursive: true })
    const scriptPath = join(REPO_ROOT, 'scripts', 'package-media-runtime-macos.sh')
    const sourceArchive = (process.env.BEEFTV_MEDIA_SOURCE_ARCHIVE ?? '').trim()
    const args = sourceArchive ? [scriptPath, agentTarget, cachedDir, sourceArchive] : [scriptPath, agentTarget, cachedDir]
    run('bash', args, { cwd: REPO_ROOT })
  }
  rmSync(destination, { recursive: true, force: true })
  cpSync(cachedDir, destination, { recursive: true, dereference: true })
}

function collectNestedMachOBinaries(dir, skipDirName) {
  const results = []
  if (!existsSync(dir)) return results
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const fullPath = join(dir, entry.name)
    if (entry.isDirectory()) {
      if (entry.name === skipDirName) continue
      results.push(...collectNestedMachOBinaries(fullPath, skipDirName))
    } else if (entry.isFile()) {
      if (entry.name === 'node' || entry.name === 'ffmpeg' || entry.name === 'ffprobe' || entry.name.endsWith('.node') || entry.name.endsWith('.dylib')) {
        results.push(fullPath)
      }
    }
  }
  return results
}

function readArg(flag) {
  const inline = process.argv.find(arg => arg.startsWith(`${flag}=`))
  if (inline) return inline.slice(flag.length + 1)
  const idx = process.argv.indexOf(flag)
  return idx !== -1 && process.argv[idx + 1] ? process.argv[idx + 1] : undefined
}

function run(command, args, options = {}) {
  const res = spawnSync(command, args, { stdio: 'inherit', ...options })
  if (res.error) throw res.error
  if (res.status !== 0) {
    throw new Error(`${command} ${args.join(' ')} exited with code ${res.status}`)
  }
}

function sha256(filePath) {
  return createHash('sha256').update(readFileSync(filePath)).digest('hex')
}

function plistBuddy(plist, commands, { ignoreFailure = false } = {}) {
  for (const command of commands) {
    const res = spawnSync(PLIST_BUDDY, ['-c', command, plist], { encoding: 'utf8' })
    if (res.status !== 0) {
      const detail = (res.stderr || res.error?.message || '').trim()
      if (ignoreFailure) continue
      throw new Error(`PlistBuddy "${command}" failed: ${detail}`)
    }
  }
}

/**
 * Wails derives CFBundleIdentifier as `com.wails.<safeBundleID(name)>`; with a non-ASCII product name
 * that collapses into an invalid identifier and it is identical across every brand we build. Rewrite the
 * identity keys from the runtime contract instead of touching the upstream template.
 */
function patchInfoPlist(appPath, runtime, version) {
  const plist = join(appPath, 'Contents', 'Info.plist')
  if (!existsSync(plist)) {
    throw new Error(`missing ${plist}; build the bundle with wails before packaging`)
  }
  const bundleID = (runtime.appId ?? '').trim()
  if (!bundleID) throw new Error('runtime contract has no appId; refusing to package an unidentified bundle')

  const identity = [
    ['CFBundleIdentifier', 'string', bundleID],
    ['CFBundleName', 'string', runtime.shortName || runtime.productName],
    ['CFBundleDisplayName', 'string', runtime.productName],
    ['CFBundleShortVersionString', 'string', version],
    ['CFBundleVersion', 'string', version],
    ['LSMinimumSystemVersion', 'string', MINIMUM_SYSTEM_VERSION],
  ]
  for (const [key, type, value] of identity) {
    plistBuddy(plist, [`Delete :${key}`], { ignoreFailure: true })
    plistBuddy(plist, [`Add :${key} ${type} ${value}`])
  }

  // Protocol handler for the desktop login callback. Rebuilt from scratch so a leftover
  // `com.wails.<scheme>` URL name cannot survive.
  plistBuddy(plist, ['Delete :CFBundleURLTypes'], { ignoreFailure: true })
  plistBuddy(plist, ['Add :CFBundleURLTypes array'])
  plistBuddy(plist, ['Add :CFBundleURLTypes:0 dict'])
  plistBuddy(plist, [`Add :CFBundleURLTypes:0:CFBundleURLName string ${bundleID}.url`])
  plistBuddy(plist, ['Add :CFBundleURLTypes:0:CFBundleTypeRole string Viewer'])
  plistBuddy(plist, ['Add :CFBundleURLTypes:0:CFBundleURLSchemes array'])
  plistBuddy(plist, [`Add :CFBundleURLTypes:0:CFBundleURLSchemes:0 string ${runtime.protocolScheme}`])

  run('plutil', ['-lint', plist])
  console.log(`[package-mac-app] Info.plist: id=${bundleID} version=${version} scheme=${runtime.protocolScheme}`)
}

function assertBinaryArchitecture(appPath, artifactPrefix, arch) {
  const binary = join(appPath, 'Contents', 'MacOS', artifactPrefix)
  if (!existsSync(binary)) {
    throw new Error(`missing bundle executable: ${binary}`)
  }
  const res = spawnSync('lipo', ['-archs', binary], { encoding: 'utf8' })
  if (res.status !== 0) {
    console.warn('[package-mac-app] lipo unavailable; skipping architecture verification')
    return
  }
  const present = new Set(res.stdout.trim().split(/\s+/).filter(Boolean))
  const missing = ARCH_TARGETS[arch].filter(target => !present.has(target))
  if (missing.length > 0) {
    throw new Error(
      `bundle is ${[...present].join(',') || 'unknown'} but --arch=${arch} expects ${ARCH_TARGETS[arch].join('+')}; ` +
        'rebuild with a matching -platform',
    )
  }
  console.log(`[package-mac-app] binary archs: ${[...present].join(', ')}`)
}

if (process.platform !== 'darwin') {
  console.error('[package-mac-app] .dmg packaging requires macOS (codesign/hdiutil); run this on a Mac.')
  process.exit(1)
}

const arch = (readArg('--arch') ?? 'arm64').trim().toLowerCase()
if (arch === 'universal') {
  console.error('[package-mac-app] --arch=universal is not supported because agent-host (Node) and media-runtime (ffmpeg/ffprobe) ship single-arch native binaries.')
  console.error('[package-mac-app] Please pass --arch=arm64 or --arch=x64.')
  process.exit(1)
}
if (!Object.hasOwn(ARCH_TARGETS, arch)) {
  console.error(`[package-mac-app] unsupported --arch "${arch}"; expected arm64 or x64`)
  process.exit(1)
}

const envName = readArg('--profile') ?? readArg('--env') ?? 'prod'
const runtime = prepareBrand(envName)
const version = runtime.appVersion || '1.0.0'
const skipSign = process.argv.includes('--skip-sign')

const appPath = join(REPO_ROOT, 'backend', 'cmd', 'desktop', 'build', 'bin', `${runtime.artifactPrefix}${APP_NAME_SUFFIX}`)
if (!existsSync(appPath)) {
  console.error(`[package-mac-app] missing application bundle: ${appPath}`)
  console.error('Run `npm run yuncanvas:build:mac` first (or `npm run yuncanvas:dist:mac`, which builds then packages).')
  process.exit(1)
}

assertBinaryArchitecture(appPath, runtime.artifactPrefix, arch)

// 随包 CLI：外部 Agent 一键接入执行的是 Contents/MacOS/cli/<cliName>。
// 必须在这里（overlay 生效、codesign 之前）编译：技能正文是 //go:embed、
// MCP 元信息是编译期常量，先 restore 或先签名都会打出旧品牌 / 破坏签名。
if (runtime.mcp?.cliName) {
  const cliDir = join(appPath, 'Contents', 'MacOS', 'cli')
  mkdirSync(cliDir, { recursive: true })
  const cliOut = join(cliDir, runtime.mcp.cliName)
  const cliEnv = {
    ...process.env,
    GOOS: 'darwin',
    GOARCH: arch === 'arm64' ? 'arm64' : 'amd64',
    // CLI 不依赖任何 cgo 包（go list -deps ./cmd/beeftv 为空），显式关闭才能
    // 在 x64 ↔ arm64 之间交叉编译；开着会在缺少交叉 C 工具链时直接失败。
    CGO_ENABLED: '0',
  }
  const cliBuild = spawnSync('go', ['build', '-trimpath', '-o', cliOut, './cmd/beeftv'], {
    cwd: join(REPO_ROOT, 'backend'),
    stdio: 'inherit',
    env: cliEnv,
  })
  if (cliBuild.status !== 0) {
    console.error(`[package-mac-app] failed to build bundled CLI (exit ${cliBuild.status})`)
    process.exit(1)
  }
  if (!existsSync(cliOut) || statSync(cliOut).size === 0) {
    console.error(`[package-mac-app] bundled CLI missing or empty: ${cliOut}`)
    process.exit(1)
  }
  console.log(`[package-mac-app] bundled CLI: Contents/MacOS/cli/${runtime.mcp.cliName}`)
} else {
  console.warn('[package-mac-app] profile has no mcp.cliName; skipping bundled CLI (one-click integration will be unavailable)')
}

// 1. Bundle the runtime contract. contract.go probes <exeDir>/yuncanvas-runtime.json and
// <exeDir>/../Resources/yuncanvas-runtime.json; inside an .app that second path is Contents/Resources.
const resourcesDir = join(appPath, 'Contents', 'Resources')
mkdirSync(resourcesDir, { recursive: true })
cpSync(RUNTIME_PATH, join(resourcesDir, 'yuncanvas-runtime.json'))
console.log(`[package-mac-app] contract -> ${join(resourcesDir, 'yuncanvas-runtime.json')} (env=${runtime.env})`)

// 模型能力覆盖表：bridge_catalog.go 依次探测 <exeDir>/model-capabilities.json、
// <exeDir>/../Resources/model-capabilities.json；.app 里后者就是 Contents/Resources。
const capabilityOverrideSrc = join(SHELL_ROOT, 'catalog', 'model-capabilities.json')
if (!existsSync(capabilityOverrideSrc)) {
  throw new Error(`[package-mac-app] missing model capability overrides: ${capabilityOverrideSrc}`)
}
const stagedOverrides = join(resourcesDir, 'model-capabilities.json')
cpSync(capabilityOverrideSrc, stagedOverrides)
try {
  const parsed = JSON.parse(readFileSync(stagedOverrides, 'utf8'))
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('root must be an object')
  for (const [model, entry] of Object.entries(parsed)) {
    if (!entry || typeof entry !== 'object' || Array.isArray(entry)) throw new Error(`entry for ${model} must be an object`)
  }
  console.log(`[package-mac-app] model capabilities -> ${stagedOverrides} (${Object.keys(parsed).length} model(s))`)
} catch (err) {
  throw new Error(`[package-mac-app] invalid model-capabilities.json: ${err.message}`)
}

// Official plugin packages must sit beside the binary just like the NSIS payload puts them next to the
// .exe: generation/registry.go probes <exeDir>/plugin-packages and <exeDir>/../Resources/plugin-packages.
const pluginSource = join(REPO_ROOT, 'plugin-packages')
if (existsSync(pluginSource)) {
  cpSync(pluginSource, join(resourcesDir, 'plugin-packages'), { recursive: true })
  console.log(`[package-mac-app] plugin-packages -> ${join(resourcesDir, 'plugin-packages')}`)
}

// Package agent-host (Node runtime + server.mjs) and media-runtime (ffmpeg/ffprobe) into Contents/Resources/agent-host.
const agentTarget = AGENT_TARGET_BY_ARCH[arch]
const agentHostDest = join(resourcesDir, 'agent-host')
rmSync(agentHostDest, { recursive: true, force: true })
const bunBin = findBun()
const nodeRuntimeDir = ensureMacNodeRuntime(arch)
const pathKey = Object.keys(process.env).find(k => k.toLowerCase() === 'path') ?? 'PATH'
const childPath = [dirname(bunBin), join(nodeRuntimeDir, 'bin'), process.env[pathKey] ?? ''].filter(Boolean).join(delimiter)
run(bunBin, [join(REPO_ROOT, 'scripts', 'package-agent-host.mjs'), agentTarget, agentHostDest], {
  cwd: REPO_ROOT,
  env: { ...process.env, [pathKey]: childPath, BEEFTV_NODE_RUNTIME: nodeRuntimeDir },
})
if (
  !existsSync(join(agentHostDest, 'runtime', 'bin', 'node')) ||
  !existsSync(join(agentHostDest, 'server.mjs')) ||
  !existsSync(join(agentHostDest, 'node_modules', '@earendil-works', 'pi-coding-agent', 'package.json'))
) {
  throw new Error(`[package-mac-app] agent-host payload incomplete under ${agentHostDest}`)
}

const mediaRuntimeDest = join(agentHostDest, 'media-runtime')
ensureMacMediaRuntime(arch, agentTarget, mediaRuntimeDest)
if (!existsSync(join(mediaRuntimeDest, 'ffmpeg')) || !existsSync(join(mediaRuntimeDest, 'ffprobe'))) {
  throw new Error(`[package-mac-app] media-runtime incomplete under ${mediaRuntimeDest}`)
}
console.log(`[package-mac-app] agent-host + media-runtime -> ${agentHostDest}`)

// 产物品牌清洗 + 反扫（与 Windows 打包共用同一份实现）。必须放在签名之前：
// 签名之后再改文件会让密封失效。
// 兼容说明：agent-host/media-runtime 在 macOS 上不存在（Windows 专属），
// 脚本内部按「存在才处理」跳过，不会因此失败。
run(process.execPath, [join(SHELL_ROOT, 'scripts', 'sanitize-payload-branding.mjs'), resourcesDir], {
  cwd: REPO_ROOT,
})

// 2. Pin the bundle identity before signing, so the signature covers the final plist.
patchInfoPlist(appPath, runtime, version)

// 3. Inside-out re-signing after the mutations: sign nested agent-host Mach-O binaries first
// (preserving ad-hoc media-runtime SHA-256 when signing ad-hoc), then seal the outer .app bundle.
if (skipSign) {
  console.warn('[package-mac-app] --skip-sign: leaving the bundle unsigned')
} else {
  const identity = (process.env.YUNCANVAS_MAC_SIGN_IDENTITY ?? '').trim() || '-'
  const entitlements = join(SHELL_ROOT, 'installers', 'mac.entitlements')
  const useHardenedRuntime = identity !== '-'
  const nestedBins = collectNestedMachOBinaries(agentHostDest, useHardenedRuntime ? '' : 'media-runtime')
  for (const bin of nestedBins) {
    const nestedArgs = ['--force', '--sign', identity]
    if (useHardenedRuntime) {
      nestedArgs.push('--options', 'runtime')
      if (existsSync(entitlements) && bin.endsWith('/node')) {
        nestedArgs.push('--entitlements', entitlements)
      }
    }
    run('codesign', [...nestedArgs, bin])
  }
  const outerArgs = ['--force', '--sign', identity]
  if (useHardenedRuntime) outerArgs.push('--options', 'runtime')
  if (existsSync(entitlements)) outerArgs.push('--entitlements', entitlements)
  run('codesign', [...outerArgs, appPath])
  run('codesign', ['--verify', '--deep', '--strict', appPath])
  console.log(`[package-mac-app] signed & verified with ${identity === '-' ? 'ad-hoc identity' : identity}`)
}

// 4. Stage the disk image: the .app plus the usual /Applications shortcut.
const stageDir = join(BUILD_DIR, 'mac-dmg-stage')
rmSync(stageDir, { recursive: true, force: true })
mkdirSync(stageDir, { recursive: true })
// `ditto` keeps resource forks, symlinks and the signature intact; cp -R can drop them.
// Use productName for the .app bundle name so macOS Finder / Launchpad displays the localized brand name.
const bundleDisplayAppName = `${runtime.productName || runtime.artifactPrefix}${APP_NAME_SUFFIX}`
run('ditto', [appPath, join(stageDir, bundleDisplayAppName)])
run('ln', ['-sf', '/Applications', join(stageDir, 'Applications')])

const installerPrefix = runtime.installerPrefix || runtime.protocolScheme || runtime.artifactPrefix
const outDmg = join(BUILD_DIR, `${installerPrefix}-${version}-${arch}.dmg`)
run('hdiutil', [
  'create',
  '-volname', runtime.productName || VOLUME_NAME_FALLBACK,
  '-srcfolder', stageDir,
  '-fs', 'HFS+',
  '-nospotlight',
  '-format', 'UDZO',
  '-ov',
  outDmg,
])

const sizeMB = (statSync(outDmg).size / (1024 * 1024)).toFixed(2)
console.log(`[package-mac-app] built: ${outDmg}`)
console.log(`[package-mac-app] size: ${sizeMB} MB | sha256: ${sha256(outDmg)}`)
console.log(`[package-mac-app] feed: publish under ${FEED_TYPE_BY_ARCH[arch]}`)
