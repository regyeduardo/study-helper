// Página da entrada: a fonte, a transcrição e tudo o que nasceu dela, cada parte num card que rola por dentro.
import { storedIn } from '@/components/reader/Inspector'
import { type CSSProperties, Fragment, type ReactNode, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'

import type { ArtifactKind, FileMeta, SourceMeta, SourceStorage } from '@/types/domain'
import { entryKind } from '@/components/library/EntryList'
import { DownloadMedia } from '@/components/library/DownloadMedia'
import { TranscriptEditModal } from '@/components/dialogs/TranscriptEditModal'
import { SaveToDrive } from '@/components/library/SaveToDrive'
import { SharedBadge } from '@/components/library/SharedBadge'
import { MarkList } from '@/components/reader/Markers'
import { MarksTimeline } from '@/components/reader/MarksTimeline'
import { MediaPlayer, type MeetingMedia, useMeetingMedia } from '@/components/reader/MediaPlayer'
import { MediaMarksEditor } from '@/components/recording/MediaMarksEditor'
import { forgetWarning, saveTranscript, TranscriptTab } from '@/components/reader/TranscriptTab'
import { saveMarks, useMarks } from '@/components/reader/use-marks'
import { usePlayback } from '@/components/reader/use-playback'
import { Icon, type IconName } from '@/components/ui/Icon'
import { Popover } from '@/components/ui/Popover'
import { WaitStatus } from '@/components/ui/WaitStatus'
import { useDocument } from '@/hooks/use-document'
import { asNoteJob, noteAccountJob, TRANSCRIBING, useAccountJobsStore, waitOfNoteJob } from '@/stores/account-jobs'
import { useSyncStore } from '@/stores/sync'
import { noteStream } from '@/controllers/api.controller'
import { usePathName } from '@/hooks/use-library-view'
import { descendantsOf, familyCount } from '@/lib/family'
import { isSourceNote, mediaLength, mediaOf } from '@/lib/file-types'
import { courseOf } from '@/lib/generation/course-lesson'
import { paths } from '@/lib/paths'
import { downloadStoredSource, sourceExpired } from '@/lib/storage/source-storage'
import { saveTranscriptEditsOnConfirm } from '@/lib/transcription/edit-transcript'
import { renameSpeakerOnClick } from '@/lib/transcription/rename-everywhere'
import { working } from '@/lib/working'
import { SyncLocalBanner } from '@/components/library/SyncLocal'
import { withRecorder } from '@/lib/transcription/turns'
import { recorderName, useAccountStore } from '@/stores/account'
import { type Job, useJobsStore } from '@/stores/jobs'
import { type OpenedFile, useLibraryStore } from '@/stores/library'
import { useUiStore } from '@/stores/ui'
import '@/styles/entry-page.css'
import { downloadBlob } from '@/utils/download'
import { formatBytes } from '@/utils/format'

const STORAGE_LABEL: Partial<Record<SourceStorage, string>> = { drive: 'Google Drive', gofile: 'Gofile', litterbox: 'Litterbox', filebin: 'filebin', tmpfiles: 'tmpfiles', onlyfiles: 'OnlyFiles' }
const ARRIVED_BY: Partial<Record<SourceMeta['input'], string>> = { file: 'Novo conteúdo, arquivo', url: 'Novo conteúdo, link', youtube: 'Novo conteúdo, YouTube', recording: 'Gravação' }
const ARTIFACT_ICON: Record<ArtifactKind, IconName> = { mapa: 'layers', cartoes: 'text', tutor: 'bulb' }

type Dated = (iso: string) => string

const isStored = (origin: SourceMeta) => Boolean((origin.storedFileId || origin.storedUrl) && !origin.removedAt && !sourceExpired(origin))
const plural = (count: number, one: string, many: string) => `${count} ${count === 1 ? one : many}`

function countText({ notes, artifacts }: { notes: number; artifacts: number }): string {
  const parts = [notes ? plural(notes, 'nota', 'notas') : '', artifacts ? plural(artifacts, 'artefato', 'artefatos') : ''].filter(Boolean)
  return parts.length ? parts.join(' · ') : 'Nenhuma nota ainda'
}

/** When the file is gone, says only what is really still here. */
function whatStays(transcribed: boolean, notes: number): string {
  if (transcribed && notes) return 'A transcrição e as notas continuam aqui.'
  if (transcribed) return 'A transcrição continua aqui.'
  return notes ? 'As notas continuam aqui.' : ''
}

function mediaFacts(origin: SourceMeta): string {
  return [mediaLength(origin.durationSeconds), origin.sizeBytes ? formatBytes(origin.sizeBytes) : ''].filter(Boolean).join(' · ')
}

/** Plays from a second: asks for the media first when it is still in the Drive, as the reader does. */
function Facts({ rows }: { rows: [string, ReactNode][] }) {
  const shown = rows.filter(([, value]) => value)
  if (!shown.length) return null
  return (
    <dl className="ep-facts">
      {shown.map(([term, value]) => (
        <Fragment key={term}>
          <dt>{term}</dt>
          <dd>{value}</dd>
        </Fragment>
      ))}
    </dl>
  )
}

function Notice({ gone, title, children }: { gone?: boolean; title: string; children: ReactNode }) {
  return (
    <div className={gone ? 'ep-gone' : 'ep-record'}>
      {gone && <Icon name="warn" />}
      <div>
        <b>{title}</b>
        {children}
      </div>
    </div>
  )
}

function DownloadSource({ origin }: { origin: SourceMeta }) {
  const repo = useLibraryStore(state => state.repo)
  const toast = useUiStore(state => state.toast)
  const [busy, setBusy] = useState(false)
  const download = async () => {
    setBusy(true)
    try {
      const source = await downloadStoredSource(origin, repo!)
      if (typeof source === 'string') window.open(source, '_blank', 'noopener')
      else downloadBlob(source, origin.name)
    } catch (error) {
      toast(error instanceof Error ? error.message : 'Não deu para baixar.')
    } finally {
      setBusy(false)
    }
  }
  return (
    <button className="btn ep-mt" disabled={busy} onClick={() => void download()}>
      <Icon name="download" />
      {busy ? 'Baixando…' : 'Baixar o arquivo'}
    </button>
  )
}

function MediaOriginal({
  entry,
  origin,
  media,
  playback,
  date,
  stays,
  marksCount,
  marks,
  onEditMarks,
}: {
  entry: FileMeta
  origin: SourceMeta
  media: MeetingMedia
  playback: ReturnType<typeof usePlayback>
  date: Dated
  stays: string
  marksCount: number
  marks: import('@/types/domain').RecordingMark[]
  onEditMarks?: () => void
}) {
  const inBrowser = useLibraryStore(state => state.localMedia.some(item => item.fileIds.includes(entry.id)))
  const noun = mediaOf(entry) === 'video' ? 'vídeo' : 'áudio'
  const was = mediaFacts(origin)
  if (origin.removedAt) {
    return (
      <>
        <Notice gone title={`Mídia apagada em ${date(origin.removedAt)}`}>
          <div className="muted">O {noun} foi apagado para liberar espaço. {stays}</div>
        </Notice>
        <Facts rows={[['Era', was]]} />
      </>
    )
  }
  // the media of a link is shown even when the sharer's entrada was marked "só registro": what is in the link is what was sent
  if (media.available && (entry.kept !== 'registro' || media.remote)) {
    const stored = isStored(origin)
    return (
      <>
        <MediaPlayer player={playback.player} media={media} onTime={playback.setTime} onPlayFrom={playback.playFrom} onMark={playback.onMark} />
        <MarksTimeline marks={marks} duration={origin.durationSeconds ?? 0} currentTime={playback.time} onSeek={playback.playFrom} />
        <Facts
          rows={[
            ['Mídia', was],
            ['Guardado em', stored ? storedIn(origin) : inBrowser ? <SaveToDrive fileId={entry.id} /> : ''],
            ['Fica até', stored ? (origin.expiresAt ? date(origin.expiresAt) : 'Você apagar') : ''],
          ]}
        />
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8, alignItems: 'center' }}>
          {onEditMarks && (
            <button type="button" className="btn ep-mt" onClick={onEditMarks}>
              <Icon name="pen" />
              {marksCount > 0 ? `Editar marcações (${marksCount})` : 'Marcar mídia'}
            </button>
          )}
          <DownloadMedia fileId={entry.id} name={origin.name} url={media.remote ? (media.url ?? undefined) : undefined} className="btn ep-mt ep-download" />
        </div>
      </>
    )
  }
  if (sourceExpired(origin)) {
    return (
      <>
        <Notice gone title={`O arquivo temporário expirou em ${date(origin.expiresAt!)}`}>
          <div className="muted">O {noun} saiu do serviço temporário. {stays}</div>
        </Notice>
        <Facts rows={[['Era', was], ['Guardado em', storedIn(origin)]]} />
      </>
    )
  }
  return (
    <>
      <Notice title={origin.name}>
        <div className="muted">{entry.kept === 'registro' ? `Guardado só como registro: o arquivo não foi copiado. ${stays}` : media.notice ?? `O arquivo não está disponível neste aparelho. ${stays}`}</div>
      </Notice>
      <Facts rows={[['Mídia', was], ['Veio de', ARRIVED_BY[origin.input]]]} />
    </>
  )
}

