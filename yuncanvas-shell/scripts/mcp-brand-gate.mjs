#!/usr/bin/env node
/**
 * MCP 零品牌泄露门禁（Layer 1）。
 *
 * 必须在本仓的 brand-overlay 生效期间运行：脚本会先把 `backend/cmd/beeftv` 编译成
 * `<cliName>`，再通过 stdio 拉起 `<cliName> mcp serve`，对一个本地 mock 工作区做
 * 真实协议握手，逐项断言：
 *   1. initialize.serverInfo.name === profile.mcp.serverName；
 *   2. tools/list 里出现 <serverName>.discover / <serverName>.call，且序列化结果零品牌；
 *   3. resources/list 正常应答；
 *   4. agent.guide 返回的技能全文零品牌；
 *   5. `<envPrefix>_*` 与旧 `BEEFTV_*` 各跑一次（含 BASE_URL 与 DATA_DIR 两条路径）。
 *
 * 用法：
 *   node yuncanvas-shell/scripts/mcp-brand-gate.mjs [--env prod]
 * 退出码：0 = 全绿；1 = 有断言失败。
 */
import { createHash } from 'node:crypto'
import { spawn, spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { delimiter, join, resolve } from 'node:path'
import { prepareBrand, REPO_ROOT, RUNTIME_PATH } from './prepare-brand.mjs'

const args = process.argv.slice(2)
function flag(name, fallback) {
  const withEquals = args.find((item) => item.startsWith(`--${name}=`))
  if (withEquals) return withEquals.slice(name.length + 3)
  const index = args.indexOf(`--${name}`)
  if (index !== -1 && args[index + 1]) return args[index + 1]
  return fallback
}

const envName = flag('env', 'prod')
const runtime = prepareBrand(envName)
const mcp = runtime.mcp
if (!mcp) {
  console.error('[mcp-brand-gate] profile 缺少 mcp 段，无法执行门禁')
  process.exit(1)
}

// 与 MCP 覆写保持同一份豁免口径：这些是真实协议/域名/数据目录/内部包路径。
const GATE_EXEMPT = [
  'beeftv.plugin/v2',
  '.beeftv-plugin',
  // skillhub 投稿协议的能力标签枚举（服务端校验值），改名会被拒稿。
  'beeftv.canvas',
  'BEEFTV_PROVISION_CANCELLED',
  '/beeftv/app/',
  'beeftv.cn',
  'beeftv.app',
  '.beeftv',
  'internal/beeftv',
  'X-BeefTV',
  'X-Beeftv',
  // ---- 白牌分支（uyaogui）额外豁免 ----
  // 登录/业务域名已拆分为 canvas.uyaogui.com 与 token.uyaogui.com，
  // 旧 utoken 域名 token.yundashi.com 不再豁免：它一旦出现在 CLI 产物里就是残留。
  // Go 包路径（-trimpath 后仍是 module 路径）：内部实现名，不对用户可见。
  'infinite-canvas/backend/internal/yundashi',
  // 运行时管线变量名与契约文件名：内部标识，改掉会破坏读写。
  'YUNCANVAS_RUNTIME_CONFIG',
  'YUNCANVAS_APP_VERSION',
  'YUNCANVAS_UPDATE_RELEASE_TYPE',
  'YUNCANVAS_UPDATE_FEED_URL',
  'yuncanvas-runtime.json',
  'yuncanvas-shell',
  '__YUNCANVAS_BRAND__',
]

const GATE_DIR = join(REPO_ROOT, 'yuncanvas-shell', '.yuncanvas-build', 'mcp-gate')
const cliPath = join(GATE_DIR, process.platform === 'win32' ? `${mcp.cliName}.exe` : mcp.cliName)
const LOCAL_TOOL_PATHS = [
  join(REPO_ROOT, '.local', 'bin'),
  join(REPO_ROOT, '.local', 'tools', 'go', 'bin'),
  join(REPO_ROOT, '.local', 'tools', 'bun'),
  join(REPO_ROOT, '.local', 'tools', 'mingw64', 'bin'),
].filter(existsSync)

function withLocalTools(env) {
  if (LOCAL_TOOL_PATHS.length === 0) return env
  const pathKey = Object.keys(env).find((key) => key.toLowerCase() === 'path') ?? 'PATH'
  return { ...env, [pathKey]: [...LOCAL_TOOL_PATHS, env[pathKey] ?? ''].filter(Boolean).join(delimiter) }
}

function maskBrand(text) {
  let out = text
  for (const token of GATE_EXEMPT) out = out.split(token).join('‹exempt›')
  return out
}

// 白牌分支：同时拦上游 BeefTV 与「云大师 / Yundashi / yuncanvas」两套品牌名。
// 豁免项（共用后端域名、Go 包路径、内部变量名）先挖空，避免误拦。
const BRAND_PATTERNS = [
  /(?<![A-Za-z0-9_])beeftv(?![A-Za-z0-9_])/giu,
  /(?<![A-Za-z0-9_])yundashi(?![A-Za-z0-9_])/giu,
  /(?<![A-Za-z0-9_])yuncanvas(?![A-Za-z0-9_])/giu,
  /云大师/gu,
  // 旧产品展示名（v1.0.0 起为「友画」）：CLI/MCP 产物里出现即为漏改。
  /友药柜画布/gu,
]

function findBrandHits(text) {
  const hits = []
  const masked = maskBrand(text)
  for (const pattern of BRAND_PATTERNS) {
    let match
    while ((match = pattern.exec(masked)) !== null) {
      hits.push(masked.slice(Math.max(0, match.index - 40), match.index + 40).replace(/\s+/gu, ' '))
      if (hits.length >= 6) return hits
    }
  }
  return hits
}

// ---------- 1. 编译 CLI（必须在 overlay 生效期间，embed 才带新文本） ----------
function buildCli() {
  const serverNameSource = readFileSync(join(REPO_ROOT, 'backend/internal/agentconnect/launch.go'), 'utf8')
  if (serverNameSource.includes('const ServerName = "beeftv"')) {
    throw new Error('overlay 未生效：请先执行 applyOverlay(runtime) 再跑本门禁（或使用 npm run yuncanvas:build）')
  }
  mkdirSync(GATE_DIR, { recursive: true })
  const result = spawnSyncGo(['build', '-trimpath', '-o', cliPath, './cmd/beeftv'], join(REPO_ROOT, 'backend'))
  if (result !== 0) throw new Error(`go build ./cmd/beeftv 失败（exit ${result}）`)
  if (!existsSync(cliPath)) throw new Error(`CLI 未生成：${cliPath}`)
}

function spawnSyncGo(goArgs, cwd) {
  const res = spawnSync('go', goArgs, {
    cwd,
    stdio: 'inherit',
    shell: process.platform === 'win32',
    env: withLocalTools({ ...process.env }),
  })
  return res.status ?? 1
}

// ---------- 2. 真实操作层目录（discover / canvas.digest 的真正文案来源） ----------
// 直接 import 真实注册表与 FormatDigest，拿到「外部 Agent 会看到的那份 JSON/文本」，
// 而不是手写几个中性 op 自欺欺人。探针是构建期临时文件，跑完立即删除。
const PROBE_DIR = join(REPO_ROOT, 'backend', 'gateprobe-tmp')
const PROBE_SOURCE = `package main

import (
	"encoding/json"
	"os"

	"infinite-canvas/backend/internal/creativebible"
	"infinite-canvas/backend/internal/operations"
)

func main() {
	registry := operations.NewRegistry(nil, nil)
	operations.RegisterDefaultOps(registry)
	bible := creativebible.Bible{
		ScopeKind: "canvas", ScopeID: "gate", Title: "门禁样张", Revision: 3,
		Logline: "一名修画师在旧城修复失落的壁画。", VisualStyle: "赛博水墨", ColorPalette: "青金与朱砂",
		CameraRules: "推轨为主，少切。", Taboos: "避免血腥特写。",
		Characters: []creativebible.CharacterEntry{{ID: "c1", Name: "阿青", Appearance: "短发、布衣", Wardrobe: "青色长衫", Voice: "低哑"}},
		Locations:  []creativebible.LocationEntry{{ID: "l1", Name: "旧城墙", Description: "斑驳壁画与脚手架"}},
	}
	payload := map[string]any{
		"ops":        registry.List(operations.ExternalCaller(false)),
		"namespaces": operations.DefaultNamespaces(),
		"digest":     creativebible.FormatDigest(bible),
	}
	enc, err := json.Marshal(payload)
	if err != nil {
		os.Stderr.WriteString(err.Error())
		os.Exit(1)
	}
	os.Stdout.Write(enc)
}
`

function dumpRegistryCatalog() {
  mkdirSync(PROBE_DIR, { recursive: true })
  writeFileSync(join(PROBE_DIR, 'main.go'), PROBE_SOURCE, 'utf8')
  const res = spawnSync('go', ['run', './gateprobe-tmp'], {
    cwd: join(REPO_ROOT, 'backend'),
    shell: process.platform === 'win32',
    env: withLocalTools({ ...process.env }),
    encoding: 'utf8',
    maxBuffer: 32 << 20,
  })
  if (res.status !== 0) throw new Error(`注册表探针失败（exit ${res.status}）：${(res.stderr ?? '').slice(-400)}`)
  const catalog = JSON.parse(res.stdout)
  if (!Array.isArray(catalog.ops) || catalog.ops.length === 0) throw new Error('注册表探针返回空 ops')
  if (typeof catalog.digest !== 'string' || catalog.digest === '') throw new Error('注册表探针返回空 digest')
  console.error(`[mcp-brand-gate] 真实操作层目录：${catalog.ops.length} 个 op，digest ${catalog.digest.length} 字符`)
  return catalog
}

function removeProbe() {
  try {
    rmSync(PROBE_DIR, { recursive: true, force: true })
  } catch (error) {
    console.warn(`[mcp-brand-gate] 临时探针目录未删除（请手工清理 ${PROBE_DIR}）：${error.message}`)
  }
}

// ---------- 2. mock 工作区 ----------
function guideText() {
  const skillPath = join(REPO_ROOT, 'backend/internal/agentguide/skilldata', `${mcp.skillPrefix}-canvas`, 'SKILL.md')
  return existsSync(skillPath) ? readFileSync(skillPath, 'utf8') : ''
}

function startMockWorkspace(catalog) {
  const ops = catalog.ops
  const guide = guideText()
  const server = createServer((request, response) => {
    const url = new URL(request.url, 'http://127.0.0.1')
    const send = (payload) => {
      response.writeHead(200, { 'content-type': 'application/json' })
      response.end(JSON.stringify(payload))
    }
    if (url.pathname === '/ops' && request.method === 'GET') {
      send({ code: 0, data: { ops, namespaces: catalog.namespaces } })
      return
    }
    if (url.pathname === '/business/tools') {
      send({ code: 0, data: { tools: [] } })
      return
    }
    if (url.pathname === '/ops/agent.guide' && request.method === 'POST') {
      send({ code: 0, data: { name: mcp.skillPrefix + '-canvas', version: 'gate', contentHash: 'gate', text: guide } })
      return
    }
    // canvas.digest 用真实 FormatDigest 的输出作答：断言的就是成品文本本身。
    if (url.pathname === '/ops/canvas.digest' && request.method === 'POST') {
      send({ code: 0, data: { digest: catalog.digest, revision: 3 } })
      return
    }
    if (url.pathname.startsWith('/ops/') && request.method === 'POST') {
      send({ code: 0, data: { ok: true } })
      return
    }
    response.writeHead(404, { 'content-type': 'application/json' })
    response.end(JSON.stringify({ code: 404, reason: 'not_found', msg: 'gate mock' }))
  })
  return new Promise((resolvePromise) => {
    server.listen(0, '127.0.0.1', () => resolvePromise({ server, port: server.address().port }))
  })
}

// ---------- 3. MCP stdio 客户端 ----------
function createClient(env) {
  const child = spawn(cliPath, ['mcp', 'serve'], {
    env,
    stdio: ['pipe', 'pipe', 'pipe'],
    windowsHide: true,
  })
  let buffer = ''
  let stderr = ''
  const pending = new Map()
  child.stdout.on('data', (chunk) => {
    buffer += chunk.toString('utf8')
    let index
    while ((index = buffer.indexOf('\n')) >= 0) {
      const line = buffer.slice(0, index).trim()
      buffer = buffer.slice(index + 1)
      if (!line) continue
      let message
      try {
        message = JSON.parse(line)
      } catch {
        continue
      }
      if (message.id !== undefined && pending.has(message.id)) {
        pending.get(message.id)(message)
        pending.delete(message.id)
      }
    }
  })
  child.stderr.on('data', (chunk) => {
    stderr += chunk.toString('utf8')
  })
  const request = (id, method, params) =>
    new Promise((resolvePromise, rejectPromise) => {
      const timer = setTimeout(() => {
        pending.delete(id)
        rejectPromise(new Error(`MCP ${method} 超时；stderr=${stderr.slice(-400)}`))
      }, 20_000)
      pending.set(id, (message) => {
        clearTimeout(timer)
        resolvePromise(message)
      })
      child.stdin.write(`${JSON.stringify({ jsonrpc: '2.0', id, method, params })}\n`)
    })
  const notify = (method, params) => {
    child.stdin.write(`${JSON.stringify({ jsonrpc: '2.0', method, params })}\n`)
  }
  return { child, request, notify, stderrText: () => stderr }
}

async function closeClient(client) {
  try {
    client.child.stdin.end()
  } catch {
    /* ignore */
  }
  await new Promise((resolvePromise) => {
    const timer = setTimeout(() => {
      try {
        client.child.kill('SIGKILL')
      } catch {
        /* ignore */
      }
      resolvePromise()
    }, 3_000)
    client.child.once('exit', () => {
      clearTimeout(timer)
      resolvePromise()
    })
  })
}

// ---------- 4. 单轮断言 ----------
async function runCase(name, env) {
  const client = createClient(env)
  const checks = []
  let observedServerInfo = null
  let observedToolNames = []
  const record = (ok, label, detail) => checks.push({ ok, label, detail })
  try {
    const init = await client.request(1, 'initialize', {
      protocolVersion: '2024-11-05',
      capabilities: {},
      clientInfo: { name: 'mcp-brand-gate', version: '1.0.0' },
    })
    const serverInfo = init.result?.serverInfo ?? {}
    observedServerInfo = serverInfo
    record(serverInfo.name === mcp.serverName, 'serverInfo.name', serverInfo.name)
    record(serverInfo.version === runtime.appVersion, 'serverInfo.version=appVersion', `${serverInfo.version} vs ${runtime.appVersion}`)
    record(!findBrandHits(JSON.stringify(serverInfo)).length, 'serverInfo 零品牌', serverInfo)
    client.notify('notifications/initialized', {})

    const tools = await client.request(2, 'tools/list', {})
    const toolList = tools.result?.tools ?? []
    const names = toolList.map((tool) => tool.name)
    observedToolNames = names
    record(names.includes(`${mcp.serverName}.discover`), 'tools 含 discover', names.slice(0, 8))
    record(names.includes(`${mcp.serverName}.call`), 'tools 含 call', names.slice(0, 8))
    const toolHits = findBrandHits(JSON.stringify(tools.result ?? {}))
    record(toolHits.length === 0, 'tools/list 零品牌', toolHits)

    const resources = await client.request(3, 'resources/list', {})
    record(resources.error === undefined || resources.error?.code === -32601, 'resources/list 应答', resources.error ?? 'ok')
    record(findBrandHits(JSON.stringify(resources.error ?? resources.result ?? {})).length === 0, 'resources 应答零品牌', null)

    let guide = null
    if (names.includes('agent.guide')) {
      const call = await client.request(4, 'tools/call', { name: 'agent.guide', arguments: {} })
      guide = (call.result?.content ?? []).map((item) => item.text ?? '').join('\n')
      record((guide ?? '').length > 0, 'agent.guide 有返回', `${(guide ?? '').length} chars`)
      const guideHits = findBrandHits(guide ?? '')
      record(guideHits.length === 0, 'agent.guide 零品牌', guideHits)
    } else {
      record(false, 'agent.guide 未注册', names)
    }

    // discover 是「其余 90% 工具」的唯一入口，返回的是真实 /ops 目录里的 summary 与参数 schema。
    let discoverText = null
    if (names.includes(`${mcp.serverName}.discover`)) {
      const discoverCalls = [
        ['discover 分类目录', {}],
        ['discover category=workspace', { category: 'workspace' }],
        ['discover query=upscale', { query: 'upscale' }],
      ]
      let discoverId = 100
      const scanned = []
      for (const [label, callArgs] of discoverCalls) {
        const call = await client.request(discoverId++, 'tools/call', { name: `${mcp.serverName}.discover`, arguments: callArgs })
        const text = (call.result?.content ?? []).map((item) => item.text ?? '').join('\n')
        scanned.push(text)
        record(call.error === undefined && text.length > 0, `${label} 有返回`, call.error ?? `${text.length} chars`)
        const hits = findBrandHits(text)
        record(hits.length === 0, `${label} 零品牌`, hits)
      }
      discoverText = scanned.join('\n')
    } else {
      record(false, `${mcp.serverName}.discover 未注册`, names)
    }

    // canvas.digest 的返回是 creativebible.FormatDigest 的真实输出。
    let digestText = null
    if (names.includes('canvas.digest')) {
      const call = await client.request(200, 'tools/call', { name: 'canvas.digest', arguments: {} })
      digestText = (call.result?.content ?? []).map((item) => item.text ?? '').join('\n')
      record(call.error === undefined && digestText.length > 0, 'canvas.digest 有返回', call.error ?? `${digestText.length} chars`)
      const hits = findBrandHits(digestText)
      record(hits.length === 0, 'canvas.digest 零品牌', hits)
    } else {
      record(false, 'canvas.digest 未注册', names)
    }

    return {
      name,
      ok: checks.every((check) => check.ok),
      checks,
      guide,
      discoverText,
      digestText,
      serverInfo: observedServerInfo,
      toolNames: observedToolNames,
    }
  } catch (error) {
    record(false, '协议异常', error.message)
    return { name, ok: false, checks, guide: null, discoverText: null, digestText: null, serverInfo: observedServerInfo, toolNames: observedToolNames }
  } finally {
    await closeClient(client)
  }
}

// DATA_DIR 场景：Windows 的运行时描述文件放在 home 下，按 dataDir 哈希命名。
function prepareDataDirScene(baseURL) {
  const home = resolve(GATE_DIR, 'home')
  // Go 侧是 filepath.Abs → filepath.Clean → ToLower → sha256；这里保持同一路径分隔符与原样大小写折叠。
  const dataDir = resolve(GATE_DIR, 'data')
  mkdirSync(home, { recursive: true })
  mkdirSync(dataDir, { recursive: true })
  const digest = createHash('sha256').update(dataDir.toLowerCase()).digest('hex')
  const payload = { baseUrl: baseURL, pid: process.pid, version: 'gate', dataDirHash: digest }
  const runtimeDirs = ['.beeftv', runtime.runtimeDirName ?? '.yundashi-canvas']
  for (const dir of runtimeDirs) {
    const target = join(home, dir, 'runtime')
    mkdirSync(target, { recursive: true })
    writeFileSync(join(target, `${digest}.json`), JSON.stringify(payload, null, 2), 'utf8')
  }
  return { home, dataDir }
}

async function main() {
  buildCli()
  let server = null
  let catalog = null
  try {
    catalog = dumpRegistryCatalog()
    const started = await startMockWorkspace(catalog)
    server = started.server
    const baseURL = `http://127.0.0.1:${started.port}`
    const scene = prepareDataDirScene(baseURL)
    const baseEnv = {
      ...process.env,
      YUNCANVAS_RUNTIME_CONFIG: RUNTIME_PATH,
      [process.platform === 'win32' ? 'USERPROFILE' : 'HOME']: scene.home,
      // 旧防御：避免继承开发机真实工作区地址，保证每轮都走本次注入的配置。
    }
    for (const key of Object.keys(baseEnv)) {
      if (/^(?:YUNCANVAS|BEEFTV)_(?:BASE_URL|DATA_DIR|CLIENT_ID|CLIENT_TOKEN|CLIENT_TOKEN_FILE|OWNER_TOKEN|DESKTOP_TOKEN)$/u.test(key)) {
        delete baseEnv[key]
      }
    }

    const runs = []
    runs.push(await runCase('新前缀 BASE_URL', { ...baseEnv, [`${mcp.envPrefix}_BASE_URL`]: baseURL }))
    runs.push(await runCase('旧前缀 BASE_URL（回退）', { ...baseEnv, BEEFTV_BASE_URL: baseURL }))
    runs.push(await runCase('新前缀 DATA_DIR', { ...baseEnv, [`${mcp.envPrefix}_DATA_DIR`]: scene.dataDir }))
    runs.push(await runCase('旧前缀 DATA_DIR（回退）', { ...baseEnv, BEEFTV_DATA_DIR: scene.dataDir }))

    const binaryHint = readFileSync(cliPath).toString('latin1')
    const binaryUtf8 = readFileSync(cliPath).toString('utf8')
    const binaryUtf16 = readFileSync(cliPath).toString('utf16le')
    // -trimpath 生效后，CLI 里不应再出现本机仓库目录名（白牌场景该目录名本身就带另一套品牌）。
    const repoDirName = REPO_ROOT.split(/[\\/]/u).filter(Boolean).pop() ?? ''
    const parentDirName = REPO_ROOT.split(/[\\/]/u).filter(Boolean).slice(-2, -1)[0] ?? ''
    const binaryChecks = [
      { ok: !binaryHint.includes('beeftv.discover'), label: '二进制不含 beeftv.discover' },
      { ok: !binaryHint.includes('beeftv.call'), label: '二进制不含 beeftv.call' },
      { ok: !binaryHint.includes('BeefTV 画布工作方法'), label: '二进制不含上游技能正文' },
      // 白牌分支：另一套品牌名同样不能编进 CLI
      { ok: !binaryUtf8.includes('云大师'), label: '二进制不含「云大师」' },
      { ok: !binaryUtf8.includes('YundashiCanvas'), label: '二进制不含 YundashiCanvas' },
      { ok: !binaryUtf8.includes('yundashi-canvas'), label: '二进制不含 yundashi-canvas' },
      // 路径泄露：-trimpath 后仍带本机源码目录说明编译参数丢了。
      {
        ok: !(repoDirName && (binaryUtf8.includes(repoDirName) || binaryUtf16.includes(repoDirName))),
        label: `二进制不含本机源码路径（${repoDirName || 'n/a'}）`,
      },
      {
        ok: !(parentDirName && (binaryUtf8.includes(parentDirName) || binaryUtf16.includes(parentDirName))),
        label: `二进制不含上级目录名（${parentDirName || 'n/a'}）`,
      },
    ]

    const ok = runs.every((run) => run.ok) && binaryChecks.every((check) => check.ok)
    const sample = runs[0]
    const summary = {
      ok,
      env: envName,
      serverName: mcp.serverName,
      cliName: mcp.cliName,
      envPrefix: mcp.envPrefix,
      skillPrefix: mcp.skillPrefix,
      appVersion: runtime.appVersion,
      catalog: { ops: catalog.ops.length, digestChars: catalog.digest.length },
      evidence: {
        serverInfo: sample?.serverInfo ?? null,
        toolNames: sample?.toolNames ?? [],
        digest: (sample?.digestText ?? '').slice(0, 180),
      },
      runs: runs.map((run) => ({
        name: run.name,
        ok: run.ok,
        checks: run.checks.map((check) => ({ ok: check.ok, label: check.label, detail: check.ok ? undefined : check.detail })),
      })),
      binaryChecks,
    }
    console.log(JSON.stringify(summary, null, 2))
    if (!ok) {
      console.error('[mcp-brand-gate] FAILED')
      process.exitCode = 1
      return
    }
    console.error('[mcp-brand-gate] PASSED：MCP 元信息、工具名、agent.guide、discover、canvas.digest、env 双读全部零品牌')
  } finally {
    if (server) await new Promise((resolvePromise) => server.close(resolvePromise))
    removeProbe()
  }
}

main().catch((error) => {
  console.error('[mcp-brand-gate] ERROR:', error.message)
  process.exit(1)
})
