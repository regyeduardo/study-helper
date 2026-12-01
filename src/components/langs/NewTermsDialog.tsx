import { useState } from 'react'

import { Dialog } from '@/components/ui/Dialog'
import { addTerms, type AddTermsResult, langsMessage } from '@/controllers/langs.controller'

const MAX_TERMS = 50

/**
 * "+ Palavra ou termo" (spec 011 / US3):
 * Allows adding 1..50 standalone words, phrasal verbs, collocations, idioms or grammar structures
 * (one per line). Queries the global cross-user catalog first (0 tokens on hit) and batches only
 * genuinely new terms into 1 single compact AI call.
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
  const [error, setError] = useState<string | null>(null)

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
      title={`Adicionar palavras ou termos em ${languageName}`}
      onClose={busy ? () => undefined : onClose}
      footer={
        <>
          <button className="btn quiet" disabled={busy} onClick={onClose}>
            Cancelar
          </button>
          <button className="btn primary" disabled={!can} onClick={() => void send()}>
            {busy ? 'Adicionando…' : `Adicionar (${lines.length || 0})`}
          </button>
        </>
      }
    >
      <div className="db lg-newtext">
        <label>
          Palavras, expressões ou estruturas (uma por linha)
          <textarea
            className="input"
            rows={7}
            autoFocus
            disabled={busy}
            placeholder={'Ex.:\ntake off\nused to\nmind the gap\nunderneath'}
            value={raw}
            onChange={event => setRaw(event.target.value)}
            aria-describedby="lg-newterms-help"
          />
        </label>
        <p id="lg-newterms-help" className={`lg-count ${tooMany ? 'bad' : ''}`}>
          {lines.length} de {MAX_TERMS} itens · O que já estiver no catálogo é reaproveitado na hora sem custo de IA.
        </p>
        {busy && (
          <p className="lg-speak-status" role="status">
            <span className="spin" aria-hidden="true" />
            <span>Buscando no catálogo global e preparando os cards dos itens novos…</span>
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
