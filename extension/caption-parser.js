/**
 * Pure YouTube caption selector, JSON3/XML parser, and rolling-caption deduplicator.
 * Shared by the MV3 background worker and Vitest unit tests.
 */

export function baseLang(code) {
  return String(code || '')
    .trim()
    .toLowerCase()
    .replace(/^a[-_.]/, '')
    .split(/[-_]/)[0]
}

export function extractYoutubeId(raw) {
  const value = String(raw || '').trim()
  if (/^[A-Za-z0-9_-]{11}$/.test(value)) return value
  try {
    const u = new URL(/^https?:\/\//i.test(value) ? value : `https://${value}`)
    const host = u.hostname.toLowerCase().replace(/^(www\.|m\.)/, '')
    if (host === 'youtu.be') {
      const seg = u.pathname.split('/').filter(Boolean)[0] || ''
      return /^[A-Za-z0-9_-]{11}$/.test(seg) ? seg : ''
    }
    if (host === 'youtube.com' || host === 'youtube-nocookie.com') {
      const v = u.searchParams.get('v')
      if (v && /^[A-Za-z0-9_-]{11}$/.test(v)) return v
      const parts = u.pathname.split('/').filter(Boolean)
      if (parts.length >= 2 && ['shorts', 'live', 'embed', 'v'].includes(parts[0])) {
        return /^[A-Za-z0-9_-]{11}$/.test(parts[1]) ? parts[1] : ''
      }
    }
  } catch {
    return ''
  }
  return ''
}

export function pickCaptionTrack(tracks, preferredLang = '') {
  if (!Array.isArray(tracks) || tracks.length === 0) return null
  const normalized = tracks
    .filter(t => t && typeof t.baseUrl === 'string' && t.baseUrl.length > 0)
    .map(t => ({
      baseUrl: t.baseUrl,
      languageCode: String(t.languageCode || ''),
      base: baseLang(t.languageCode),
      auto: t.kind === 'asr',
    }))
  if (normalized.length === 0) return null

  const want = baseLang(preferredLang)
  const targetLang = want || (normalized.find(t => t.auto)?.base ?? normalized[0].base)

  const matching = normalized.filter(t => t.base === targetLang)
  if (matching.length > 0) {
    return matching.find(t => !t.auto) ?? matching[0]
  }
  return normalized.find(t => !t.auto) ?? normalized[0]
}

export function decodeHtmlEntities(text) {
  return String(text || '')
    .replace(/&amp;/g, '&')
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&quot;/g, '"')
    .replace(/&#39;|&apos;/g, "'")
    .replace(/&#(\d+);/g, (_, num) => String.fromCodePoint(Number(num)))
    .replace(/&#x([0-9a-fA-F]+);/g, (_, hex) => String.fromCodePoint(parseInt(hex, 16)))
}

export function parseJson3Captions(raw) {
  const data = typeof raw === 'string' ? JSON.parse(raw) : raw
  const events = Array.isArray(data?.events) ? data.events : []
  const lines = []
  for (const ev of events) {
    if (!Array.isArray(ev?.segs)) continue
    const line = ev.segs
      .map(seg => String(seg?.utf8 || ''))
      .join('')
      .replace(/\s+/g, ' ')
      .trim()
    if (line) lines.push(line)
  }
  return lines.join('\n')
}

export function parseXmlCaptions(xml) {
  const lines = []
  const re = /<(?:text|p)\b[^>]*>([\s\S]*?)<\/(?:text|p)>/gi
  let match
  while ((match = re.exec(String(xml || ''))) !== null) {
    const cleaned = decodeHtmlEntities(match[1].replace(/<[^>]+>/g, ' '))
      .replace(/\s+/g, ' ')
      .trim()
    if (cleaned) lines.push(cleaned)
  }
  return lines.join('\n')
}

export function collapseRepeats(line) {
  const kept = []
  const keys = []
  for (const word of String(line || '').trim().split(/\s+/).filter(Boolean)) {
    kept.push(word)
    keys.push(word.toLowerCase())
    const maxSize = Math.min(12, Math.floor(keys.length / 2))
    for (let size = maxSize; size >= 3; size--) {
      let same = true
      for (let off = 1; off <= size; off++) {
        if (keys[keys.length - off] !== keys[keys.length - size - off]) {
          same = false
          break
        }
      }
      if (same) {
        kept.splice(kept.length - size, size)
        keys.splice(keys.length - size, size)
        break
      }
    }
  }
  return kept.join(' ')
}

export function cleanTranscript(raw, isAuto = false) {
  const seen = new Set()
  const out = []
  for (const rawLine of String(raw || '').split('\n')) {
    const line = (isAuto ? collapseRepeats(rawLine) : rawLine).trim()
    if (!line) continue
    const key = line.toLowerCase().replace(/\s+/g, ' ')
    if (seen.has(key)) continue
    seen.add(key)
    out.push(line)
  }
  return out.join('\n').trim()
}

export function extractInitialPlayerResponse(html) {
  const marker = 'ytInitialPlayerResponse'
  const idx = String(html || '').indexOf(marker)
  if (idx < 0) return null
  const start = html.indexOf('{', idx)
  if (start < 0) return null
  let depth = 0
  let inString = false
  let escaped = false
  for (let i = start; i < html.length; i++) {
    const ch = html[i]
    if (inString) {
      if (escaped) escaped = false
      else if (ch === '\\') escaped = true
      else if (ch === '"') inString = false
      continue
    }
    if (ch === '"') inString = true
    else if (ch === '{') depth++
    else if (ch === '}') {
      depth--
      if (depth === 0) {
        try {
          return JSON.parse(html.slice(start, i + 1))
        } catch {
          return null
        }
      }
    }
  }
  return null
}
