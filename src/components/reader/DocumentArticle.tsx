import { type ReactNode, useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'

import type { FileMeta, FileType, HighlightColor, RecordingMark } from '@/types/domain'
import { redoOf } from '@/components/dialogs/FromNoteFields'
import { SaveToDrive } from '@/components/library/SaveToDrive'
import { SharedBadge } from '@/components/library/SharedBadge'
import { Icon } from '@/components/ui/Icon'
import { Popover } from '@/components/ui/Popover'
import { WaitStatus } from '@/components/ui/WaitStatus'
import { noteStream } from '@/controllers/api.controller'
import { MasteryMeter, MotherBadge, TypeDot } from '@/components/library/Badges'
import { DocumentNav } from '@/components/reader/DocumentNav'
import GithubMarkdownView, { type PaintedQuote, type ReaderSelection } from '@/components/reader/GithubMarkdownView'
import { MediaPlayer, type MeetingMedia, playAt, useMeetingMedia } from '@/components/reader/MediaPlayer'
import { MarkList } from '@/components/reader/Markers'
import { MarksTimeline } from '@/components/reader/MarksTimeline'
import { MediaMarksEditor } from '@/components/recording/MediaMarksEditor'
import { MeetingTabs } from '@/components/reader/MeetingTabs'
import { forgetWarning } from '@/components/reader/TranscriptTab'
import { MinutesTab } from '@/components/reader/MinutesTab'
import { NoteSourceRow } from '@/components/reader/NoteSourceRow'
import { TagSuggestion } from '@/components/reader/TagSuggestion'
import { saveMarks, useMarks } from '@/components/reader/use-marks'
import { useDocument } from '@/hooks/use-document'
import { withImages } from '@/lib/generation/ata'
import { forReading } from '@/lib/generation/ata-reading'
import { courseOf } from '@/lib/generation/course-lesson'
import { usePathName } from '@/hooks/use-library-view'
import { MEDIA_LABEL, mediaOf, readsAsTranscript } from '@/lib/file-types'
import { newId, nowIso } from '@/lib/ids'
import { paths } from '@/lib/paths'
import { saveTranscriptEditsOnConfirm } from '@/lib/transcription/edit-transcript'
import { renameSpeakerOnClick } from '@/lib/transcription/rename-everywhere'
import { SyncLocalBanner } from '@/components/library/SyncLocal'
import { withRecorder } from '@/lib/transcription/turns'
import { recorderName, useAccountStore } from '@/stores/account'
import { asNoteJob, useAccountJobsStore, waitOfNoteJob, writingJob } from '@/stores/account-jobs'
import { type Heading, useDocumentStore } from '@/stores/document'
import { useJobsStore } from '@/stores/jobs'
import { liveFiles, useLibraryStore } from '@/stores/library'
import { useUiStore } from '@/stores/ui'
import '@/styles/feedback.css'
import '@/styles/reader.css'

const ORIGIN_LABEL: Record<string, string> = {
  file: 'Arquivo',
  url: 'Link',
  youtube: 'YouTube',
  topic: 'Tema',
  text: 'Texto',
  recording: 'Gravação',
  import: 'Importado',
}

const SECOND_TAB: Partial<Record<FileType, string>> = { meeting: 'Ata', class: 'Aula' }

/** A note that comes from the Drive takes a moment to open: a line with the spinner of the tasks, and the shape of a page. */
function Opening() {
  return (
    <div className="note-opening" role="status" aria-label="Abrindo a nota…">
      <div className="reader-live">
        <Icon name="sync" className="spinning" />
        <span>Abrindo a nota…</span>
      </div>
      <i className="sk w90" />
      <i className="sk w75" />
      <i className="sk w85" />
      <i className="sk w50" />
    </div>
  )
}

function MediaOnly({ media, marks = [], onMarks, onTranscribe, title = 'Mídia', durationHint = 0 }: { media: MeetingMedia; marks?: RecordingMark[]; onMarks?(marks: RecordingMark[]): void; onTranscribe?(): void; title?: string; durationHint?: number }) {
  const player = useRef<HTMLMediaElement | null>(null)
  const [editingMarks, setEditingMarks] = useState(false)
  const marking = useMarks(marks, onMarks)
  const play = (seconds: number) => {
    const element = player.current
    if (!media.url || !element) return void media.request()
    playAt(element, seconds)
  }
  return (
    <div className="media-only">
      {media.available ? <MediaPlayer player={player} media={media} onTime={() => undefined} onPlayFrom={play} onMark={marking.add} /> : <div className="banner">{media.notice ?? 'A mídia desta nota não está mais guardada.'}</div>}
      <MarksTimeline marks={marks} duration={durationHint} onSeek={play} />
      <MarkList marks={marks} actions={marking.actions} onPlay={media.available ? play : undefined} />
      {media.available && (
        <div className="media-only-act">
          {onMarks && (
            <button type="button" className="btn" onClick={() => setEditingMarks(true)}>
              <Icon name="pen" />
              {marks.length > 0 ? `Editar marcações (${marks.length})` : 'Marcar mídia'}
            </button>
          )}
          {onTranscribe && (
            <>
              <button className="btn primary" onClick={onTranscribe}>
                <Icon name="mic" />
                Transcrever agora
              </button>
              <span className="muted">necessário para gerar Ata e Aula e para a busca achar o que foi dito</span>
            </>
          )}
        </div>
      )}
      {editingMarks && onMarks && (
        <MediaMarksEditor title={title} media={media} durationHint={durationHint} marks={marks} onSaveMarks={onMarks} onClose={() => setEditingMarks(false)} />
      )}
    </div>
  )
}

/** A note made from a recording: its minute links play that recording here, in its own player. */
function SourceMinutes({ media, children }: { media: MeetingMedia; children: ReactNode }) {
  const player = useRef<HTMLMediaElement | null>(null)
  const [waiting, setWaiting] = useState<number | null>(null)
  const playFrom = (seconds: number) => {
    if (media.url && player.current) return playAt(player.current, seconds)
    setWaiting(seconds)
    void media.request()
  }
  useEffect(() => {
    if (waiting === null || !media.url || !player.current) return
    setWaiting(null)
    playAt(player.current, waiting)
  }, [waiting, media.url])
  return (
    <div className="meeting">
      <MinutesTab onMoment={playFrom}>{children}</MinutesTab>
      <div className="meeting-dock">
        <MediaPlayer player={player} media={media} onTime={() => undefined} onPlayFrom={playFrom} />
      </div>
    </div>
  )
}

/** The Ata in the "Ata" tab of a meeting note: while the tab is on screen its headings are the Índice, and they leave with it. */
function AtaTab({ markdown, onHeadings }: { markdown: string; onHeadings(headings: Heading[]): void }) {
  useEffect(() => () => onHeadings([]), [onHeadings])
  return <GithubMarkdownView markdown={markdown} onHeadings={onHeadings} />
}

function shortLength(seconds: number): string {
  const minutes = Math.round(seconds / 60)
  if (seconds < 60) return `${Math.round(seconds)} s`
  return minutes >= 60 ? `${Math.floor(minutes / 60)} h ${String(minutes % 60).padStart(2, '0')}` : `${minutes} min`
}

function mediaLine(meta: FileMeta, transcribed: boolean, timeZone: string): string {
  const media = mediaOf(meta)
  const seconds = meta.origin?.durationSeconds
  const when = new Date(meta.created.at).toLocaleString('pt-BR', { timeZone, day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' }).replace(',', ' às')
  return [MEDIA_LABEL[media], seconds ? shortLength(seconds) : '', `${meta.origin?.input === 'recording' ? 'gravado' : 'enviado'} em ${when}`, transcribed ? 'com transcrição' : 'sem transcrição'].filter(Boolean).join(' · ')
}

export function DocumentHead({ meta, onInfo, transcribed = false }: { meta: FileMeta; onInfo(): void; transcribed?: boolean }) {
  const navigate = useNavigate()
  const pathName = usePathName()
  const setTag = useUiStore(state => state.setTag)
  const shared = useLibraryStore(state => Boolean(state.sharedView))
  const timeZone = useLibraryStore(state => state.index.settings.timezone)
  const source = useLibraryStore(state => (meta.parentFileId ? state.files.find(file => file.id === meta.parentFileId && !file.deletedAt) : undefined))
  const files = useLibraryStore(state => state.files)
  const folders = useLibraryStore(state => state.folders)
  const openOverlay = useUiStore(state => state.open)
  const writingLocal = useJobsStore(state => state.jobs.some(job => job.fileId === meta.id && job.status === 'running'))
  const writingAccount = useAccountJobsStore(state => Boolean(writingJob(state.jobs, meta.id)))
  const writing = writingLocal || writingAccount
  const [details, setDetails] = useState(false)
  const detailsId = useId()
  const folder = !(shared && meta.folderId === null)
  // a note the AI wrote is written again from here, with what it was made with
  const redo = shared || writing || meta.status !== 'ready' ? null : redoOf(meta, files, folders)
  return (
    <div className="doc-head">
      <h1>{meta.name}</h1>
      <SharedBadge />
      {mediaOf(meta) !== 'text' && <div className="doc-media muted">{mediaLine(meta, transcribed, timeZone)}</div>}
      {source && SECOND_TAB[meta.type] && (
        <div className="doc-media muted">
          Texto · modelo {SECOND_TAB[meta.type]} · gerado de <button onClick={() => navigate(paths.file(source.id))}>{source.name}</button>
          {meta.readingMinutes > 0 ? ` · ${meta.readingMinutes} min de leitura` : ''}
        </div>
      )}
      <div className="doc-meta">
        <MotherBadge file={meta} />
        <span className="doc-facts">
          <TypeDot type={meta.type} />
          {meta.readingMinutes > 0 && (
            <>
              <span aria-hidden="true">·</span>
              <span title="Tempo de leitura">{meta.readingMinutes} min</span>
            </>
          )}
          <span aria-hidden="true">·</span>
          <MasteryMeter value={meta.mastery} />
        </span>
        {(folder || meta.origin || meta.source || meta.tags.length > 0) && (
          <button className="doc-more" aria-expanded={details} aria-controls={detailsId} onClick={() => setDetails(open => !open)}>
            {details ? 'Ocultar' : 'Detalhes'}
            <Icon name="chev" />
          </button>
        )}
        {redo && (
          <button className="doc-redo" title="Gerar esta nota de novo, escolhendo o modelo e a instrução" onClick={() => openOverlay(redo)}>
            <Icon name="sync" />
            Refazer…
          </button>
        )}
      </div>
      {details && (
        <dl className="doc-details" id={detailsId}>
          {folder && (
            <div>
              <dt>Pasta</dt>
              <dd>
                <button onClick={() => navigate(paths.folder(meta.folderId))}>
                  <Icon name="folder" /> {pathName(meta.folderId)}
                </button>
              </dd>
            </div>
          )}
          {/* a link, a text or a topic kept in the note: where it came from, and "Virar entrada" */}
          {meta.source ? (
            <NoteSourceRow meta={{ ...meta, source: meta.source }} />
          ) : meta.origin && (
            <div>
              <dt>Origem</dt>
              <dd>
                <button onClick={onInfo}>{ORIGIN_LABEL[meta.origin.input] ?? meta.origin.input}</button>
              </dd>
            </div>
          )}
          {meta.tags.length > 0 && (
            <div>
              <dt>Tags</dt>
              <dd>
                {meta.tags.map(tag => (
                  <button
                    key={tag}
                    className="doc-tag"
                    onClick={() => {
                      setTag(tag)
                      navigate(paths.library)
                    }}
                  >
                    #{tag}
                  </button>
                ))}
              </dd>
            </div>
          )}
        </dl>
      )}
      <SaveToDrive fileId={meta.id} />
    </div>
  )
}

interface SelectionPopoverProps {
  fileId: string
  selection: ReaderSelection
  onDone(): void
}

function SelectionPopover({ fileId, selection, onDone }: SelectionPopoverProps) {
  const saveHighlight = useLibraryStore(state => state.saveHighlight)
  const ui = useUiStore()
  const highlight = async (color: HighlightColor, kind: 'highlight' | 'note') => {
    const at = nowIso()
    // the highlight is on the text at once; the bar goes away and the toast comes while the Drive writes (if it refuses, the mark goes back)
    const saving = saveHighlight(fileId, { id: newId(), kind, quote: selection.text, text: '', color, startOffset: null, endOffset: null, createdAt: at, updatedAt: at })
    onDone()
    if (kind === 'note') ui.set({ inspectorTab: 'notes', rightOpen: true, columnsSheet: true, focusPop: 'notes' })
    else ui.toast('Destacado')
    await saving.catch(error => ui.toast(`Não deu para salvar: ${error instanceof Error ? error.message : 'tente de novo.'}`))
  }
  // On touch the browser's own menu sits above the selection, so the bar goes below it, past the handles.
  const touch = window.matchMedia?.('(pointer: coarse)').matches
  const top = touch ? Math.min(selection.rect.bottom + 28, window.innerHeight - 48) : Math.max(8, selection.rect.top - 44)
  const left = Math.max(8, Math.min(selection.rect.left, window.innerWidth - 360))
  return (
    <div className="sel-pop" role="toolbar" aria-label="Trecho selecionado" style={{ top, left }} onMouseDown={event => event.preventDefault()}>
      {(['yellow', 'green', 'pink'] as HighlightColor[]).map(color => (
        <button key={color} onClick={() => void highlight(color, 'highlight')} aria-label={`Destacar em ${color === 'yellow' ? 'amarelo' : color === 'green' ? 'verde' : 'rosa'}`}>
          <span style={{ width: 10, height: 10, borderRadius: 5, background: color === 'yellow' ? '#f5d34f' : color === 'green' ? '#3fb950' : '#f78ab0' }} />
          {color === 'yellow' ? 'Destacar' : ''}
        </button>
      ))}
      <button onClick={() => void highlight('yellow', 'note')}>
        <Icon name="note" />
        Nota
      </button>
      <button
        onClick={() => {
          ui.open({ kind: 'explain', fileId, excerpt: selection.text })
          onDone()
        }}
      >
        <Icon name="bulb" />
        Explicar isto
      </button>
      {/* a link or a passage becomes a note of its own, the child of this one */}
      <button
        onClick={() => {
          ui.open({ kind: 'from-selection', fileId, excerpt: selection.text })
          onDone()
        }}
      >
        <Icon name="plus" />
        Gerar a partir disto
      </button>
    </div>
  )
}

const LAMP = 30
const LAMP_GAP = 6
/** How long the lamp waits after the mouse leaves the heading, so the mouse can reach it. */
const LAMP_LEAVE_MS = 300

/** Where the lamp goes, never over the heading's text: in the margin left of it, else right after the text ends, else above it. */
function lampSpot(heading: ReaderSelection): { top: number; left: number } {
  const box = heading.rect
  const start = heading.column?.left ?? 0
  const end = heading.column?.right ?? window.innerWidth
  if (box.left - start >= LAMP + LAMP_GAP * 2) return { top: box.top + box.height / 2 - LAMP / 2, left: box.left - LAMP - LAMP_GAP }
  const text = heading.textEnd
  if (text && text.right + LAMP_GAP + LAMP <= end - LAMP_GAP) return { top: text.top + text.height / 2 - LAMP / 2, left: text.right + LAMP_GAP }
  return { top: box.top - LAMP - LAMP_GAP, left: box.left }
}

function HeadingExplain({ fileId, heading, onDone, onHover }: { fileId: string; heading: ReaderSelection; onDone(): void; onHover(inside: boolean): void }) {
  const open = useUiStore(state => state.open)
  useEffect(() => {
    window.addEventListener('scroll', onDone, { capture: true, once: true })
    return () => window.removeEventListener('scroll', onDone, { capture: true })
  }, [heading, onDone])
  return (
    <button
      className="heading-explain"
      title="Explicar esta seção"
      aria-label="Explicar esta seção"
      style={lampSpot(heading)}
      onMouseDown={event => event.preventDefault()}
      onPointerEnter={() => onHover(true)}
      onPointerLeave={event => event.pointerType !== 'touch' && onHover(false)}
      onClick={() => {
        open({ kind: 'explain', fileId, excerpt: heading.text })
        onDone()
      }}
    >
      <Icon name="bulb" />
    </button>
  )
}

/** A passage with more than one explanation: the person picks which one to open. */
function ExplanationMenu({ ids, rect, onDone }: { ids: string[]; rect: DOMRect; onDone(): void }) {
  const navigate = useNavigate()
  const files = useLibraryStore(state => state.files)
  const folders = useLibraryStore(state => state.folders)
  // only what is out of the Lixeira: not the item itself, nor the folder it is in (nor that folder's parents)
  const live = liveFiles(files, folders)
  const items = ids.map(id => live.find(file => file.id === id)).filter((file): file is FileMeta => Boolean(file))
  return (
    <Popover x={rect.left} y={rect.bottom + 6} onClose={onDone} label="Escolha a explicação">
      <div className="mh">{items.length} explicações neste trecho</div>
      {items.map(file => (
        <button
          key={file.id}
          className="mi ex-mi"
          role="menuitem"
          onClick={() => {
            onDone()
            navigate(paths.file(file.id))
          }}
        >
          <Icon name="bulb" />
          <span>{file.name}</span>
          {file.status === 'generating' && <small>gerando…</small>}
        </button>
      ))}
    </Popover>
  )
}

export function DocumentBody({ fileId, compact = false }: { fileId: string; compact?: boolean }) {
  const { meta, opened, error } = useDocument(fileId)
  const live = useJobsStore(state => state.live[fileId])
  const liveMeta = useJobsStore(state => state.liveMeta[fileId])
  const streamEnded = useJobsStore(state => state.streamEnded[fileId])
  const clearStreamEnded = useJobsStore(state => state.clearStreamEnded)
  const job = useJobsStore(state => state.jobs.find(item => item.fileId === fileId && item.status === 'running'))
  const cancel = useJobsStore(state => state.cancel)
  // the account writing this note shows as one written here: its stage and Cancelar, never "ainda não foi escrita" (25/11)
  const inAccount = useAccountJobsStore(state => writingJob(state.jobs, fileId))
  const writing = job ?? (inAccount ? asNoteJob(inAccount, 'generation') : undefined)
  const [hasBelow, setHasBelow] = useState(false)
  const articleRef = useRef<HTMLElement>(null)
  // Spec 009 (FR-012) & Spec 010 (US1): hydrate active progressive markdown snapshot on open, reload, reconnect, and visibilitychange
  useEffect(() => {
    if (!inAccount || inAccount.state !== 'running') return
    let active = true
    const hydrate = () => {
      void noteStream(fileId)
        .then(snap => {
          if (active && snap.active && typeof snap.markdown === 'string') {
            useJobsStore.getState().setLiveStream(fileId, snap.jobId ?? inAccount.id, snap.seq ?? 1, snap.markdown, {
              kind: snap.kind,
              phase: snap.phase,
              doneParts: snap.doneParts,
              totalParts: snap.totalParts,
            })
          }
        })
        .catch(() => undefined)
    }
    if (!live) hydrate()
    const onVisible = () => {
      if (document.visibilityState === 'visible') hydrate()
    }
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      active = false
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [fileId, inAccount?.id, inAccount?.state, Boolean(live)])
  // Scroll-anchor detection: never force auto-scroll; offer a quiet "Novos trechos abaixo ↓" chip only when user scrolled up
  useEffect(() => {
    if (!live) {
      setHasBelow(false)
      return
    }
    const scroller = articleRef.current?.closest('.pane-scroll, main') ?? document.scrollingElement
    if (!scroller) return
    const check = () => {
      const gap = scroller.scrollHeight - (scroller.scrollTop + scroller.clientHeight)
      setHasBelow(gap > 160)
    }
    check()
    const target = scroller === document.scrollingElement ? window : scroller
    target.addEventListener('scroll', check, { passive: true })
    return () => target.removeEventListener('scroll', check)
  }, [live])
  const search = new URLSearchParams(useLocation().search)
  const asked = Number(search.get('t'))
  // the words of the search that opened the note (FR-074)
  const found = search.get('busca')
  const startAt = Number.isFinite(asked) && asked > 0 ? asked : undefined
  const redoTranscript = useJobsStore(state => state.redoTranscript)
  const media = useMeetingMedia(meta)
  const source = useLibraryStore(state => (meta?.parentFileId ? state.files.find(file => file.id === meta.parentFileId && !file.deletedAt) : undefined))
  const sourceMedia = useMeetingMedia(source && mediaOf(source) !== 'text' ? source : null)
  const files = useLibraryStore(state => state.files)
  const setHeadings = useDocumentStore(state => state.setHeadings)
  const folders = useLibraryStore(state => state.folders)
  const ui = useUiStore()
  const navigate = useNavigate()
  const [selection, setSelection] = useState<ReaderSelection | null>(null)
  const [heading, setHeading] = useState<ReaderSelection | null>(null)
  const [choosing, setChoosing] = useState<{ ids: string[]; rect: DOMRect } | null>(null)
  const leaving = useRef(0)

  const quotes = useMemo<PaintedQuote[]>(() => {
    const painted: PaintedQuote[] = (opened?.sidecar.highlights ?? []).map(item => ({ quote: item.quote, color: item.color ?? 'yellow' }))
    for (const child of liveFiles(files, folders).filter(file => file.parentFileId === fileId && file.sourceExcerpt)) painted.push({ quote: child.sourceExcerpt!, color: 'explained', targetId: child.id, title: child.name, generating: child.status === 'generating' })
    return painted
  }, [opened?.sidecar.highlights, files, folders, fileId])

  const handoff = ui.handoffFileId === fileId
  const showing = Boolean(job || opened)
  useEffect(() => {
    if (!handoff || !showing) return
    ui.set({ handoffFileId: null })
    ui.close()
  }, [handoff, showing])

  const onHeadings = useCallback((headings: { id: string; level: number; text: string }[]) => setHeadings(fileId, headings), [fileId, setHeadings])
  // The mark on screen can be a moment behind the library: what went to the Lixeira since is not opened.
  const onQuoteClick = useCallback(
    (targetIds: string[], rect: DOMRect) => {
      const state = useLibraryStore.getState()
      const alive = new Set(liveFiles(state.files, state.folders).map(file => file.id))
      const ids = targetIds.filter(id => alive.has(id))
      if (ids.length > 1) setChoosing({ ids, rect })
      else if (ids.length) navigate(paths.file(ids[0]))
    },
    [navigate],
  )
  const closeChoice = useCallback(() => setChoosing(null), [])
  // The lamp of a heading: shown while the mouse is on the heading or on the lamp, with a moment to go from one to the other.
  const onHeading = useCallback((next: ReaderSelection | null) => {
    window.clearTimeout(leaving.current)
    if (next) setHeading(next)
    else leaving.current = window.setTimeout(() => setHeading(null), LAMP_LEAVE_MS)
  }, [])
  const onLampHover = useCallback((inside: boolean) => (inside ? window.clearTimeout(leaving.current) : onHeading(null)), [onHeading])
  const closeLamp = useCallback(() => setHeading(null), [])
  useEffect(() => () => window.clearTimeout(leaving.current), [])

  if (!meta) return <div className="empty">Arquivo não encontrado.</div>
  const showInfo = () => ui.set({ inspectorTab: 'info', rightOpen: true, panelAsked: true, columnsSheet: true, focusPop: 'info' })
  const readOnly = Boolean(useLibraryStore.getState().sharedView)

  const recording = opened?.sidecar.recording && withRecorder(opened.sidecar.recording, readOnly ? '' : recorderName(useAccountStore.getState().active()))
  const transcribed = Boolean(recording?.blocks.length)
  const mediaNote = mediaOf(meta) !== 'text'
  // the file comes from the Drive and is not here yet: the page says so, and offers nothing that needs the file open
  const opening = !opened && !live && !job && !error && meta.status === 'ready'
  const secondLabel = readsAsTranscript(meta) || !(live || meta.status === 'ready') ? undefined : SECOND_TAB[meta.type]
  const ataDocument = opened?.sidecar.documents?.filter(item => item.kind === 'ata').at(-1)
  const viewer = live ? (
    <GithubMarkdownView markdown={live} live />
  ) : opened && opened.content && !(recording && readsAsTranscript(meta)) ? (
    <GithubMarkdownView markdown={ataDocument && !recording ? withImages(forReading(opened.content), ataDocument.images) : opened.content} quotes={quotes} onSelection={setSelection} onQuoteClick={onQuoteClick} onHeadings={onHeadings} onHeading={onHeading} found={found} />
  ) : null
  const ataView = ataDocument ? <AtaTab markdown={withImages(forReading(ataDocument.markdown), ataDocument.images)} onHeadings={onHeadings} /> : undefined
  // every speech of that voice, the transcript, the note's text and the notes born of it (FR-060)
  const rename = async (speakerId: string, name: string) => {
    if (!recording || !opened) return
    await renameSpeakerOnClick(fileId, speakerId, name)
  }

  const keepMarks = (marks: RecordingMark[]) => saveMarks(fileId, marks)

  return (
    <article ref={articleRef} className="article" style={compact ? { padding: 0 } : undefined}>
      {!readOnly && <TagSuggestion meta={meta} />}
      {!readOnly && <SyncLocalBanner fileId={fileId} />}
      <DocumentHead meta={meta} onInfo={showInfo} transcribed={transcribed} />
      {error && <div className="banner">{error}</div>}
      {!writing && streamEnded && (
        <div className="banner reader-stream-interrupted" role="alert">
          <span>
            {streamEnded.status === 'cancelled'
              ? 'Geração cancelada antes de terminar. O conteúdo exibido antes era apenas parcial.'
              : `Geração interrompida${streamEnded.reason ? `: ${streamEnded.reason}` : '.'} O texto parcial não foi salvo como definitivo.`}
          </span>
          <div className="reader-stream-interrupted-actions">
            {!readOnly && (
              <button
                type="button"
                className="btn primary"
                onClick={() => {
                  clearStreamEnded(fileId)
                  ui.open({ kind: 'pending', fileId: meta.id })
                }}
              >
                Tentar de novo
              </button>
            )}
            <button type="button" className="ibtn banner-close" aria-label="Fechar aviso" onClick={() => clearStreamEnded(fileId)}>
              <Icon name="x" />
            </button>
          </div>
        </div>
      )}
      {meta.status !== 'ready' && !writing && (
        <div className="empty" style={{ margin: '24px auto' }}>
          <Icon name="file" />
          <div>{courseOf(folders, meta.folderId) ? 'Esta aula ainda não foi escrita. O recorte do material já está guardado.' : 'A geração não terminou. O material ficou guardado para tentar de novo.'}</div>
          {/* who writes it (and what to focus on) is chosen before it starts */}
          <button className="btn primary" hidden={readOnly} onClick={() => ui.open({ kind: 'pending', fileId: meta.id })}>
            {courseOf(folders, meta.folderId) ? 'Gerar agora' : 'Tentar de novo'}
          </button>
        </div>
      )}
      {writing && (
        <div className="reader-live reader-live-wait">
          <div className="reader-live-body">
            <WaitStatus wait={waitOfNoteJob(writing)} />
            {liveMeta?.totalParts && liveMeta.totalParts > 1 && (
              <div className="reader-live-parts" aria-live="polite">
                Seção {Math.min(liveMeta.doneParts ?? 0, liveMeta.totalParts)} de {liveMeta.totalParts}
              </div>
            )}
          </div>
          <button
            type="button"
            className="btn danger reader-live-cancel"
            onClick={() =>
              ui.open({
                kind: 'confirm',
                title: 'Cancelar esta geração?',
                text: `O andamento de “${meta.name}” será interrompido.`,
                ok: 'Cancelar geração',
                danger: true,
                onConfirm: () => {
                  if (job) cancel(job.id)
                  else if (inAccount) void useAccountJobsStore.getState().cancel(inAccount.id).catch(() => undefined)
                },
              })
            }
          >
            Cancelar
          </button>
        </div>
      )}
      {live && hasBelow && (
        <button
          type="button"
          className="reader-live-jump"
          aria-label="Ir para os novos trechos abaixo"
          onClick={() => {
            const scroller = articleRef.current?.closest('.pane-scroll, main') ?? document.scrollingElement
            scroller?.scrollTo?.({ top: scroller.scrollHeight, behavior: 'smooth' })
          }}
        >
          Novos trechos abaixo ↓
        </button>
      )}
      {opening ? (
        <Opening />
      ) : mediaNote && !transcribed && !live && !opened?.content ? (
        <MediaOnly
          media={media}
          title={meta.name}
          durationHint={meta.origin?.durationSeconds ?? 0}
          marks={opened?.sidecar.recording?.marks}
          onMarks={readOnly ? undefined : keepMarks}
          onTranscribe={readOnly || job ? undefined : () => ui.open({ kind: 'transcribe', fileId: meta.id })}
        />
      ) : recording && transcribed ? (
        <MeetingTabs
          key={fileId}
          fileId={fileId}
          recording={recording}
          media={media}
          name={meta.name}
          second={secondLabel && viewer ? { label: secondLabel, node: viewer } : undefined}
          ata={ataView}
          onChooseParts={readOnly || job ? undefined : () => ui.open({ kind: 'ata-parts', fileId: meta.id })}
          onRename={readOnly ? undefined : (speakerId, name) => void rename(speakerId, name)}
          onMarks={readOnly ? undefined : keepMarks}
          startAt={startAt}
          onCloseWarning={readOnly ? undefined : () => forgetWarning(fileId)}
          onSaveTranscript={readOnly || job ? undefined : nextTexts => saveTranscriptEditsOnConfirm(fileId, nextTexts)}
          onGenerate={readOnly || job || meta.status !== 'ready' || !readsAsTranscript(meta) ? undefined : agent => ui.open({ kind: 'generate', fileId: meta.id, agent })}
          onRedoTranscript={readOnly || job ? undefined : (instruction, model) => void redoTranscript(meta.id, instruction, model)}
          onRedo={readOnly || job || meta.status !== 'ready' || (meta.type !== 'meeting' && meta.type !== 'class') ? undefined : () => ui.open({ kind: 'generate', fileId: meta.id, agent: meta.type === 'meeting' ? 'meeting' : 'lesson', redo: true })}
        />
      ) : meta.parentFileId && SECOND_TAB[meta.type] && viewer && sourceMedia.available ? (
        <SourceMinutes media={sourceMedia}>{viewer}</SourceMinutes>
      ) : meta.parentFileId && SECOND_TAB[meta.type] && viewer ? (
        <MinutesTab onMoment={seconds => navigate(`${paths.file(meta.parentFileId!)}?t=${seconds}`)}>{viewer}</MinutesTab>
      ) : (
        viewer
      )}
      {selection && !readOnly && <SelectionPopover fileId={fileId} selection={selection} onDone={() => setSelection(null)} />}
      {heading && !selection && !readOnly && <HeadingExplain fileId={fileId} heading={heading} onDone={closeLamp} onHover={onLampHover} />}
      {choosing && <ExplanationMenu ids={choosing.ids} rect={choosing.rect} onDone={closeChoice} />}
      {!compact && <DocumentNav meta={meta} />}
    </article>
  )
}
