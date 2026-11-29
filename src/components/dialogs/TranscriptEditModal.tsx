// FR-087 (T212): modal de edição manual da transcrição (opção B + D + E).
import { diffWords } from 'diff'
import { type KeyboardEvent, useEffect, useId, useMemo, useRef, useState } from 'react'

import type { RecordingData, TranscriptBlock } from '@/types/domain'
import { Icon } from '@/components/ui/Icon'
import {
  changedBlockIndices,
  clearTranscriptDraft,
  findTermOccurrences,
  loadTranscriptEditCache,
  replaceSelectedOccurrences,
  saveTranscriptDraft,
  tokenizeSpeech,
} from '@/lib/transcription/edit-transcript'
import { clockTime, speakerName } from '@/lib/transcription/export'
import '@/styles/transcript-edit.css'

const TONES = 4
const DEFER_AFTER = 12

type EditTab = 'atual' | 'mudado'

export interface TranscriptEditModalProps {
  fileId: string
  name: string
  recording: RecordingData
  onPlay?(seconds: number): void
  onConfirm(nextTexts: string[]): Promise<boolean>
  onClose(): void
}

const sameTerm = (a: string, b: string) => a.trim().toLocaleLowerCase('pt-BR') === b.trim().toLocaleLowerCase('pt-BR')

