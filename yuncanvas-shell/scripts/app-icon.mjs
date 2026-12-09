#!/usr/bin/env node
// 云大师画布应用图标工具（Layer 1）。
//
// 背景：Windows 任务栏会按 DPI 选取 24/32/48 等小尺寸帧，只要这些帧的
// DIB 头、像素区或 AND 掩码有一处不规范，任务栏就会退化成「黑块 + 零星色点」，
// 而标题栏 16×16 看起来仍然正常。上游流程里有两个坑：
//   1. 交给 rcedit 重写图标资源时，它会按「头 + 掩码」计算 128/256 帧的
//      GRPICONDIRENTRY.bytesInRes，漏掉像素区，写出的图标组目录是坏的；
//   2. 若 build/windows/icon.ico 缺失，Wails 会用 build/appicon.png 自行生成
//      一份全 PNG 帧的 ico，小尺寸帧同样不可靠。
//
// 因此这里统一负责两件事：
//   generate     从 assets/appicon.png 重新合成 16/24/32/48/64/128/256 全 32bpp RGBA 帧，
//                像素按预乘 alpha 做面积平均缩放（避免暗边），AND 掩码由 alpha 推导；
//   verify-exe   解析 PE 的 RT_GROUP_ICON / RT_ICON，确认 exe 内嵌图标尺寸齐全、
//                bytesInRes 与真实资源长度一致、像素与期望 ico 一致。
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { deflateSync, inflateSync } from 'node:zlib'

const __dirname = dirname(fileURLToPath(import.meta.url))
export const SHELL_ROOT = resolve(__dirname, '..')
export const ICON_SIZES = [16, 24, 32, 48, 64, 128, 256]
export const MASTER_ICON = join(SHELL_ROOT, 'assets', 'appicon.png')
export const ICON_ICO = join(SHELL_ROOT, 'assets', 'icon.ico')

// ---------- PNG 编解码（仅覆盖图标所需的 8 位 RGB/RGBA 非隔行图） ----------

const CRC_TABLE = (() => {
  const table = new Int32Array(256)
  for (let n = 0; n < 256; n++) {
    let c = n
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1
    table[n] = c
  }
  return table
})()

function crc32(buf) {
  let c = -1
  for (let i = 0; i < buf.length; i++) c = CRC_TABLE[(c ^ buf[i]) & 0xff] ^ (c >>> 8)
  return (c ^ -1) >>> 0
}

function pngChunk(type, data) {
  const len = Buffer.alloc(4)
  len.writeUInt32BE(data.length)
  const typeBuf = Buffer.from(type, 'ascii')
  const crc = Buffer.alloc(4)
  crc.writeUInt32BE(crc32(Buffer.concat([typeBuf, data])))
  return Buffer.concat([len, typeBuf, data, crc])
}

export function encodePNG(width, height, rgba) {
  const stride = width * 4
  const raw = Buffer.alloc((stride + 1) * height)
  for (let y = 0; y < height; y++) {
    raw[y * (stride + 1)] = 0
    rgba.copy(raw, y * (stride + 1) + 1, y * stride, (y + 1) * stride)
  }
  const ihdr = Buffer.alloc(13)
  ihdr.writeUInt32BE(width, 0)
  ihdr.writeUInt32BE(height, 4)
  ihdr[8] = 8 // bit depth
  ihdr[9] = 6 // RGBA
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    pngChunk('IHDR', ihdr),
    pngChunk('IDAT', deflateSync(raw, { level: 9 })),
    pngChunk('IEND', Buffer.alloc(0)),
  ])
}

