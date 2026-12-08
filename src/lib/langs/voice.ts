import { speechAudio } from '@/controllers/langs.controller'

/**
 * The model voice of the languages mode (spec 004): the server's (Kokoro in English, Chatterbox in the others, with ~400 ms of silence
 * before, cached), each sentence fetched once per page; when the server does not answer, the browser's own voice says it.
 */

const urls = new Map<string, Promise<string>>()
let current: HTMLAudioElement | null = null

function audioUrl(text: string, locale: string): Promise<string> {
  const key = `${locale}|${text}`
  let url = urls.get(key)
  if (!url) {
    url = speechAudio(text, locale).then(blob => (typeof URL.createObjectURL === 'function' ? URL.createObjectURL(blob) : ''))
    url.catch(() => urls.delete(key))
    urls.set(key, url)
  }
  return url
}

/**
 * Pre-warms TTS audio blobs in background for upcoming Tutor steps so active playback has zero network delay (Spec 014 FR-009).
 */
export function prefetchVoice(texts: string[], locale: string): void {
  if (!locale) return
  const seen = new Set<string>()
  for (const raw of texts) {
    const clean = raw?.trim()
    if (!clean || seen.has(clean)) continue
    seen.add(clean)
    void audioUrl(clean, locale).catch(() => undefined)
    if (seen.size >= 6) break
  }
}

function pickBrowserVoice(synth: SpeechSynthesis, locale: string): SpeechSynthesisVoice | null {
  const voices = synth.getVoices?.() ?? []
  if (!voices.length || !locale) return null
  const norm = locale.toLowerCase()
  const lang = norm.split('-')[0]
  return (
    voices.find(v => v.lang.toLowerCase() === norm) ??
    voices.find(v => v.lang.toLowerCase().startsWith(`${lang}-`)) ??
    voices.find(v => v.lang.toLowerCase() === lang) ??
    null
  )
}

function browserVoice(text: string, locale: string, rate: number): Promise<void> {
  return new Promise(resolve => {
    const synth = typeof speechSynthesis === 'undefined' ? null : speechSynthesis
    if (!synth || typeof SpeechSynthesisUtterance === 'undefined') return resolve()
    const utterance = new SpeechSynthesisUtterance(text)
    utterance.lang = locale
    const matched = pickBrowserVoice(synth, locale)
    if (matched) utterance.voice = matched
    utterance.rate = rate
    utterance.onend = () => resolve()
    utterance.onerror = () => resolve()
    synth.cancel()
    synth.speak(utterance)
  })
}

/** Says the sentence and resolves when it ends (or could not be said). Supports slow (0.7×) and Callan fast (1.2×) paces. */
export async function say(text: string, locale: string, { slow = false, fast = false }: { slow?: boolean; fast?: boolean } = {}): Promise<void> {
  stop()
  const rate = slow ? 0.7 : fast ? 1.2 : 1
  let url: string
  try {
    url = await audioUrl(text, locale)
  } catch {
    return browserVoice(text, locale, rate)
  }
  await new Promise<void>(resolve => {
    const audio = new Audio(url)
    current = audio
    audio.playbackRate = rate
    audio.onended = () => resolve()
    audio.onerror = () => resolve()
    audio.play().catch(() => resolve())
  })
}

/** Says each sentence in turn, with a short pause between them (or double delivery when Callan fast_2x is active). */
export async function sayAll(texts: string[], locale: string, options: { slow?: boolean; fast?: boolean; repeatTwice?: boolean } = {}): Promise<void> {
  const queue = options.repeatTwice ? texts.flatMap(t => [t, t]) : texts
  for (const [n, text] of queue.entries()) {
    if (n > 0) await new Promise(resolve => setTimeout(resolve, options.fast ? 200 : 350))
    await say(text, locale, options)
  }
}

export function stop(): void {
  if (current) {
    current.pause()
    current = null
  }
  if (typeof speechSynthesis !== 'undefined') speechSynthesis.cancel()
}