function Original({
  entry,
  opened,
  media,
  playback,
  date,
  notes,
  onEditMarks,
}: {
  entry: FileMeta
  opened: OpenedFile | null
  media: MeetingMedia
  playback: ReturnType<typeof usePlayback>
  date: Dated
  notes: number
  onEditMarks?: () => void
}) {
  const origin = entry.origin
  const created = date(entry.created.at)
  // Still opening: the sentence of the common case, so that it does not change under the reader's eyes.
  const transcribed = !opened || Boolean(opened.sidecar.recording?.blocks.length || opened.sidecar.transcript?.trim())
  const marks = opened?.sidecar.recording?.marks ?? []
  if (origin && mediaOf(entry) !== 'text') {
    return (
      <MediaOriginal
        entry={entry}
        origin={origin}
        media={media}
        playback={playback}
        date={date}
        stays={whatStays(transcribed, notes)}
        marksCount={marks.length}
        marks={marks}
        onEditMarks={onEditMarks}
      />
    )
  }
  if (origin?.input === 'url' || origin?.input === 'youtube') {
    return (
      <>
        <Notice title={origin.name}>
          {origin.url && (/^https?:\/\//i.test(origin.url) ? <a href={origin.url} target="_blank" rel="noreferrer">{origin.url.replace(/^https?:\/\/(www\.)?/i, '')}</a> : <div>{origin.url}</div>)}
          <div className="muted">Guardado só como registro: o conteúdo da página não foi copiado. Se o site sair do ar, as notas continuam.</div>
        </Notice>
        <Facts rows={[['Veio de', ARRIVED_BY[origin.input]], ['Lido em', created]]} />
      </>
    )
  }
  if (origin?.input === 'topic') {
    return (
      <>
        <Notice title={origin.name}>
          <div className="muted">Tema escrito por você em Novo conteúdo. Não há arquivo: a nota foi escrita pela IA a partir do tema.</div>
        </Notice>
        <Facts rows={[['Pedido em', created]]} />
      </>
    )
  }
  if (origin?.input === 'file') {
    const size = origin.sizeBytes ? formatBytes(origin.sizeBytes) : ''
    if (origin.removedAt) {
      return (
        <>
          <Notice gone title={`Arquivo apagado em ${date(origin.removedAt)}`}>
            <div className="muted">O arquivo foi apagado para liberar espaço. {whatStays(false, notes)}</div>
          </Notice>
          <Facts rows={[['Era', origin.name], ['Arquivo', size]]} />
        </>
      )
    }
    if (sourceExpired(origin)) {
      return (
        <>
          <Notice gone title={`O arquivo temporário expirou em ${date(origin.expiresAt!)}`}>
            <div className="muted">O arquivo saiu do serviço temporário. {whatStays(false, notes)}</div>
          </Notice>
          <Facts rows={[['Era', origin.name], ['Guardado em', storedIn(origin)]]} />
        </>
      )
    }
    const stored = isStored(origin)
    return (
      <>
        <Notice title={origin.name}>
          <div className="muted">{stored ? 'O arquivo está guardado com a nota.' : `Guardado só como registro: o arquivo não foi copiado. ${whatStays(false, notes)}`}</div>
          {stored && <DownloadSource origin={origin} />}
        </Notice>
        <Facts rows={[['Arquivo', size], ['Guardado em', stored ? storedIn(origin) : ''], ['Veio de', stored ? '' : ARRIVED_BY[origin.input]]]} />
      </>
    )
  }
  return (
    <>
      {opened ? opened.content ? <blockquote className="ep-paste">{opened.content}</blockquote> : <div className="muted">O texto colado não foi guardado.</div> : <div className="muted">Abrindo…</div>}
      <Facts rows={[['Tamanho', entry.words ? plural(entry.words, 'palavra', 'palavras') : ''], ['Colado em', created]]} />
    </>
  )
}

/** What a job is doing, using the unified Constitution IV WaitStatus component (Spec 009 FR-029 / Spec 012 FR-011). */
function JobProgress({ job, onCancel }: { job: Job; onCancel?: () => void }) {
  return (
    <div className="ep-progress">
      <WaitStatus wait={waitOfNoteJob(job)} onCancel={onCancel} quiet />
    </div>
  )
}

function Failure({ text, onRetry }: { text: string; onRetry?(): void }) {
  return (
    <div className="ep-error" role="alert">
      <span>{text}</span>
      {onRetry && (
        <button className="btn" onClick={onRetry}>
          Tentar de novo
        </button>
      )}
    </div>
  )
}

function Transcript({ entry, opened, canTranscribe, canPlay, playback, marking }: { entry: FileMeta; opened: OpenedFile | null; canTranscribe: boolean; canPlay: boolean; playback: ReturnType<typeof usePlayback>; marking: ReturnType<typeof useMarks> }) {
  // "?t=95": the speech a search found (FR-074), or a moment of the Ata
  const asked = new URLSearchParams(useLocation().search).get('t')
  const found = asked !== null && Number.isFinite(Number(asked)) ? Number(asked) : null
  const openOverlay = useUiStore(state => state.open)
  const readOnly = useLibraryStore(state => Boolean(state.sharedView))
  const here = useJobsStore(state => state.jobs.find(item => item.fileId === entry.id && item.kind === 'transcription' && (item.status === 'running' || item.status === 'error')))
  const dismiss = useJobsStore(state => state.dismiss)
  // with the note in the App the transcription runs in the account: its job shows here as one made here does (24/11)
  const inAccount = useAccountJobsStore(state => noteAccountJob(state.jobs, entry.id, TRANSCRIBING))
  const ended = useAccountJobsStore(state => state.jobs.find(item => item.fileId === entry.id && TRANSCRIBING.has(item.call) && item.state === 'done')?.id)
  // done in the account: the note is read again, so the transcription shows by itself even if the live channel missed the change
  useEffect(() => {
    if (!ended) return
    useLibraryStore.setState(state => {
      const fresh = { ...state.opened }
      delete fresh[entry.id]
      return { opened: fresh }
    })
    void useSyncStore.getState().syncNow().catch(() => undefined)
  }, [ended, entry.id])
  const job = here ?? (inAccount ? asNoteJob(inAccount, 'transcription') : undefined)
  const liveTranscript = useJobsStore(state => state.liveTranscript[entry.id])
  const streamEnded = useJobsStore(state => state.streamEnded[entry.id])
  // Spec 010 (US1): hydrate active transcript_stream on open, reconnect, or tab visibility return
  useEffect(() => {
    if (!inAccount || inAccount.state !== 'running') return
    let active = true
    const hydrate = () => {
      void noteStream(entry.id)
        .then(snap => {
          if (active && snap.active && snap.streamType === 'transcript' && Array.isArray(snap.blocks)) {
            useJobsStore.getState().setLiveTranscript(entry.id, snap.jobId ?? inAccount.id, snap.seq ?? 1, {
              phase: snap.phase ?? 'transcribing',
              doneParts: snap.doneParts ?? 0,
              totalParts: snap.totalParts ?? 0,
              speakers: snap.speakers ?? {},
              blocks: snap.blocks,
            })
          }
        })
        .catch(() => undefined)
    }
    hydrate()
    const onVisible = () => {
      if (document.visibilityState === 'visible') hydrate()
    }
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      active = false
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [entry.id, inAccount?.id, inAccount?.state])
  if (!opened) return <div className="muted">Abrindo…</div>
  const { recording, transcript } = opened.sidecar
  const running = job?.status === 'running'
  // a transcription asked in a window offers it again, as it was filled in; one of the account is asked again there
  const retry = here?.retry
  const again = here ? (retry && !readOnly ? () => (dismiss(here.id), openOverlay(retry)) : undefined) : inAccount && !readOnly ? () => void useAccountJobsStore.getState().retry(inAccount.id).catch(() => undefined) : undefined
  const interrupted = !running && streamEnded && (streamEnded.status === 'failed' || streamEnded.status === 'cancelled')
  const cancelRunning = !readOnly
    ? here
      ? () => useJobsStore.getState().cancel(here.id)
      : inAccount
        ? () => void useAccountJobsStore.getState().cancel(inAccount.id).catch(() => undefined)
        : undefined
    : undefined
  const status = job ? (
    running ? (
      <JobProgress job={job} onCancel={cancelRunning} />
    ) : (
      job.error && <Failure text={job.error} onRetry={again} />
    )
  ) : interrupted ? (
    <Failure text={streamEnded.reason ? `Transcrição interrompida: ${streamEnded.reason}` : 'Transcrição interrompida antes de terminar.'} onRetry={again} />
  ) : null
  if (running && liveTranscript?.blocks.length) {
    const liveRecording = {
      blocks: liveTranscript.blocks,
      speakers: Object.values(liveTranscript.speakers ?? {}).map(s => ({ ...s, suggested: false })),
      marks: recording?.marks ?? [],
    }
    return (
      <>
        {status}
        <TranscriptTab
          recording={liveRecording}
          name={entry.name}
          time={playback.time}
          onPlay={canPlay ? playback.playFrom : undefined}
          tools={false}
          live={{ phase: liveTranscript.phase, doneParts: liveTranscript.doneParts, totalParts: liveTranscript.totalParts }}
        />
      </>
    )
  }
  if (recording?.blocks.length) {
    // The same rename as in the note: every speech of that voice, the transcript, the note's text and the notes born of it (FR-060)
    const rename = (speakerId: string, name: string) => renameSpeakerOnClick(entry.id, speakerId, name)
    return (
      <>
        {status}
        {/* "Exportar" and "Refazer a transcrição" are in the "⋯" of the page (dono, 27/11); who only reads has no "⋯": "Exportar" stays here */}
        <TranscriptTab recording={withRecorder(recording, readOnly ? '' : recorderName(useAccountStore.getState().active()))} name={entry.name} time={playback.time} onPlay={canPlay ? playback.playFrom : undefined} onRename={readOnly ? undefined : (speakerId, name) => void rename(speakerId, name)} onMarks={readOnly ? undefined : marks => saveMarks(entry.id, marks)} editing={marking.editing} onEditing={marking.setEditing} found={found} tools={readOnly} onCloseWarning={readOnly ? undefined : () => forgetWarning(entry.id)} />
      </>
    )
  }
  if (transcript?.trim()) {
    return (
      <>
        {status}
        <MarkList marks={recording?.marks ?? []} actions={marking.actions} onPlay={canPlay ? playback.playFrom : undefined} />
        <p className="ep-plain">{transcript.trim()}</p>
      </>
    )
  }
  return (
    <>
      {status}
      <MarkList marks={recording?.marks ?? []} actions={marking.actions} onPlay={canPlay ? playback.playFrom : undefined} />
      {!running && (
        <div className="empty ep-empty">
          <div>
            <b>Sem transcrição ainda</b>
            <div className="muted">{canPlay ? 'Ela fica junto da mídia quando for feita.' : 'Sem o arquivo, não dá para transcrever.'}</div>
          </div>
          {canTranscribe && (
            <button className="btn" onClick={() => openOverlay({ kind: 'transcribe', fileId: entry.id })}>
              Transcrever
            </button>
          )}
        </div>
      )}
    </>
  )
}

interface TreeProps {
  parentId: string
  childrenOf: Map<string, FileMeta[]>
  folderName(id: string | null): string
  pathName(id: string | null): string
  /** After the notes: what is being made and has no note yet. */
  extra?: ReactNode
}

const nodeName = (name: string) => (
  <>
    <Icon name="file" />
    <span>{name}</span>
  </>
)

function Node({ file, ...tree }: { file: FileMeta } & Omit<TreeProps, 'parentId' | 'extra'>) {
  const job = useJobsStore(state => state.jobs.find(item => item.fileId === file.id && item.kind === 'generation' && (item.status === 'running' || item.status === 'error')))
  const openOverlay = useUiStore(state => state.open)
  const dismiss = useJobsStore(state => state.dismiss)
  const folders = useLibraryStore(state => state.folders)
  // a shared link brings no folder of who shared
  const readOnly = useLibraryStore(state => Boolean(state.sharedView))
  const running = job?.status === 'running'
  const unfinished = !running && file.status !== 'ready'
  // a lesson of a course waits for its turn: nothing went wrong
  const waiting = unfinished && !job && Boolean(courseOf(folders, file.folderId))
  const failed = unfinished && !waiting
  // a note that keeps a source inside another note (a YouTube link of "Gerar a partir disto"): its own icon, and it says its kind
  const entrada = isSourceNote(file)
  const name = entrada ? (
    <>
      <Icon name={entryKind(file).icon} />
      <span>{file.name}</span>
    </>
  ) : (
    nodeName(file.name)
  )
  return (
    <li>
      <div className="ep-node">
        {running || failed ? (
          <span className="ep-node-name">{name}</span>
        ) : (
          <Link className="ep-node-name" to={paths.file(file.id)}>
            {name}
          </Link>
        )}
        {entrada && <span className="ep-kind-tag">{entryKind(file).label}</span>}
        {running && <span className="pending">gerando…</span>}
        {waiting && <span className="pending">ainda não escrita</span>}
        {failed && <span className="ep-fail">falhou</span>}
        {!readOnly && (
          <Link className="ep-where" to={paths.folder(file.folderId)} title={tree.pathName(file.folderId)}>
            <Icon name="folder" />
            {tree.folderName(file.folderId)}
          </Link>
        )}
      </div>
      {running && <JobProgress job={job} />}
      {failed && <Failure text={job?.error ?? 'A geração não terminou. O material ficou guardado para tentar de novo.'} onRetry={() => (job && dismiss(job.id), openOverlay(job?.retry ?? { kind: 'pending', fileId: file.id }))} />}
      {Boolean(file.artifacts?.length) && (
        <div className="ep-arts">
          {file.artifacts!.map(artifact => (
            <Link key={artifact.id} className="ep-art" to={paths.file(file.id)}>
              <Icon name={ARTIFACT_ICON[artifact.kind]} />
              {artifact.name}
            </Link>
          ))}
        </div>
      )}
      {tree.childrenOf.has(file.id) && <Tree parentId={file.id} {...tree} />}
    </li>
  )
}

function Tree({ parentId, extra, ...tree }: TreeProps) {
  return (
    <ul className="ep-tree">
      {(tree.childrenOf.get(parentId) ?? []).map(file => (
        <Node key={file.id} file={file} {...tree} />
      ))}
      {extra}
    </ul>
  )
}

/** Made from the entrada, but with no note yet: an Ata is only created when it is ready, and a refused generation never is. */
function JobNode({ job, onRetry, onCancel }: { job: Job; onRetry(): void; onCancel?: () => void }) {
  const running = job.status === 'running'
  return (
    <li>
      <div className="ep-node">
        <span className="ep-node-name">{nodeName(job.title)}</span>
        {running ? <span className="pending">gerando…</span> : <span className="ep-fail">falhou</span>}
      </div>
      {running ? <JobProgress job={job} onCancel={onCancel} /> : <Failure text={job.error ?? job.message} onRetry={onRetry} />}
    </li>
  )
}

function EntryView({ fileId }: { fileId: string }) {
  const { meta: entry, opened, error } = useDocument(fileId)
  const media = useMeetingMedia(entry)
  const readOnly = useLibraryStore(state => Boolean(state.sharedView))
  const marking = useMarks(opened?.sidecar.recording?.marks ?? [], readOnly ? undefined : marks => saveMarks(fileId, marks))
  const playback = usePlayback(media, marking.add)
  const files = useLibraryStore(state => state.files)
  const folders = useLibraryStore(state => state.folders)
  const timeZone = useLibraryStore(state => state.index.settings.timezone)
  const hasMedia = useLibraryStore(state => state.hasMedia(fileId))
  const jobs = useJobsStore(state => state.jobs)
  const dismiss = useJobsStore(state => state.dismiss)
  const ui = useUiStore()
  const navigate = useNavigate()
  const pathName = usePathName()
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const [editingTranscript, setEditingTranscript] = useState(false)
  const [editingMarks, setEditingMarks] = useState(false)
  const family = useMemo(() => descendantsOf(files, fileId), [files, fileId])
  const childrenOf = useMemo(() => {
    const found = new Map<string, FileMeta[]>()
    for (const file of [...family].sort((a, b) => a.created.at.localeCompare(b.created.at))) found.set(file.parentFileId!, [...(found.get(file.parentFileId!) ?? []), file])
    return found
  }, [family])
  // a note generated in the account (the Ata, an Aula…) is born at the end: until then its job shows here as one made here (25/11:
  // "mandei gerar uma ata e continuou sem um loading")
  const accountJobs = useAccountJobsStore(state => state.jobs)
  const ownJobs = useMemo(() => {
    const here = jobs.filter(job => job.fileId === fileId && job.kind === 'generation' && (job.status === 'running' || job.status === 'error'))
    const there = accountJobs.filter(job => job.fileId === fileId && !TRANSCRIBING.has(job.call) && (job.state === 'queued' || job.state === 'running') && !here.some(item => item.id === job.id))
    return [...here, ...there.map(job => asNoteJob(job, 'generation'))]
  }, [jobs, accountJobs, fileId])
  // Spec 012 (FR-013): complete handoff from NewContentDialog when navigating to a newly created media entrada
  const handoff = ui.handoffFileId === fileId
  useEffect(() => {
    if (!handoff) return
    ui.set({ handoffFileId: null })
    ui.close()
  }, [handoff])
  // trashed: nothing left to see here
  useEffect(() => {
    if (entry?.deletedAt) navigate(paths.folder(entry.folderId), { replace: true })
  }, [entry?.deletedAt])

  if (!entry) {
    return (
      <div className="empty">
        <span>Nota não encontrada.</span>
        <Link className="btn" to={paths.library}>
          Ver a biblioteca
        </Link>
      </div>
    )
  }

  const date: Dated = iso => new Date(iso).toLocaleDateString('pt-BR', { timeZone, day: '2-digit', month: '2-digit', year: 'numeric' })
  const folderName = (id: string | null) => folders.find(folder => folder.id === id)?.name ?? 'Biblioteca'
  const kind = entryKind(entry)
  const isMedia = mediaOf(entry) !== 'text'
  const canPlay = media.available && entry.kept !== 'registro' && !entry.origin?.removedAt
  const count = familyCount(files, fileId)
  const transcribed = Boolean(opened?.sidecar.recording?.blocks.length || opened?.sidecar.transcript?.trim())
  const spoken = opened?.sidecar.recording?.blocks.length ? opened.sidecar.recording : null
  // a transcription on its way (here or in the account): "Refazer" waits for it
  const transcribing = jobs.some(job => job.fileId === fileId && job.kind === 'transcription' && job.status === 'running') || accountJobs.some(job => job.fileId === fileId && TRANSCRIBING.has(job.call) && (job.state === 'queued' || job.state === 'running'))
  const redoable = transcribed && canPlay && !transcribing
  const exportAs = (extension: 'txt' | 'srt') => spoken && saveTranscript(withRecorder(spoken, recorderName(useAccountStore.getState().active())), entry.name, extension)
  const generate = () => ui.open({ kind: 'generate-entry', fileId: entry.id })
  const removeMedia = () =>
    ui.open({
      kind: 'confirm',
      title: 'Apagar só a mídia?',
      text: 'O arquivo sai e o espaço é liberado. A nota fica marcada como mídia apagada, com a transcrição e as notas filhas.',
      ok: 'Apagar só a mídia',
      danger: true,
      onConfirm: async () => {
        await working('Apagando a mídia…', () => useLibraryStore.getState().removeMedia(entry.id), { done: 'Mídia apagada; a nota continua' })
      },
    })
  const action = (icon: IconName, label: string, run: () => void, danger = false) => (
    <button
      className={`mi ${danger ? 'danger' : ''}`}
      role="menuitem"
      onClick={() => {
        setMenu(null)
        run()
      }}
    >
      <Icon name={icon} />
      {label}
    </button>
  )

  return (
    <div className="entry-page">
      <SyncLocalBanner fileId={entry.id} />
      <article className="ep-entry" aria-label={entry.name}>
        <header className="ep-head">
          <div className="ep-title">
            <span className="ep-icon">
              <Icon name={kind.icon} />
            </span>
            <div className="ep-title-text">
              <h1>{entry.name}</h1>
              <div className="doc-meta">
                <span className="ep-kind">{kind.label}</span>
                {readOnly ? (
                  <SharedBadge label />
                ) : (
                  <button title={pathName(entry.folderId)} onClick={() => navigate(paths.folder(entry.folderId))}>
                    <Icon name="folder" />
                    {folderName(entry.folderId)}
                  </button>
                )}
                <span>{date(entry.created.at)}</span>
              </div>
            </div>
          </div>
          {readOnly ? (
            <div className="ep-actions">
              <SharedBadge button />
            </div>
          ) : (
            <div className="ep-actions">
              <button className="btn" onClick={() => ui.open({ kind: 'chat', fileId: entry.id })}>
                <Icon name="chat" />
                Chat
              </button>
              <button className="btn primary ep-gen" onClick={generate}>
                <Icon name="plus" />
                Gerar desta nota
              </button>
              <button
                className="ibtn"
                aria-label="Mais ações"
                aria-haspopup="menu"
                aria-expanded={Boolean(menu)}
                onClick={event => {
                  const box = event.currentTarget.getBoundingClientRect()
                  setMenu({ x: box.right - 240, y: box.bottom + 4 })
                }}
              >
                <Icon name="dots" />
              </button>
              {menu && (
                <Popover x={menu.x} y={menu.y} onClose={() => setMenu(null)} label="Ações da nota">
                  {spoken && action('download', 'Exportar a transcrição (.txt)', () => exportAs('txt'))}
                  {spoken && action('download', 'Exportar a transcrição (.srt)', () => exportAs('srt'))}
                  {redoable && action('sync', 'Refazer a transcrição', () => ui.open({ kind: 'transcribe', fileId: entry.id }))}
                  {(spoken || redoable) && <div className="sep" />}
                  {action('pen', 'Renomear', () => ui.open({ kind: 'rename', target: 'file', id: entry.id }))}
                  {action('move', 'Mover para…', () => ui.open({ kind: 'move', fileIds: [entry.id], folderIds: [] }))}
                  {action('link', 'Compartilhar…', () => ui.open({ kind: 'share', target: 'entrada', id: entry.id }))}
                  {hasMedia && action('trash', 'Apagar só a mídia…', removeMedia)}
                  {action('trash', 'Apagar…', () => ui.open({ kind: 'delete-family', fileId: entry.id }), true)}
                </Popover>
              )}
            </div>
          )}
        </header>
        {error && <div className="banner">{error}</div>}
        <div className={`ep-cards ${isMedia ? 'ep-three' : ''}`}>
          <section className="ep-card ep-original" aria-label="Original">
            <h2>Original</h2>
            <div className="ep-card-body">
              <Original entry={entry} opened={opened} media={media} playback={playback} date={date} notes={count.notes} onEditMarks={!readOnly && canPlay ? () => setEditingMarks(true) : undefined} />
            </div>
          </section>
          {isMedia && (
            <section className="ep-card ep-trans" aria-label="Transcrição">
              <div className="ep-card-head">
                <h2>Transcrição</h2>
                {!readOnly && spoken && !transcribing && (
                  <button type="button" className="btn ep-edit-tr" onClick={() => setEditingTranscript(true)}>
                    <Icon name="pen" />
                    Editar transcrição
                  </button>
                )}
              </div>
              <div className="ep-card-body">
                <Transcript entry={entry} opened={opened} canPlay={canPlay} canTranscribe={canPlay && !readOnly} playback={playback} marking={marking} />
              </div>
            </section>
          )}
          <section className="ep-card ep-family" aria-label="O que nasceu daqui">
            <h2>
              O que nasceu daqui
              <span className="ep-count">{countText(count)}</span>
            </h2>
            <div className="ep-card-body">
              {family.length || ownJobs.length ? (
                <Tree
                  parentId={entry.id}
                  childrenOf={childrenOf}
                  folderName={folderName}
                  pathName={pathName}
                  extra={ownJobs.map(job => (
                    <JobNode
                      key={job.id}
                      job={job}
                      onCancel={
                        !readOnly
                          ? () => {
                              if (accountJobs.some(item => item.id === job.id)) void useAccountJobsStore.getState().cancel(job.id).catch(() => undefined)
                              else useJobsStore.getState().cancel(job.id)
                            }
                          : undefined
                      }
                      onRetry={() => {
                        dismiss(job.id)
                        // the window that asked comes back as it was filled in
                        if (job.retry) ui.open(job.retry)
                        else generate()
                      }}
                    />
                  ))}
                />
              ) : (
                <div className="empty ep-empty">
                  <div>
                    <b>{readOnly ? 'Nenhuma nota veio no link' : 'Nada nasceu daqui ainda'}</b>
                    <div className="muted">{readOnly ? 'Quem compartilhou mandou só esta nota, sem as filhas.' : !isMedia ? 'Gere uma nota filha a partir desta.' : canPlay && !transcribed ? 'Gere uma transcrição, uma ata ou uma aula a partir desta mídia.' : 'Gere uma ata, uma aula ou uma explicação a partir desta nota.'}</div>
                  </div>
                  {!readOnly && (
                    <button className="btn primary" onClick={generate}>
                      <Icon name="plus" />
                      Gerar desta nota
                    </button>
                  )}
                </div>
              )}
            </div>
          </section>
        </div>
      </article>
      {editingTranscript && !readOnly && spoken && (
        <TranscriptEditModal
          fileId={entry.id}
          name={entry.name}
          recording={withRecorder(spoken, recorderName(useAccountStore.getState().active()))}
          onPlay={canPlay ? playback.playFrom : undefined}
          onConfirm={nextTexts => saveTranscriptEditsOnConfirm(entry.id, nextTexts)}
          onClose={() => setEditingTranscript(false)}
        />
      )}
      {editingMarks && !readOnly && isMedia && (
        <MediaMarksEditor
          title={entry.name}
          media={media}
          durationHint={entry.origin?.durationSeconds ?? 0}
          marks={opened?.sidecar.recording?.marks ?? []}
          onSaveMarks={next => saveMarks(fileId, next)}
          onClose={() => setEditingMarks(false)}
        />
      )}
    </div>
  )
}

/** Keyed by the entrada, so the player and its time never pass from one to the next. */
export function EntryPage({ fileId }: { fileId: string }) {
  return <EntryView key={fileId} fileId={fileId} />
}
