import { useState } from 'react'
import { Icon } from '@/components/ui/Icon'

export interface YoutubeFallbackDialogProps {
  videoUrl: string
  reason: string
  canUsePaidAI: boolean
  onConfirmPaid(): void
  onManualPaste(transcript: string): void
  onRetry(): void
  onClose(): void
}

/**
 * Spec 010 US3 (FR-012): Explicit confirmation dialog shown when all free YouTube caption
 * routes fail. Guarantees zero silent spending on paid AI video analysis.
 */
export function YoutubeFallbackDialog({
  videoUrl,
  reason,
  canUsePaidAI,
  onConfirmPaid,
  onManualPaste,
  onRetry,
  onClose,
}: YoutubeFallbackDialogProps) {
  const [pasting, setPasting] = useState(false)
  const [manualText, setManualText] = useState('')

  return (
    <div className="modal-back" role="presentation" onClick={event => event.target === event.currentTarget && onClose()}>
      <div className="modal yt-fallback-modal" role="dialog" aria-modal="true" aria-labelledby="yt-fallback-title">
        <div className="modal-head">
          <h2 id="yt-fallback-title">Legenda gratuita indisponível</h2>
          <button type="button" className="ibtn" aria-label="Fechar" onClick={onClose}>
            <Icon name="x" />
          </button>
        </div>
        <div className="modal-body">
          <div className="banner" role="alert">
            <Icon name="info" />
            <span>{reason}</span>
          </div>
          <p className="muted yt-fallback-url">{videoUrl}</p>
          <p className="yt-fallback-note">
            Nada foi cobrado em IA. Escolha como prefere continuar:
          </p>

          {!pasting ? (
            <div className="yt-fallback-actions">
              {canUsePaidAI && (
                <button type="button" className="btn primary" onClick={onConfirmPaid}>
                  Analisar vídeo com IA (usa créditos de IA)
                </button>
              )}
              <button type="button" className="btn" onClick={() => setPasting(true)}>
                Colar transcrição manualmente
              </button>
              <button type="button" className="btn" onClick={onRetry}>
                Tentar novamente
              </button>
            </div>
          ) : (
            <div className="field">
              <label htmlFor="yt-manual-transcript">Cole a transcrição do vídeo</label>
              <textarea
                id="yt-manual-transcript"
                className="input"
                rows={6}
                placeholder="Cole aqui o texto ou a transcrição copiada do YouTube…"
                value={manualText}
                onChange={event => setManualText(event.target.value)}
              />
              <div className="yt-fallback-paste-btns">
                <button
                  type="button"
                  className="btn primary"
                  disabled={!manualText.trim()}
                  onClick={() => onManualPaste(manualText.trim())}
                >
                  Usar transcrição colada
                </button>
                <button type="button" className="btn" onClick={() => setPasting(false)}>
                  Voltar
                </button>
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}
