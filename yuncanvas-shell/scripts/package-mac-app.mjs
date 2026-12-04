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
import { cpSync, existsSync, mkdirSync, readFileSync, rmSync, statSync } from 'node:fs'
import { spawnSync } from 'node:child_process'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { BUILD_DIR, prepareBrand, REPO_ROOT, RUNTIME_PATH } from './prepare-brand.mjs'

const SHELL_ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const APP_NAME_SUFFIX = '.app'
const VOLUME_NAME_FALLBACK = 'YundashiCanvas'
const PLIST_BUDDY = '/usr/libexec/PlistBuddy'
const MINIMUM_SYSTEM_VERSION = '11.0'

// `--arch` mirrors `wails -platform darwin/<arch>`: universal keeps both slices, arm64/x64 produce a
// thin bundle whose dmg name matches the updater release type (yuncanvas-macos-arm64 / -x64).
const ARCH_TARGETS = {
  universal: ['arm64', 'x86_64'],
  arm64: ['arm64'],
  x64: ['x86_64'],
}
const FEED_TYPE_BY_ARCH = {
  universal: 'yuncanvas-macos-arm64 and yuncanvas-macos-x64',
  arm64: 'yuncanvas-macos-arm64',
  x64: 'yuncanvas-macos-x64',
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

const arch = (readArg('--arch') ?? 'universal').trim().toLowerCase()
if (!Object.hasOwn(ARCH_TARGETS, arch)) {
  console.error(`[package-mac-app] unsupported --arch "${arch}"; expected universal, arm64 or x64`)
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

// 1. Bundle the runtime contract. contract.go probes <exeDir>/yuncanvas-runtime.json and
// <exeDir>/../Resources/yuncanvas-runtime.json; inside an .app that second path is Contents/Resources.
const resourcesDir = join(appPath, 'Contents', 'Resources')
mkdirSync(resourcesDir, { recursive: true })
cpSync(RUNTIME_PATH, join(resourcesDir, 'yuncanvas-runtime.json'))
console.log(`[package-mac-app] contract -> ${join(resourcesDir, 'yuncanvas-runtime.json')} (env=${runtime.env})`)

// Official plugin packages must sit beside the binary just like the NSIS payload puts them next to the
// .exe: generation/registry.go probes <exeDir>/plugin-packages and <exeDir>/../Resources/plugin-packages.
const pluginSource = join(REPO_ROOT, 'plugin-packages')
if (existsSync(pluginSource)) {
  cpSync(pluginSource, join(resourcesDir, 'plugin-packages'), { recursive: true })
  console.log(`[package-mac-app] plugin-packages -> ${join(resourcesDir, 'plugin-packages')}`)
}

// 2. Pin the bundle identity before signing, so the signature covers the final plist.
patchInfoPlist(appPath, runtime, version)

// 3. Re-sign after the mutations. An empty/absent identity means ad-hoc signing, which is enough for a
// local smoke run but not for distribution.
if (skipSign) {
  console.warn('[package-mac-app] --skip-sign: leaving the bundle unsigned')
} else {
  const identity = (process.env.YUNCANVAS_MAC_SIGN_IDENTITY ?? '').trim() || '-'
  const signArgs = ['--force', '--deep', '--sign', identity]
  const entitlements = join(SHELL_ROOT, 'installers', 'mac.entitlements')
  if (existsSync(entitlements)) signArgs.push('--entitlements', entitlements)
  run('codesign', [...signArgs, appPath])
  console.log(`[package-mac-app] signed with ${identity === '-' ? 'ad-hoc identity' : identity}`)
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