export function decodePNG(buf) {
  let pos = 8
  let width = 0
  let height = 0
  let bitDepth = 0
  let colorType = 0
  const idat = []
  while (pos + 8 <= buf.length) {
    const len = buf.readUInt32BE(pos)
    const type = buf.toString('ascii', pos + 4, pos + 8)
    const data = buf.subarray(pos + 8, pos + 8 + len)
    if (type === 'IHDR') {
      width = data.readUInt32BE(0)
      height = data.readUInt32BE(4)
      bitDepth = data[8]
      colorType = data[9]
      if (data[12] !== 0) throw new Error('interlaced PNG is not supported')
    } else if (type === 'IDAT') {
      idat.push(data)
    } else if (type === 'IEND') {
      break
    }
    pos += 12 + len
  }
  if (bitDepth !== 8) throw new Error(`unsupported PNG bit depth: ${bitDepth}`)
  const channels = colorType === 6 ? 4 : colorType === 2 ? 3 : 0
  if (!channels) throw new Error(`unsupported PNG color type: ${colorType}`)
  const raw = inflateSync(Buffer.concat(idat))
  const stride = width * channels
  const out = Buffer.alloc(width * height * 4)
  const prev = Buffer.alloc(stride)
  const line = Buffer.alloc(stride)
  let p = 0
  for (let y = 0; y < height; y++) {
    const filter = raw[p++]
    raw.copy(line, 0, p, p + stride)
    p += stride
    for (let i = 0; i < stride; i++) {
      const a = i >= channels ? line[i - channels] : 0
      const b = prev[i]
      const c = i >= channels ? prev[i - channels] : 0
      let v = line[i]
      if (filter === 1) v += a
      else if (filter === 2) v += b
      else if (filter === 3) v += (a + b) >> 1
      else if (filter === 4) {
        const pp = a + b - c
        const pa = Math.abs(pp - a)
        const pb = Math.abs(pp - b)
        const pc = Math.abs(pp - c)
        v += pa <= pb && pa <= pc ? a : pb <= pc ? b : c
      }
      line[i] = v & 0xff
    }
    line.copy(prev)
    for (let x = 0; x < width; x++) {
      const o = (y * width + x) * 4
      if (channels === 4) {
        line.copy(out, o, x * 4, x * 4 + 4)
      } else {
        out[o] = line[x * 3]
        out[o + 1] = line[x * 3 + 1]
        out[o + 2] = line[x * 3 + 2]
        out[o + 3] = 255
      }
    }
  }
  return { width, height, rgba: out }
}

// ---------- 缩放：预乘 alpha 后做面积平均，避免透明边缘发黑 ----------

export function resizeArea(rgba, srcW, srcH, dstW, dstH) {
  const out = Buffer.alloc(dstW * dstH * 4)
  const xRatio = srcW / dstW
  const yRatio = srcH / dstH
  for (let y = 0; y < dstH; y++) {
    const y0 = Math.floor(y * yRatio)
    const y1 = Math.max(y0 + 1, Math.floor((y + 1) * yRatio))
    for (let x = 0; x < dstW; x++) {
      const x0 = Math.floor(x * xRatio)
      const x1 = Math.max(x0 + 1, Math.floor((x + 1) * xRatio))
      let r = 0
      let g = 0
      let b = 0
      let a = 0
      let count = 0
      for (let sy = y0; sy < y1 && sy < srcH; sy++) {
        for (let sx = x0; sx < x1 && sx < srcW; sx++) {
          const s = (sy * srcW + sx) * 4
          const alpha = rgba[s + 3] / 255
          r += rgba[s] * alpha
          g += rgba[s + 1] * alpha
          b += rgba[s + 2] * alpha
          a += alpha
          count++
        }
      }
      const o = (y * dstW + x) * 4
      if (!count || a === 0) continue
      out[o] = Math.round(r / a)
      out[o + 1] = Math.round(g / a)
      out[o + 2] = Math.round(b / a)
      out[o + 3] = Math.round((a / count) * 255)
    }
  }
  return out
}

// ---------- ICO 写出：32bpp BGRA DIB + AND 掩码 ----------

export function encodeIcoFrame(rgba, size) {
  const maskRowBytes = Math.ceil(size / 32) * 4
  const header = Buffer.alloc(40)
  header.writeUInt32LE(40, 0)
  header.writeInt32LE(size, 4)
  header.writeInt32LE(size * 2, 8) // XOR + AND 两段
  header.writeUInt16LE(1, 12)
  header.writeUInt16LE(32, 14)
  header.writeUInt32LE(0, 16) // BI_RGB
  header.writeUInt32LE(size * size * 4, 20) // 仅像素区，不含掩码
  const pixels = Buffer.alloc(size * size * 4)
  for (let y = 0; y < size; y++) {
    const srcRow = size - 1 - y // DIB 自下而上
    for (let x = 0; x < size; x++) {
      const s = (srcRow * size + x) * 4
      const o = (y * size + x) * 4
      pixels[o] = rgba[s + 2]
      pixels[o + 1] = rgba[s + 1]
      pixels[o + 2] = rgba[s]
      pixels[o + 3] = rgba[s + 3]
    }
  }
  const mask = Buffer.alloc(maskRowBytes * size)
  for (let y = 0; y < size; y++) {
    const srcRow = size - 1 - y
    for (let x = 0; x < size; x++) {
      // 1 = 透明
      if (rgba[(srcRow * size + x) * 4 + 3] === 0) mask[y * maskRowBytes + (x >> 3)] |= 0x80 >> (x & 7)
    }
  }
  return Buffer.concat([header, pixels, mask])
}

