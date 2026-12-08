import { useEffect, useMemo, useRef, useState } from 'react'
import { useInRouterContext, useNavigate } from 'react-router-dom'

import type { Settings } from '@/types/domain'
import { AccountSpace } from '@/components/dialogs/AccountSpace'
import { AiSettings } from '@/components/dialogs/AiSettings'
import { AppStructureSection, useStructureOn } from '@/components/dialogs/AppStructure'
import { IntegrationStatus } from '@/components/dialogs/IntegrationStatus'
import { LanguageSettingsTab } from '@/components/dialogs/LanguageSettingsTab'
import { ServerDevices } from '@/components/dialogs/ServerDevices'
import { Icon } from '@/components/ui/Icon'
import { PlacesPanel } from '@/components/dialogs/PlacesPanel'
import { isNarrowScreen } from '@/hooks/use-is-narrow'
import { fromLegacy, legacyAiOf } from '@/lib/ai/config'
import { DEFAULT_STORAGE_LIMIT_BYTES, defaultSettings } from '@/lib/defaults'
import { currentDevice } from '@/lib/device'
import { paths } from '@/lib/paths'
import { storageBreakdown, type StorageBreakdown } from '@/lib/storage/storage-usage'
import { useAccountStore } from '@/stores/account'
import { useLibraryStore } from '@/stores/library'
import { useModelsStore } from '@/stores/models'
import { useServerAccount } from '@/stores/server-account'
import { isOnline, useSyncStore } from '@/stores/sync'
import { type SettingsTab, useUiStore } from '@/stores/ui'
import { agoText, formatBytes } from '@/utils/format'

const LANGUAGES = [
  ['', 'Detectar sozinho'],
  ['pt', 'Português'],
  ['en', 'Inglês'],
  ['es', 'Espanhol'],
  ['fr', 'Francês'],
  ['de', 'Alemão'],
  ['it', 'Italiano'],
]

const MB = 1024 * 1024

