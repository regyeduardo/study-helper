import { useEffect, useState } from 'react'

import { Dialog } from '@/components/ui/Dialog'
import { addTerms, type AddTermsResult, langsMessage } from '@/controllers/langs.controller'

const MAX_TERMS = 50

/**
 * "+ Estudar termo ou tópico específico" (Spec 013 / FR-011):
 * Unified entry point for standalone words, phrasal verbs, collocations, idioms AND grammar topics
 * (e.g., "Present Perfect vs Past Simple", "Preposições in / on / at").
 * Queries the global cross-user catalog first (0 tokens on hit) and batches genuinely new items in 1 AI call.
 */
export function NewTermsDialog({
  code,
  languageName,
  onClose,
  onAdded,
}: {
  code: string
  languageName: string
  onClose: () => void
  onAdded: (result: AddTermsResult) => void
}) {
  const [raw, setRaw] = useState('')
  const [busy, setBusy] = useState(false)
  const [waitSec, setWaitSec] = useState(0)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    if (!busy) {
      setWaitSec(0)
      return
    }
    const start = Date.now()
    const timer = window.setInterval(() => setWaitSec(Math.floor((Date.now() - start) / 1000)), 500)
    return () => window.clearInterval(timer)
  }, [busy])

  const lines = [
    ...new Set(
      raw
        .split(/\r?\n/)
        .map(line => line.trim().replace(/\s+/g, ' '))
        .filter(Boolean),
    ),
  ]
  const tooMany = lines.length > MAX_TERMS
  const can = lines.length > 0 && !tooMany && !busy

  const send = async () => {
    if (!can) return
    setBusy(true)
    setError(null)
    try {
      const result = await addTerms(code, lines)
      onAdded(result)
    } catch (failure) {
      setError(langsMessage(failure))
      setBusy(false)
    }
  }

  return (
    <Dialog
      title={`Estudar termo ou tópico específico em ${languageName}`}
      onClose={busy ? () => undefined : onClose}
      footer={
        <>
          <button className="btn quiet" disabled={busy} onClick={onClose}>
            Cancelar
          </button>
          <button className="btn primary" disabled={!can} onClick={() => void send()}>
            {busy ? 'Preparando…' : `Adicionar (${lines.length || 0})`}
          </button>
        </>
      }
    >
      <div className="db lg-newtext">
        <label>
          Palavras, expressões ou tópicos de gramática (um por linha)
          <textarea
            className="input"
            rows={7}
            autoFocus
            disabled={busy}
            placeholder={'Ex.:\ntake off\nPresent Perfect vs Past Simple\nPreposições in / on / at\nmind the gap'}
            value={raw}
            onChange={event => setRaw(event.target.value)}
            aria-describedby="lg-newterms-help"
          />
        </label>
        <p id="lg-newterms-help" className={`lg-count ${tooMany ? 'bad' : ''}`}>
          {lines.length} de {MAX_TERMS} itens · O que já estiver no catálogo é reaproveitado na hora sem custo de IA.
        </p>
        {busy && (
          <p className="lg-speak-status" role="status" aria-live="polite">
            <span className="spin" aria-hidden="true" />
            <span>
              Buscando no catálogo global e preparando moldes e cards dos itens novos{waitSec >= 2 ? ` (${waitSec}s · continua processando)` : '…'}
            </span>
          </p>
        )}
        {error && (
          <p className="lg-error" role="alert">
            {error}
          </p>
        )}
      </div>
    </Dialog>
  )
}