export function encodeIco(frames) {
  const header = Buffer.alloc(6 + frames.length * 16)
  header.writeUInt16LE(0, 0)
  header.writeUInt16LE(1, 2)
  header.writeUInt16LE(frames.length, 4)
  let offset = header.length
  frames.forEach((frame, i) => {
    const o = 6 + i * 16
    header[o] = frame.size === 256 ? 0 : frame.size
    header[o + 1] = frame.size === 256 ? 0 : frame.size
    header.writeUInt16LE(1, o + 4)
    header.writeUInt16LE(32, o + 6)
    header.writeUInt32LE(frame.data.length, o + 8)
    header.writeUInt32LE(offset, o + 12)
    offset += frame.data.length
  })
  return Buffer.concat([header, ...frames.map((frame) => frame.data)])
}

// ---------- ICO 读回：统一成 RGBA 便于比对 ----------

export function readIcoFrames(buf) {
  const count = buf.readUInt16LE(4)
  const frames = []
  for (let i = 0; i < count; i++) {
    const o = 6 + i * 16
    const size = buf[o] || 256
    const bitCount = buf.readUInt16LE(o + 6)
    const bytes = buf.readUInt32LE(o + 8)
    const offset = buf.readUInt32LE(o + 12)
    const data = buf.subarray(offset, offset + bytes)
    frames.push({ size, bitCount, data, rgba: decodeFrameToRGBA(data, size) })
  }
  return frames
}

function decodeFrameToRGBA(data, size) {
  if (data.subarray(0, 4).toString('hex') === '89504e47') return decodePNG(data).rgba
  const biSize = data.readUInt32LE(0)
  const pixels = biSize
  const rgba = Buffer.alloc(size * size * 4)
  for (let y = 0; y < size; y++) {
    const srcRow = size - 1 - y
    for (let x = 0; x < size; x++) {
      const s = pixels + (srcRow * size + x) * 4
      const o = (y * size + x) * 4
      rgba[o] = data[s + 2]
      rgba[o + 1] = data[s + 1]
      rgba[o + 2] = data[s]
      rgba[o + 3] = data[s + 3]
    }
  }
  return rgba
}

// ---------- generate ----------

export function generateIcon({ master = MASTER_ICON, out = ICON_ICO, sizes = ICON_SIZES } = {}) {
  if (!existsSync(master)) throw new Error(`[app-icon] master icon not found: ${master}`)
  const source = decodePNG(readFileSync(master))
  const frames = sizes.map((size) => ({
    size,
    data: encodeIcoFrame(resizeArea(source.rgba, source.width, source.height, size, size), size),
  }))
  writeFileSync(out, encodeIco(frames))
  return { source, frames, out }
}

// ---------- verify-exe：解析 PE 资源里的图标组 ----------

function readPEIconGroup(exePath) {
  const b = readFileSync(exePath)
  const peOff = b.readUInt32LE(0x3c)
  if (b.toString('ascii', peOff, peOff + 4) !== 'PE\0\0') throw new Error('not a PE file')
  const coff = peOff + 4
  const numSections = b.readUInt16LE(coff + 2)
  const sizeOptHdr = b.readUInt16LE(coff + 16)
  const opt = coff + 20
  const magic = b.readUInt16LE(opt)
  const ddOff = opt + (magic === 0x20b ? 112 : 96)
  const rsrcRva = b.readUInt32LE(ddOff + 2 * 8)
  if (!rsrcRva) throw new Error('no resource directory')
  const secOff = opt + sizeOptHdr
  const sections = []
  for (let i = 0; i < numSections; i++) {
    const s = secOff + i * 40
    sections.push({
      vsize: b.readUInt32LE(s + 8),
      vaddr: b.readUInt32LE(s + 12),
      rawSize: b.readUInt32LE(s + 16),
      rawPtr: b.readUInt32LE(s + 20),
    })
  }
  const rvaToOff = (rva) => {
    for (const s of sections) {
      const span = Math.max(s.vsize, s.rawSize)
      if (rva >= s.vaddr && rva < s.vaddr + span) return rva - s.vaddr + s.rawPtr
    }
    throw new Error(`unmapped RVA 0x${rva.toString(16)}`)
  }
  const dirBase = rvaToOff(rsrcRva)
  const entries = (dirOff) => {
    const named = b.readUInt16LE(dirOff + 12)
    const ids = b.readUInt16LE(dirOff + 14)
    const out = []
    for (let i = 0; i < named + ids; i++) {
      const e = dirOff + 16 + i * 8
      const id = b.readUInt32LE(e)
      const offToData = b.readUInt32LE(e + 4)
      out.push({ id, sub: (offToData & 0x80000000) !== 0, off: dirBase + (offToData & 0x7fffffff) })
    }
    return out
  }
  const dataEntry = (dirOff) => {
    const rva = b.readUInt32LE(dirOff)
    return { off: rvaToOff(rva), size: b.readUInt32LE(dirOff + 4) }
  }

  let group = null
  for (const type of entries(dirBase)) {
    if (type.id !== 14) continue
    for (const g of entries(type.off)) {
      for (const lang of entries(g.off)) group = dataEntry(lang.off)
    }
  }
  if (!group) throw new Error('RT_GROUP_ICON not found')

  const icons = new Map()
  for (const type of entries(dirBase)) {
    if (type.id !== 3) continue
    for (const ic of entries(type.off)) {
      for (const lang of entries(ic.off)) icons.set(ic.id, dataEntry(lang.off))
    }
  }

  const count = b.readUInt16LE(group.off + 4)
  const frames = []
  for (let i = 0; i < count; i++) {
    const e = group.off + 6 + i * 14
    const size = b[e] || 256
    const declaredBytes = b.readUInt32LE(e + 8)
    const nID = b.readUInt16LE(e + 12)
    const icon = icons.get(nID)
    if (!icon) throw new Error(`RT_ICON #${nID} referenced by group is missing`)
    frames.push({
      size,
      bitCount: b.readUInt16LE(e + 6),
      declaredBytes,
      actualBytes: icon.size,
      data: b.subarray(icon.off, icon.off + icon.size),
    })
  }
  return frames
}