function LinksTab() {
  const settings = useLibraryStore(state => state.index.settings)
  const updateSettings = useLibraryStore(state => state.updateSettings)
  const [ext, setExt] = useState<{ installed: boolean; version?: string; checking: boolean }>({ installed: false, checking: true })
  const [mobile, setMobile] = useState(false)
  const mountedRef = useRef(true)

  const checkExt = () => {
    if (!mountedRef.current || typeof window === 'undefined') return
    setExt(prev => ({ ...prev, checking: true }))
    void import('@/lib/youtube/extension-bridge')
      .then(async ({ detectYoutubeExtension, isMobileDevice }) => {
        if (!mountedRef.current || typeof window === 'undefined') return
        setMobile(isMobileDevice())
        const res = await detectYoutubeExtension(700)
        if (!mountedRef.current || typeof window === 'undefined') return
        setExt({ installed: res.installed, version: res.version, checking: false })
      })
      .catch(() => {
        if (!mountedRef.current || typeof window === 'undefined') return
        setExt({ installed: false, checking: false })
      })
  }

  useEffect(() => {
    mountedRef.current = true
    checkExt()
    return () => {
      mountedRef.current = false
    }
  }, [])

  const downloadHref = `${import.meta.env.BASE_URL ?? '/'}downloads/estudo-youtube-extensao.zip`

  return (
    <>
      <div className="field">
        <span className="lab">Link do YouTube</span>
        <div className="opts" role="radiogroup">
          <button className="opt" role="radio" aria-checked={settings.youtube.reader === 'youtube-transcript'} onClick={() => void updateSettings({ youtube: { ...settings.youtube, reader: 'youtube-transcript' } })}>
            <span className="radio" />
            <span>
              <b>Legendas automáticas (recomendado)</b>
              <span>
                Usa cache do app, extensão do navegador (se instalada) e múltiplas rotas de legenda no servidor sem depender de um único site.
              </span>
            </span>
          </button>
          <button className="opt" role="radio" aria-checked={settings.youtube.reader === 'gemini'} onClick={() => void updateSettings({ youtube: { ...settings.youtube, reader: 'gemini' } })}>
            <span className="radio" />
            <span>
              <b>Gemini (Google)</b>
              <span>
                Chave grátis. Assiste o vídeo, inclusive sem legenda. <span className="lim">Até 8 h de vídeo por dia, só vídeo público.</span>
              </span>
            </span>
          </button>
        </div>
      </div>
      {settings.youtube.reader === 'gemini' && (
        <div className="field">
          <label htmlFor="gemini-key">Chave do Gemini</label>
          <input className="input" id="gemini-key" type="password" autoComplete="off" value={settings.youtube.geminiApiKey} onChange={event => void updateSettings({ youtube: { ...settings.youtube, geminiApiKey: event.target.value } })} />
        </div>
      )}

      <div className="field yt-ext-card">
        <div className="yt-ext-head">
          <span className="lab">Extensão do navegador para YouTube</span>
          {!mobile && (
            <span className={`yt-ext-badge ${ext.installed ? 'ok' : ''}`} role="status">
              {ext.checking ? 'Verificando…' : ext.installed ? `Conectada (v${ext.version ?? '1.0.0'})` : 'Não instalada neste navegador'}
            </span>
          )}
        </div>
        {mobile ? (
          <p className="muted yt-ext-desc">
            Opcional apenas no computador — no celular o servidor busca as legendas automaticamente (e usa seu computador conectado se estiver aberto).
          </p>
        ) : (
          <>
            <p className="muted yt-ext-desc">
              Busca legendas silenciosamente pelo seu navegador (sem abrir abas e sem permissões invasivas), inclusive para pedidos feitos pelo celular quando o computador estiver aberto.
            </p>
            <div className="yt-ext-actions">
              <a className="btn primary" href={downloadHref} download="estudo-youtube-extensao.zip">
                <Icon name="download" />
                Baixar extensão (.zip)
              </a>
              <button type="button" className="btn" onClick={checkExt} disabled={ext.checking}>
                Verificar novamente
              </button>
            </div>
            <details className="yt-ext-steps">
              <summary>Como instalar em 3 passos (fora da loja do navegador)</summary>
              <ol>
                <li>Baixe e descompacte o arquivo <code>estudo-youtube-extensao.zip</code> em uma pasta fixa.</li>
                <li>No Chrome, Edge ou Brave, abra <code>chrome://extensions</code>, ative o <b>Modo do desenvolvedor</b> e clique em <b>Carregar sem compactação</b> selecionando a pasta descompactada.</li>
                <li>No Firefox, abra <code>about:debugging#/runtime/this-firefox</code> e clique em <b>Carregar extensão temporária</b> apontando para <code>manifest.json</code>. Depois recarregue esta página.</li>
              </ol>
            </details>
          </>
        )}
      </div>

      <div className="banner info">
        <Icon name="info" />
        <span>Link de site é lido pelo Jina Reader (grátis, 20 pedidos por minuto).</span>
      </div>
    </>
  )
}

function AccountSpaceWithNav({ onMove }: { onMove(id: string): void }) {
  const navigate = useNavigate()
  return (
    <AccountSpace
      onMove={onMove}
      onOpenFolder={folderId => {
        useUiStore.getState().close()
        navigate(paths.folder(folderId))
      }}
    />
  )
}

function AccountSpaceInSettings({ onMove }: { onMove(id: string): void }) {
  return useInRouterContext() ? <AccountSpaceWithNav onMove={onMove} /> : <AccountSpace onMove={onMove} />
}

