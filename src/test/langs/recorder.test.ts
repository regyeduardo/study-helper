import { describe, expect, it } from 'vitest'

import { encodeWav16kMono, micErrorMessage } from '@/lib/langs/recorder'

describe('gravador WAV 16 kHz mono e mensagens de erro de microfone', () => {
  it('codifica PCM 16-bit mono 16 kHz válido com cabeçalho RIFF/WAVE', () => {
    const samples = new Float32Array(1600) // 0.1 s at 16 kHz
    for (let i = 0; i < samples.length; i++) samples[i] = Math.sin((2 * Math.PI * 440 * i) / 16000) * 0.5
    const bytes = encodeWav16kMono(samples, 16000)
    const view = new DataView(bytes.buffer)
    expect(String.fromCharCode(bytes[0], bytes[1], bytes[2], bytes[3])).toBe('RIFF')
    expect(String.fromCharCode(bytes[8], bytes[9], bytes[10], bytes[11])).toBe('WAVE')
    expect(view.getUint16(20, true)).toBe(1) // PCM
    expect(view.getUint16(22, true)).toBe(1) // mono
    expect(view.getUint32(24, true)).toBe(16000) // 16 kHz
    expect(view.getUint16(34, true)).toBe(16) // 16-bit
    expect(bytes.byteLength).toBe(44 + 1600 * 2)
  })

  it('faz downsample de 48 kHz para 16 kHz', () => {
    const samples = new Float32Array(4800) // 0.1 s at 48 kHz
    const bytes = encodeWav16kMono(samples, 48000)
    expect(bytes.byteLength).toBe(44 + 1600 * 2)
  })

  it('traduz erros reais de microfone para português claro', () => {
    expect(micErrorMessage(Object.assign(new Error('denied'), { name: 'NotAllowedError' }))).toMatch(/permissão/i)
    expect(micErrorMessage(Object.assign(new Error('missing'), { name: 'NotFoundError' }))).toMatch(/microfone/i)
    expect(micErrorMessage(Object.assign(new Error('busy'), { name: 'NotReadableError' }))).toMatch(/outro aplicativo|ocupado/i)
    expect(micErrorMessage(Object.assign(new Error('insecure'), { name: 'SecurityError' }))).toMatch(/HTTPS|segur/i)
  })
})