export function verifyExeIcon(exePath, { expectIco = ICON_ICO } = {}) {
  const problems = []
  const frames = readPEIconGroup(exePath)
  const expected = readIcoFrames(readFileSync(expectIco))
  const expectedBySize = new Map(expected.map((frame) => [frame.size, frame]))
  const sizes = frames.map((frame) => frame.size).sort((a, b) => a - b)

  const missing = ICON_SIZES.filter((size) => !sizes.includes(size))
  if (missing.length) problems.push(`缺少尺寸帧: ${missing.join(', ')}`)

  for (const frame of frames) {
    if (frame.bitCount !== 32) problems.push(`${frame.size}×${frame.size} 不是 32bpp（实际 ${frame.bitCount}）`)
    // rcedit 会把 bytesInRes 写成「头 + 掩码」，漏掉像素区，任务栏据此截断解码。
    if (frame.declaredBytes !== frame.actualBytes) {
      problems.push(`${frame.size}×${frame.size} bytesInRes=${frame.declaredBytes}，真实资源=${frame.actualBytes}`)
    }
    const want = expectedBySize.get(frame.size)
    if (!want) continue
    const got = decodeFrameToRGBA(frame.data, frame.size)
    let maxDiff = 0
    for (let i = 0; i < got.length; i++) {
      const diff = Math.abs(got[i] - want.rgba[i])
      if (diff > maxDiff) maxDiff = diff
    }
    if (maxDiff > 2) problems.push(`${frame.size}×${frame.size} 像素与 assets/icon.ico 不一致（最大通道差 ${maxDiff}）`)
  }
  return { frames, problems }
}

// ---------- CLI ----------

function main() {
  const [cmd, ...rest] = process.argv.slice(2)
  if (cmd === 'generate') {
    const { source, frames, out } = generateIcon()
    console.log(`[app-icon] source ${source.width}×${source.height} -> ${out}`)
    for (const frame of frames) {
      const rgba = decodeFrameToRGBA(frame.data, frame.size)
      let opaque = 0
      for (let i = 3; i < rgba.length; i += 4) if (rgba[i] > 200) opaque++
      const ratio = ((opaque / (frame.size * frame.size)) * 100).toFixed(1)
      console.log(`[app-icon] ${frame.size}×${frame.size} 32bpp bytes=${frame.data.length} 不透明占比=${ratio}%`)
    }
    return
  }
  if (cmd === 'verify-exe') {
    const exePath = rest[0]
    if (!exePath) throw new Error('usage: app-icon.mjs verify-exe <exe> [--expect <ico>]')
    const idx = rest.indexOf('--expect')
    const expectIco = idx !== -1 ? rest[idx + 1] : ICON_ICO
    const { frames, problems } = verifyExeIcon(exePath, { expectIco })
    for (const frame of frames) {
      console.log(`[app-icon] exe ${frame.size}×${frame.size} bpp=${frame.bitCount} bytesInRes=${frame.declaredBytes} 实际=${frame.actualBytes}`)
    }
    if (problems.length) {
      console.error('[app-icon] FAILED:')
      for (const problem of problems) console.error('  -', problem)
      process.exit(1)
    }
    console.log('[app-icon] exe 图标校验通过')
    return
  }
  throw new Error(`Unknown command: ${cmd ?? '(none)'}. Expected: generate | verify-exe`)
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    main()
  } catch (error) {
    console.error(`[app-icon] ${error instanceof Error ? error.message : String(error)}`)
    process.exit(1)
  }
}