function StorageTab({ focusId }: { focusId?: string }) {
  const account = useAccountStore(state => state.active())
  const usage = useSyncStore(state => state.usage)
  const refreshUsage = useSyncStore(state => state.refreshUsage)
  const limit = useLibraryStore(state => state.index.settings.storageLimitBytes)
  const updateSettings = useLibraryStore(state => state.updateSettings)
  const [draft, setDraft] = useState(limit ?? DEFAULT_STORAGE_LIMIT_BYTES)
  useEffect(() => void refreshUsage(), [refreshUsage])
  const percent = usage && limit ? Math.min(100, (usage.appBytes / limit) * 100) : 0
  // spec 007 (história 5): with the structure on, the space of the account in the App comes first
  const appOn = useLibraryStore(state => state.appOn)
  return (
    <>
      {appOn && <AccountSpaceInSettings onMove={id => useUiStore.getState().open({ kind: 'settings', tab: 'storage', focusId: id })} />}
      <div className="field">
        {/* with the App's space above, these two are about the app's files in the Google Drive (revisão de design da spec 007) */}
        <span className="lab">{appOn ? 'Arquivos do app no Google Drive' : 'Uso do app'}</span>
        <div className="usebar">
          <i style={{ width: `${Math.max(percent, 1.2)}%`, background: 'var(--acc1)' }} />
        </div>
        <span className="usage">
          {formatBytes(usage?.appBytes)} {limit ? `de ${formatBytes(limit)}` : '(sem limite definido)'}
        </span>
      </div>
      <div className="field">
        <label htmlFor="lim">
          {appOn ? 'Limite no Google Drive' : 'Limite do app'}: {formatBytes(draft)}
        </label>
        <input type="range" id="lim" min={256 * MB} max={10240 * MB} step={256 * MB} value={draft} onChange={event => setDraft(Number(event.target.value))} onMouseUp={() => void updateSettings({ storageLimitBytes: draft })} onKeyUp={() => void updateSettings({ storageLimitBytes: draft })} />
        <span className="faint" style={{ fontSize: 12 }}>
          O app confere antes de cada gravação e bloqueia o que passar do limite, dizendo quanto falta.
        </span>
      </div>
      {account.kind === 'google' ? (
        <div className="field">
          <span className="lab">Google Drive</span>
          <div className="usebar">
            <i style={{ width: `${usage?.cloudTotalBytes ? ((usage.cloudUsedBytes ?? 0) / usage.cloudTotalBytes) * 100 : 0}%`, background: 'var(--t-exp)' }} />
          </div>
          <span className="usage">
            {formatBytes(usage?.cloudUsedBytes)} de {formatBytes(usage?.cloudTotalBytes)} usados na conta · o app usa {formatBytes(usage?.appBytes)}
          </span>
        </div>
      ) : (
        <div className="banner info">
          <Icon name="info" />
          <span>No perfil Local, tudo fica neste navegador (espaço livre estimado: {formatBytes(usage?.cloudTotalBytes)}). O app pediu ao navegador para não apagar esses dados.</span>
        </div>
      )}
      {/* "Locais": where each folder and note is kept (spec 003, história 9) */}
      <div className="field">
        <span className="lab">Locais</span>
        <PlacesPanel focusId={focusId} />
      </div>
    </>
  )
}

function DevicesTab() {
  const account = useAccountStore(state => state.active())
  const signedIn = useServerAccount(state => state.status === 'signed-in')
  // With a session on the Estudo server, its devices come first (spec 003, entrega 3, opção B); the Drive presence stays below.
  if (signedIn) {
    return (
      <>
        <ServerDevices />
        {account.kind !== 'local' && <DriveDevices />}
      </>
    )
  }
  return <DriveDevices />
}

function DriveDevices() {
  const account = useAccountStore(state => state.active())
  const devices = useSyncStore(state => state.devices)
  const me = currentDevice()
  if (account.kind === 'local') {
    return (
      <div className="banner info">
        <Icon name="info" />
        <span>O perfil Local não sincroniza: só existe este navegador. Entre com o Google para ver os seus dispositivos.</span>
      </div>
    )
  }
  const sorted = [...devices].sort((a, b) => b.lastSeen.localeCompare(a.lastSeen))
  return (
    <div className="field">
      <span className="lab">Logados agora ou há pouco</span>
      <div>
        {sorted.map(device => {
          const online = isOnline(device)
          return (
            <div key={device.id} className="dev">
              <Icon name="monitor" />
              <div>
                <div>
                  {device.name}
                  {device.id === me.id ? ' (este navegador)' : ''}
                </div>
                <div className="faint" style={{ fontSize: 12 }}>
                  visto {agoText(device.lastSeen)}
                </div>
              </div>
              <span className={`st ${online ? 'on' : ''}`}>{online ? 'logado' : 'fora'}</span>
            </div>
          )
        })}
        {!sorted.length && <span className="muted">Ainda sincronizando…</span>}
      </div>
      <span className="faint" style={{ fontSize: 12 }}>
        Cada navegador marca presença na pasta devices/ a cada sincronização. Logado = visto nos últimos 10 min.
      </span>
    </div>
  )
}