export function TranscriptEditModal({ fileId, name, recording, onPlay, onConfirm, onClose }: TranscriptEditModalProps) {
  const dialogRef = useRef<HTMLDialogElement>(null)
  const replaceInputRef = useRef<HTMLInputElement>(null)
  const titleId = useId()
  const atualTabId = useId()
  const mudadoTabId = useId()
  const replaceId = useId()

  const savedTexts = useMemo(() => recording.blocks.map(block => block.text), [recording.blocks])
  const initialCache = useMemo(() => loadTranscriptEditCache(fileId, recording.blocks), [fileId, recording.blocks])

  const [aiOriginal] = useState<string[]>(() => initialCache.aiOriginal)
  const [workingTexts, setWorkingTexts] = useState<string[]>(() => initialCache.draft ?? savedTexts)
  const [tab, setTab] = useState<EditTab>('atual')
  const [filter, setFilter] = useState('')
  const [showDiff, setShowDiff] = useState(true)
  const [editingIndex, setEditingIndex] = useState<number | null>(null)
  const [editingDraft, setEditingDraft] = useState('')
  const [activeTerm, setActiveTerm] = useState('')
  const [termLocked, setTermLocked] = useState(false)
  const [replacement, setReplacement] = useState('')
  const [uncheckedIds, setUncheckedIds] = useState<Set<string>>(() => new Set())
  const [batchNotice, setBatchNotice] = useState<string | null>(null)
  const [activeAudioIndex, setActiveAudioIndex] = useState(0)
  const [saving, setSaving] = useState(false)

  // Open as native modal dialog; fall back to `open` attribute where showModal is absent (jsdom).
  useEffect(() => {
    const el = dialogRef.current
    if (!el) return
    if (!el.open) {
      if (typeof el.showModal === 'function') el.showModal()
      else el.setAttribute('open', '')
    }
    return () => {
      if (el.open) {
        el.returnValue = ''
        if (typeof el.close === 'function') el.close()
        else el.removeAttribute('open')
      }
    }
  }, [])

  // Persist unconfirmed working draft to browser cache on every change.
  const updateWorking = (next: string[]) => {
    setWorkingTexts(next)
    saveTranscriptDraft(fileId, recording.blocks, next)
  }

  const workingBlocks: TranscriptBlock[] = useMemo(
    () => recording.blocks.map((block, index) => ({ ...block, text: workingTexts[index] ?? block.text })),
    [recording.blocks, workingTexts],
  )

  const changedIndices = useMemo(() => changedBlockIndices(savedTexts, workingTexts), [savedTexts, workingTexts])
  const changedSet = useMemo(() => new Set(changedIndices), [changedIndices])
  const differsFromAi = useMemo(
    () => aiOriginal.length === workingTexts.length && aiOriginal.some((text, index) => text !== workingTexts[index]),
    [aiOriginal, workingTexts],
  )

  const occurrences = useMemo(
    () => (activeTerm.trim() ? findTermOccurrences(workingBlocks, recording.speakers, activeTerm) : []),
    [activeTerm, workingBlocks, recording.speakers],
  )

  const selectedIds = useMemo(
    () => new Set(occurrences.filter(item => !uncheckedIds.has(item.id)).map(item => item.id)),
    [occurrences, uncheckedIds],
  )

  const speakerIds = useMemo(() => recording.speakers.map(speaker => speaker.id), [recording.speakers])

  const visibleIndices = useMemo(() => {
    const base = tab === 'mudado' ? changedIndices : recording.blocks.map((_, index) => index)
    const q = filter.trim().toLocaleLowerCase('pt-BR')
    if (!q) return base
    return base.filter(index => {
      const block = workingBlocks[index]
      const who = block.speaker ? speakerName(recording, block.speaker).toLocaleLowerCase('pt-BR') : ''
      return block.text.toLocaleLowerCase('pt-BR').includes(q) || who.includes(q)
    })
  }, [tab, changedIndices, recording, workingBlocks, filter])

  const selectTerm = (term: string, lock: boolean) => {
    const clean = term.trim()
    if (!clean) return
    setBatchNotice(null)
    if (!sameTerm(clean, activeTerm)) {
      setActiveTerm(clean)
      setReplacement(clean)
      setUncheckedIds(new Set())
    }
    if (lock) setTermLocked(true)
  }

  const onWordHover = (word: string) => {
    if (termLocked || editingIndex !== null) return
    selectTerm(word, false)
  }

  const onWordClick = (word: string) => {
    selectTerm(word, true)
    replaceInputRef.current?.focus()
    replaceInputRef.current?.select()
  }

  const onSpeechMouseUp = () => {
    if (editingIndex !== null) return
    const picked = window.getSelection?.()?.toString().trim()
    if (picked && picked.length <= 120) {
      selectTerm(picked, true)
    }
  }

  const clearTerm = () => {
    setActiveTerm('')
    setReplacement('')
    setTermLocked(false)
    setUncheckedIds(new Set())
    setBatchNotice(null)
  }

  const toggleOccurrence = (id: string) => {
    setUncheckedIds(prev => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }

  const applyBatch = () => {
    if (!selectedIds.size || !activeTerm.trim()) return
    const count = selectedIds.size
    const next = replaceSelectedOccurrences(workingTexts, occurrences, selectedIds, replacement)
    updateWorking(next)
    setTermLocked(false)
    setActiveTerm('')
    setReplacement('')
    setUncheckedIds(new Set())
    setBatchNotice(count === 1 ? '1 ocorrência atualizada no rascunho.' : `${count} ocorrências atualizadas no rascunho.`)
  }

  const startSpeechEdit = (index: number) => {
    setEditingIndex(index)
    setEditingDraft(workingTexts[index] ?? '')
  }

  const saveSpeechEdit = () => {
    if (editingIndex === null) return
    const next = [...workingTexts]
    next[editingIndex] = editingDraft
    updateWorking(next)
    setEditingIndex(null)
    setEditingDraft('')
  }

  const cancelSpeechEdit = () => {
    setEditingIndex(null)
    setEditingDraft('')
  }

  const undoSpeech = (index: number) => {
    const next = [...workingTexts]
    next[index] = savedTexts[index]
    updateWorking(next)
    if (editingIndex === index) cancelSpeechEdit()
  }

  const undoAllDraft = () => {
    updateWorking([...savedTexts])
    cancelSpeechEdit()
  }

  const restoreAiOriginal = () => {
    updateWorking([...aiOriginal])
    cancelSpeechEdit()
    setBatchNotice('Texto original da IA restaurado no rascunho.')
  }

  const handleDiscardAndClose = () => {
    clearTranscriptDraft(fileId, recording.blocks)
    onClose()
  }

  const handleConfirm = async () => {
    if (!changedIndices.length || saving) return
    setSaving(true)
    try {
      const ok = await onConfirm(workingTexts)
      if (ok) onClose()
    } finally {
      setSaving(false)
    }
  }

  const playSpeech = (index: number) => {
    setActiveAudioIndex(index)
    const block = recording.blocks[index]
    if (block && onPlay) onPlay(block.start)
  }

  // Keyboard navigation for tabs (selection follows focus)
  const onTabKeyDown = (event: KeyboardEvent<HTMLButtonElement>) => {
    if (event.key === 'ArrowRight' || event.key === 'ArrowLeft' || event.key === 'Home' || event.key === 'End') {
      event.preventDefault()
      const next: EditTab =
        event.key === 'Home' ? 'atual' : event.key === 'End' ? 'mudado' : tab === 'atual' ? 'mudado' : 'atual'
      setTab(next)
      const targetId = next === 'atual' ? atualTabId : mudadoTabId
      document.getElementById(targetId)?.focus()
    }
  }

  // Light dismiss on backdrop click (requires both pointerdown and pointerup outside dialog box)
  const pressedOutside = useRef(false)
  const isOutsideDialog = (clientX: number, clientY: number) => {
    const el = dialogRef.current
    if (!el) return false
    const rect = el.getBoundingClientRect()
    if (rect.width === 0 && rect.height === 0) return false
    return clientX < rect.left || clientX > rect.right || clientY < rect.top || clientY > rect.bottom
  }

  const currentAudioBlock = recording.blocks[activeAudioIndex] ?? recording.blocks[0]
  const currentAudioSpeaker = currentAudioBlock?.speaker ? speakerName(recording, currentAudioBlock.speaker) : ''
  const selectedCount = selectedIds.size
  const totalLabel = recording.blocks.length === 1 ? '1 fala' : `${recording.blocks.length} falas`
  const applyLabel = selectedCount === 1 ? 'Aplicar em 1 marcada' : `Aplicar nas ${selectedCount} marcadas`

  const renderInteractiveWords = (text: string) =>
    tokenizeSpeech(text).map((token, idx) =>
      token.word ? (
        <span
          key={idx}
          className="te-word"
          data-active={activeTerm && sameTerm(token.text, activeTerm) ? 'true' : undefined}
          onMouseEnter={() => onWordHover(token.text)}
          onClick={() => onWordClick(token.text)}
        >
          {token.text}
        </span>
      ) : (
        <span key={idx}>{token.text}</span>
      ),
    )

  const renderDiffText = (beforeText: string, afterText: string) =>
    diffWords(beforeText, afterText).map((part, idx) => {
      if (part.removed) {
        return (
          <del key={idx} className="te-diff-del">
            {part.value}
          </del>
        )
      }
      if (part.added) {
        return (
          <ins key={idx} className="te-diff-add">
            {renderInteractiveWords(part.value)}
          </ins>
        )
      }
      return <span key={idx}>{renderInteractiveWords(part.value)}</span>
    })

  return (
    <dialog
      ref={dialogRef}
      className="te-dialog"
      aria-labelledby={titleId}
      onCancel={event => {
        event.preventDefault()
        if (editingIndex !== null) cancelSpeechEdit()
        else onClose()
      }}
      onPointerDown={event => {
        pressedOutside.current = isOutsideDialog(event.clientX, event.clientY)
      }}
      onPointerUp={event => {
        if (pressedOutside.current && isOutsideDialog(event.clientX, event.clientY)) onClose()
        pressedOutside.current = false
      }}
    >
      <header className="te-head">
        <div className="te-title-group">
          <h1 id={titleId} className="te-title">
            Editar transcrição
          </h1>
          <span className="te-sub">
            {name} · {totalLabel}
          </span>
        </div>
        {onPlay && currentAudioBlock && (
          <button
            type="button"
            className="te-audio"
            onClick={() => playSpeech(activeAudioIndex)}
            aria-label={`Tocar a partir de ${clockTime(currentAudioBlock.start)}`}
          >
            <Icon name="play" />
            <b>{clockTime(currentAudioBlock.start)}</b>
            {currentAudioSpeaker && <span>· {currentAudioSpeaker}</span>}
          </button>
        )}
        <button type="button" className="ibtn" aria-label="Fechar" onClick={onClose}>
          <Icon name="x" />
        </button>
      </header>

      <div className="te-tabbar">
        <div className="te-tabs" role="tablist" aria-label="Visualização da edição">
          <button
            type="button"
            role="tab"
            id={atualTabId}
            aria-selected={tab === 'atual'}
            tabIndex={tab === 'atual' ? 0 : -1}
            onClick={() => setTab('atual')}
            onKeyDown={onTabKeyDown}
          >
            Transcrição atual
          </button>
          <button
            type="button"
            role="tab"
            id={mudadoTabId}
            aria-selected={tab === 'mudado'}
            tabIndex={tab === 'mudado' ? 0 : -1}
            onClick={() => setTab('mudado')}
            onKeyDown={onTabKeyDown}
          >
            O que foi mudado
            <span className="te-count">{changedIndices.length}</span>
          </button>
        </div>
        <input
          type="search"
          className="te-filter"
          aria-label="Filtrar falas ou buscar termo"
          placeholder="Filtrar falas ou buscar termo…"
          value={filter}
          onChange={event => setFilter(event.target.value)}
          onKeyDown={event => {
            if (event.key === 'Enter' && filter.trim()) {
              event.preventDefault()
              selectTerm(filter.trim(), true)
            }
          }}
        />
      </div>

      <div className="te-body">
        <section
          className="te-main"
          role="tabpanel"
          aria-labelledby={tab === 'atual' ? atualTabId : mudadoTabId}
        >
          <div className="te-bar">
            {tab === 'atual' ? (
              <>
                <span className="te-hint-pointer">Passe o mouse num termo ou selecione palavras para ver ocorrências e trocar em lote.</span>
                <span className="te-hint-touch">Toque numa palavra ou selecione um trecho para trocar em lote.</span>
              </>
            ) : (
              <>
                <span>
                  {changedIndices.length === 0
                    ? 'Nenhuma fala alterada ainda.'
                    : `${changedIndices.length} ${changedIndices.length === 1 ? 'fala alterada' : 'falas alteradas'} neste rascunho · Ata e Aula já geradas não mudam`}
                </span>
                {changedIndices.length > 0 && (
                  <div className="te-bar-actions">
                    <button
                      type="button"
                      className="chip"
                      aria-pressed={showDiff}
                      onClick={() => setShowDiff(open => !open)}
                    >
                      Mostrar diff da IA
                    </button>
                    <button type="button" className="btn danger" onClick={undoAllDraft}>
                      Desfazer todas
                    </button>
                  </div>
                )}
              </>
            )}
          </div>

          {visibleIndices.length === 0 ? (
            <div className="empty">
              <span>
                {tab === 'mudado' && !filter.trim()
                  ? 'Nenhuma alteração no rascunho ainda. Edite uma fala ou selecione um termo na aba Transcrição atual.'
                  : 'Nenhuma fala encontrada para este filtro.'}
              </span>
            </div>
          ) : (
            <ol className="te-list" aria-label="Falas da transcrição">
              {visibleIndices.map((blockIndex, listPos) => {
                const block = workingBlocks[blockIndex]
                const clock = clockTime(block.start)
                const who = block.speaker ? speakerName(recording, block.speaker) : ''
                const tonePos = block.speaker ? speakerIds.indexOf(block.speaker) : -1
                const tone = block.speaker ? (Math.max(tonePos, 0) % TONES) + 1 : 0
                const isModified = changedSet.has(blockIndex)
                const isEditing = editingIndex === blockIndex
                return (
                  <li
                    key={`${block.start}-${blockIndex}`}
                    data-testid="te-speech"
                    data-tone={tone}
                    className={[
                      'te-card',
                      isModified && 'is-modified',
                      isEditing && 'is-editing',
                      listPos >= DEFER_AFTER && 'te-deferred',
                    ]
                      .filter(Boolean)
                      .join(' ')}
                  >
                    <div className="te-card-head">
                      {who && <span className="te-who">{who}</span>}
                      {onPlay ? (
                        <button
                          type="button"
                          className="te-time"
                          aria-label={`Tocar a partir de ${clock}`}
                          onClick={() => playSpeech(blockIndex)}
                        >
                          {clock}
                        </button>
                      ) : (
                        <time className="te-time">{clock}</time>
                      )}
                      {isEditing ? (
                        <span className="te-pill edit">editando</span>
                      ) : (
                        isModified && <span className="te-pill ok">alterada</span>
                      )}
                      <div className="te-card-actions">
                        {isEditing ? (
                          <>
                            <button type="button" className="btn quiet" onClick={cancelSpeechEdit}>
                              Cancelar
                            </button>
                            <button type="button" className="btn primary" onClick={saveSpeechEdit}>
                              Salvar fala
                            </button>
                          </>
                        ) : (
                          <>
                            {isModified && (
                              <button type="button" className="btn quiet" onClick={() => undoSpeech(blockIndex)}>
                                Desfazer
                              </button>
                            )}
                            <button type="button" className="btn" onClick={() => startSpeechEdit(blockIndex)}>
                              Editar
                            </button>
                          </>
                        )}
                      </div>
                    </div>

                    {isEditing ? (
                      <textarea
                        className="te-textarea"
                        aria-label={`Editar fala de ${clock}`}
                        value={editingDraft}
                        autoFocus
                        onChange={event => setEditingDraft(event.target.value)}
                        onKeyDown={event => {
                          if (event.key === 'Escape') {
                            event.stopPropagation()
                            cancelSpeechEdit()
                          } else if (event.key === 'Enter' && (event.ctrlKey || event.metaKey)) {
                            event.preventDefault()
                            saveSpeechEdit()
                          }
                        }}
                      />
                    ) : (
                      <p className="te-text" onMouseUp={onSpeechMouseUp}>
                        {tab === 'mudado' && showDiff
                          ? renderDiffText(savedTexts[blockIndex], block.text)
                          : renderInteractiveWords(block.text)}
                      </p>
                    )}
                  </li>
                )
              })}
            </ol>
          )}
        </section>

        <aside
          className={`te-batch ${activeTerm ? 'has-term' : ''}`}
          data-testid="te-batch"
          aria-label="Trocar termo em lote"
        >
          {activeTerm ? (
            <>
              <div className="te-batch-head">
                <h2>
                  Trocar em lote · {occurrences.length} {occurrences.length === 1 ? 'ocorrência' : 'ocorrências'}
                </h2>
                <button type="button" className="btn quiet" onClick={clearTerm}>
                  Limpar
                </button>
              </div>

              <div className="te-batch-field">
                <span className="te-batch-label">Termo ou trecho selecionado</span>
                <div className="te-term-box">
                  <span title={activeTerm}>{activeTerm}</span>
                  <span className="te-term-count">{occurrences.length}×</span>
                </div>
              </div>

              <div className="te-batch-field">
                <label htmlFor={replaceId}>Substituir por</label>
                <input
                  ref={replaceInputRef}
                  id={replaceId}
                  type="text"
                  className="te-replace-input"
                  value={replacement}
                  onFocus={() => setTermLocked(true)}
                  onChange={event => {
                    setTermLocked(true)
                    setReplacement(event.target.value)
                  }}
                  onKeyDown={event => {
                    if (event.key === 'Enter' && selectedCount > 0 && replacement !== activeTerm) {
                      event.preventDefault()
                      applyBatch()
                    }
                  }}
                />
              </div>

              <div className="te-batch-bulk">
                <button
                  type="button"
                  className="btn"
                  onClick={() => {
                    setTermLocked(true)
                    setUncheckedIds(new Set())
                  }}
                >
                  Marcar todas
                </button>
                <button
                  type="button"
                  className="btn"
                  onClick={() => {
                    setTermLocked(true)
                    setUncheckedIds(new Set(occurrences.map(item => item.id)))
                  }}
                >
                  Desmarcar
                </button>
                <span className="te-batch-tally">
                  {selectedCount} de {occurrences.length} marcadas
                </span>
              </div>

              <ul className="te-occ-list" aria-label="Ocorrências encontradas">
                {occurrences.map(occ => {
                  const checked = selectedIds.has(occ.id)
                  return (
                    <li key={occ.id}>
                      <label className={`te-occ ${checked ? 'is-checked' : ''}`}>
                        <input
                          type="checkbox"
                          checked={checked}
                          onChange={() => {
                            setTermLocked(true)
                            toggleOccurrence(occ.id)
                          }}
                        />
                        <span className="te-occ-body">
                          <span className="te-occ-meta">
                            <time>{occ.clock}</time>
                            {occ.speaker && <b>{occ.speaker}</b>}
                          </span>
                          <span className="te-occ-snip">
                            {occ.before}
                            <mark>{occ.match}</mark>
                            {occ.after}
                          </span>
                        </span>
                      </label>
                    </li>
                  )
                })}
              </ul>

              <button
                type="button"
                className="btn primary te-batch-apply"
                disabled={selectedCount === 0 || replacement === activeTerm}
                onClick={applyBatch}
              >
                {applyLabel}
              </button>
            </>
          ) : (
            <div className="te-batch-empty">
              <strong>Troca seletiva em lote</strong>
              <span>
                Passe o mouse sobre uma palavra ou selecione um trecho de várias palavras na transcrição para ver todas as ocorrências e escolher onde trocar.
              </span>
              {batchNotice && <span className="te-batch-notice" role="status">{batchNotice}</span>}
            </div>
          )}
        </aside>
      </div>

      <footer className="te-foot">
        <div className="te-cache">
          <span className="te-cache-dot" aria-hidden="true" />
          <span className="te-cache-text">Rascunho e texto original da IA salvos neste navegador</span>
          <button
            type="button"
            className="btn te-restore-btn"
            aria-label="Voltar ao texto da IA"
            disabled={!differsFromAi}
            onClick={restoreAiOriginal}
          >
            <span className="te-label-full" aria-hidden="true">Voltar ao texto da IA</span>
            <span className="te-label-short" aria-hidden="true">IA original</span>
          </button>
        </div>
        <div className="te-foot-actions">
          <button type="button" className="btn" onClick={handleDiscardAndClose}>
            Cancelar
          </button>
          <button
            type="button"
            className="btn primary"
            aria-label={saving ? 'Salvando alterações' : `Confirmar alterações (${changedIndices.length})`}
            disabled={changedIndices.length === 0 || saving}
            onClick={() => void handleConfirm()}
          >
            {saving ? (
              'Salvando…'
            ) : (
              <>
                <span className="te-label-full" aria-hidden="true">Confirmar alterações ({changedIndices.length})</span>
                <span className="te-label-short" aria-hidden="true">Confirmar ({changedIndices.length})</span>
              </>
            )}
          </button>
        </div>
      </footer>
    </dialog>
  )
}
