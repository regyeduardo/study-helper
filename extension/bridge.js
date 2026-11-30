/**
 * Minimal MV3 content script bridge between the Estudo web app and background.js.
 * Only injected on study.ryns.me, localhost, and 127.0.0.1. Never opens tabs.
 */
(() => {
  const CHANNEL = 'estudo-yt-ext'
  const runtime = typeof browser !== 'undefined' ? browser.runtime : chrome.runtime

  function isAllowedOrigin(origin) {
    return (
      origin === 'https://study.ryns.me' ||
      /^http:\/\/(localhost|127\.0\.0\.1)(:\d+)?$/.test(origin)
    )
  }

  window.addEventListener('message', event => {
    if (event.source !== window) return
    if (!isAllowedOrigin(event.origin)) return
    const data = event.data
    if (!data || data.channel !== CHANNEL || data.dir !== 'to-ext') return

    if (data.type === 'PING') {
      runtime.sendMessage({ type: 'PING' }, response => {
        const version = response && response.version ? response.version : '1.0.0'
        window.postMessage({ channel: CHANNEL, dir: 'to-app', type: 'PONG', id: data.id, version }, event.origin)
      })
      return
    }

    if (data.type === 'FETCH_CAPTION') {
      runtime.sendMessage({ type: 'FETCH_CAPTION', videoId: data.videoId, language: data.language || '' }, response => {
        const payload = response || { ok: false, errorCode: 'network', reason: 'A extensão não respondeu.' }
        window.postMessage(
          { channel: CHANNEL, dir: 'to-app', type: 'CAPTION_RESULT', id: data.id, ...payload },
          event.origin,
        )
      })
    }
  })
})()
