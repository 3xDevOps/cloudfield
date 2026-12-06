/** The rate and length `dictation.transcribe` and `dictation.stream` take. */
export const speechRate = 16_000
export const maxSeconds = 120

export function joined(a: Float32Array, b: Float32Array): Float32Array {
  const out = new Float32Array(a.length + b.length)
  out.set(a)
  out.set(b, a.length)
  return out
}

/**
 * Averages each output sample's span of input: decimating from 44.1 or 48 kHz by picking samples would alias.
 * Fed a recording in pieces, the outputs joined are what one call with the whole recording returns.
 */
export function resampler(from: number): (input: Float32Array) => Float32Array {
  const ratio = from / speechRate
  let held = new Float32Array(0)
  let base = 0
  let made = 0
  return (input) => {
    const span = joined(held, input)
    const length = Math.min(Math.floor((base + span.length) / ratio), maxSeconds * speechRate)
    const output = new Float32Array(Math.max(0, length - made))
    for (let i = made; i < length; i++) {
      const start = Math.floor(i * ratio)
      const end = Math.max(start + 1, Math.floor((i + 1) * ratio))
      let sum = 0
      for (let j = start; j < end; j++) sum += span[j - base]
      output[i - made] = sum / (end - start)
    }
    made += output.length
    const next = Math.min(Math.floor(made * ratio), base + span.length)
    held = span.slice(next - base)
    base = next
    return output
  }
}

/** PCM 16-bit little-endian, clipped to [-1, 1]. */
export function pcm16(samples: Float32Array): Uint8Array {
  const bytes = new Uint8Array(samples.length * 2)
  const view = new DataView(bytes.buffer)
  for (let i = 0; i < samples.length; i++) {
    const s = Math.max(-1, Math.min(1, samples[i]))
    view.setInt16(i * 2, s < 0 ? s * 0x8000 : s * 0x7fff, true)
  }
  return bytes
}

/** RIFF PCM 16-bit little-endian mono at `speechRate`. */
export function encodeWav(samples: Float32Array): Uint8Array {
  const bytes = new Uint8Array(44 + samples.length * 2)
  const view = new DataView(bytes.buffer)
  const text = (at: number, value: string) => {
    for (let i = 0; i < value.length; i++) view.setUint8(at + i, value.charCodeAt(i))
  }
  text(0, 'RIFF')
  view.setUint32(4, 36 + samples.length * 2, true)
  text(8, 'WAVE')
  text(12, 'fmt ')
  view.setUint32(16, 16, true)
  view.setUint16(20, 1, true)
  view.setUint16(22, 1, true)
  view.setUint32(24, speechRate, true)
  view.setUint32(28, speechRate * 2, true)
  view.setUint16(32, 2, true)
  view.setUint16(34, 16, true)
  text(36, 'data')
  view.setUint32(40, samples.length * 2, true)
  bytes.set(pcm16(samples), 44)
  return bytes
}

export function base64(bytes: Uint8Array): string {
  let binary = ''
  for (let i = 0; i < bytes.length; i += 0x8000) binary += String.fromCharCode(...bytes.subarray(i, i + 0x8000))
  return btoa(binary)
}