function GeneralTab() {
  const settings = useLibraryStore(state => state.index.settings)
  const updateSettings = useLibraryStore(state => state.updateSettings)
  const zones = useMemo(() => {
    try {
      return (Intl as unknown as { supportedValuesOf(key: string): string[] }).supportedValuesOf('timeZone')
    } catch {
      return ['America/Sao_Paulo', 'America/Manaus', 'America/Recife', 'Europe/Lisbon', 'UTC']
    }
  }, [])
  return (
    <>
      <div className="field">
        <label htmlFor="tz">Fuso horário</label>
        <select className="input" id="tz" value={settings.timezone} onChange={event => void updateSettings({ timezone: event.target.value })}>
          {zones.map(zone => (
            <option key={zone} value={zone}>
              {zone}
            </option>
          ))}
        </select>
      </div>
      <div className="field">
        <label htmlFor="tr-lang">Idioma falado</label>
        <select className="input" id="tr-lang" value={settings.transcription.language} onChange={event => void updateSettings({ transcription: { ...settings.transcription, language: event.target.value } })}>
          {LANGUAGES.map(([value, label]) => (
            <option key={value} value={value}>
              {label}
            </option>
          ))}
        </select>
      </div>
      <div className="field">
        <label htmlFor="tr-terms">Siglas, nomes e termos que costumam sair errados</label>
        <textarea className="input" id="tr-terms" rows={3} placeholder="Um por linha. Ex.: API, Kubernetes, Ana Paula" value={settings.transcription.terms ?? ''} onChange={event => void updateSettings({ transcription: { ...settings.transcription, terms: event.target.value } })} />
        <span className="muted" style={{ fontSize: 12.5 }}>Vão junto com cada transcrição e com a revisão por IA, para o texto sair com a escrita certa.</span>
      </div>
      <div className="field">
        <label htmlFor="exam-mode">Prova</label>
        <select className="input" id="exam-mode" value={settings.examOneAtATime ? 'one' : 'all'} onChange={event => void updateSettings({ examOneAtATime: event.target.value === 'one' })}>
          <option value="all">Todas as questões de uma vez</option>
          <option value="one">Uma questão por vez</option>
        </select>
      </div>
      <SettingsImport />
    </>
  )
}

function readText(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result ?? ''))
    reader.onerror = () => reject(reader.error)
    reader.readAsText(file)
  })
}

function settingsFrom(text: string): Partial<Settings> | null {
  try {
    const parsed = JSON.parse(text) as { settings?: Partial<Settings> } & Partial<Settings>
    const found = parsed.settings ?? parsed
    return found && typeof found === 'object' && ('ai' in found || 'aiConfig' in found || 'transcription' in found) ? found : null
  } catch {
    return null
  }
}

function SettingsImport() {
  const updateSettings = useLibraryStore(state => state.updateSettings)
  const [status, setStatus] = useState<string | null>(null)
  const restore = async (file: File | undefined) => {
    if (!file) return
    const imported = settingsFrom(await readText(file))
    if (!imported) {
      setStatus('Esse arquivo não tem configurações do app. Escolha o study-helper.json da pasta .sync-study-helper.')
      return
    }
    // A file saved before Provedores/Modelos/Padrões gets its old AI fields mapped, like on load.
    const aiConfig = imported.aiConfig ?? fromLegacy({ ...defaultSettings(), ...imported })
    await updateSettings({ ...imported, aiConfig, ai: legacyAiOf(aiConfig) })
    setStatus('Configurações trazidas do arquivo: IA, transcrição, links, fuso e o resto.')
  }
  return (
    <div className="field">
      <span className="lab">Trazer configurações de um arquivo</span>
      <span className="faint" style={{ fontSize: 12 }}>
        Escolha o study-helper.json de uma pasta .sync-study-helper (de outra conta ou de uma cópia) para trazer todas as configurações de lá.
      </span>
      <label className="btn" style={{ justifySelf: 'start' }}>
        <Icon name="upload" />
        Escolher o study-helper.json
        <input type="file" accept=".json,application/json" hidden aria-label="Arquivo de configurações" onChange={event => void restore(event.target.files?.[0])} />
      </label>
      {status && (
        <span role="status" style={{ fontSize: 13 }}>
          {status}
        </span>
      )}
    </div>
  )
}

