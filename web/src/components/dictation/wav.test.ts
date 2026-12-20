import { joined, pcm16, resampler } from '@/components/dictation/wav'

// The whole-recording averaging the server has always been sent.
function averaged(input: Float32Array, from: number): Float32Array {
  const ratio = from / 16_000
  return Float32Array.from({ length: Math.floor(input.length / ratio) }, (_, i) => {
    const start = Math.floor(i * ratio)
    const end = Math.max(start + 1, Math.floor((i + 1) * ratio))
    let sum = 0
    for (let j = start; j < end; j++) sum += input[j]
    return sum / (end - start)
  })
}

describe('resampler', () => {
  it.each([44_100, 48_000])('gives from %i Hz in pieces, joined, sample for sample what the whole recording gives', (rate) => {
    const input = Float32Array.from({ length: rate * 3 + 123 }, (_, i) => Math.sin(i / 7) * 0.8)
    const whole = resampler(rate)(input)
    expect(whole).toEqual(averaged(input, rate))

    const step = resampler(rate)
    const sizes = [4096, 128, 1, 5000, 333, 2]
    let pieces: Float32Array = new Float32Array(0)
    for (let at = 0, n = 0; at < input.length; n++) {
      const size = sizes[n % sizes.length]
      pieces = joined(pieces, step(input.subarray(at, at + size)))
      at += size
    }
    expect(pieces).toEqual(whole)
  })
})

describe('pcm16', () => {
  it('writes little-endian 16-bit samples clipped to full scale', () => {
    const view = new DataView(pcm16(Float32Array.of(0, 1, -1, 2, -0.5)).buffer)
    expect([0, 1, 2, 3, 4].map((i) => view.getInt16(i * 2, true))).toEqual([0, 32767, -32768, 32767, -16384])
  })
})