function OthersTab() {
  const [breakdown, setBreakdown] = useState<StorageBreakdown | null>(null)
  useEffect(() => {
    void storageBreakdown()
      .then(setBreakdown)
      .catch(() => setBreakdown({ mediaBytes: 0, appBytes: 0, totalBytes: 0 }))
  }, [])
  const parts: [string, number][] = breakdown
    ? [
        ['Gravações em Mídias', breakdown.mediaBytes],
        ['Dados do app (notas, cache e configurações)', breakdown.appBytes],
      ]
    : []
  return (
    <>
      <AppStructureSection />
      <div className="field">
        <span className="lab">Integração no computador</span>
        <IntegrationStatus />
      </div>
      <div className="field">
        <span className="lab">Quanto o app ocupa neste navegador</span>
        {breakdown === null ? (
          <span className="faint">Medindo…</span>
        ) : (
          <>
            {parts.map(([name, bytes]) => (
              <span key={name} className="usage" style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                <span>{name}</span>
                <span>{formatBytes(bytes)}</span>
              </span>
            ))}
            <span className="usage" style={{ display: 'flex', justifyContent: 'space-between', gap: 8, fontWeight: 600 }}>
              <span>Total</span>
              <span>{formatBytes(breakdown.totalBytes)}</span>
            </span>
          </>
        )}
      </div>
    </>
  )
}

const TABS: [SettingsTab, string][] = [
  ['ai', 'Inteligência artificial'],
  ['links', 'Links'],
  ['storage', 'Armazenamento'],
  ['devices', 'Dispositivos'],
  ['languages', 'Idiomas'],
  ['general', 'Geral'],
  ['others', 'Outros'],
]

export function SettingsDialog({ initial, focusId }: { initial?: SettingsTab; focusId?: string }) {
  const close = useUiStore(state => state.close)
  const adding = useModelsStore(state => state.adding)
  // Idioma falado and the terms moved to Geral; the old "Transcrição" link opens it.
  const [tab, setTab] = useState<SettingsTab>(initial === 'transcription' ? 'general' : !initial || initial === 'appearance' ? 'ai' : initial)
  // On the phone, opened without a section, it starts on the list of sections.
  const [menu, setMenu] = useState(() => !initial && isNarrowScreen())
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => event.key === 'Escape' && !event.defaultPrevented && close()
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [close])
  // With the structure of the app on, the server provides AI and reads links/YouTube (spec 006 FR-032, spec 008 FR-006): both sections hide while keeping saved keys intact.
  const structureOn = useStructureOn()
  const tabs = structureOn ? TABS.filter(([id]) => id !== 'ai' && id !== 'links') : TABS
  const current = tabs.some(([id]) => id === tab) ? tab : 'others'
  const label = tabs.find(([id]) => id === current)?.[1] ?? 'Configurações'
  return (
    <div className="scrim" inert={adding} onMouseDown={event => event.target === event.currentTarget && close()}>
      <div className="dialog settings" role="dialog" aria-label="Configurações">
        <div className="dh">
          {!menu && (
            <button className="ibtn on-phone" aria-label="Voltar" onClick={() => setMenu(true)}>
              <Icon name="back" />
            </button>
          )}
          <h2>
            <span className="on-desk">Configurações</span>
            <span className="on-phone">{menu ? 'Configurações' : label}</span>
          </h2>
          <button className="ibtn" onClick={close} aria-label="Fechar">
            <Icon name="x" />
          </button>
        </div>
        <div className={`set-grid${menu ? ' is-menu' : ''}`}>
          <nav className="set-nav" aria-label="Seções">
            {tabs.map(([id, name]) => (
              <button
                key={id}
                aria-pressed={current === id}
                onClick={() => {
                  setTab(id)
                  setMenu(false)
                }}
              >
                {name}
              </button>
            ))}
          </nav>
          <div className={`set-body${current === 'ai' ? ' ias' : ''}`}>
            {current === 'ai' && <AiSettings />}
            {current === 'links' && <LinksTab />}
            {current === 'storage' && <StorageTab focusId={focusId} />}
            {current === 'devices' && <DevicesTab />}
            {current === 'languages' && <LanguageSettingsTab />}
            {current === 'general' && <GeneralTab />}
            {current === 'others' && <OthersTab />}
          </div>
        </div>
      </div>
    </div>
  )
}
