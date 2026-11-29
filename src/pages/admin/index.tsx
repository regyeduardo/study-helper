import { type FormEvent, Fragment, type KeyboardEvent, useCallback, useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'

import { Icon } from '@/components/ui/Icon'
import {
  type AdminAccount,
  adminAccounts,
  adminCancelCode,
  adminCodes,
  adminCreateCode,
  adminJobMetrics,
  type AdminJobMetricStep,
  adminMetrics,
  type AdminMetricsResponse,
  adminRefreshCatalog,
  adminRevoke,
  adminAi,
  adminSetAi,
  adminSetSettings,
  adminSettings,
  apiMessage,
  type PromoCode,
  type RecommendedFallback,
} from '@/controllers/api.controller'
import { blocking } from '@/lib/blocking'
import { AiConfigSource, AiSettings } from '@/components/dialogs/AiSettings'
import { APP_KEY, followAdminChoice, fromAppConfig, toAppConfig } from '@/lib/ai/app-ai'
import type { AiConfig } from '@/types/domain'
import { useServerAccount } from '@/stores/server-account'
import { useUiStore } from '@/stores/ui'
import { agoText, formatBytes } from '@/utils/format'
import '@/styles/admin.css'

export { ADMIN_PATH } from '@/lib/paths'

type Tab = 'codes' | 'accounts' | 'ai' | 'metrics' | 'settings'
const TABS: [Tab, string][] = [
  ['codes', 'Códigos'],
  ['accounts', 'Contas'],
  ['ai', 'IA do app'],
  ['metrics', 'Desempenho'],
  ['settings', 'Configuração'],
]

const CODE_STATUS: Record<PromoCode['status'], [string, string]> = {
  active: ['Ativo', 'ok'],
  'used-up': ['Esgotado', 'muted'],
  expired: ['Vencido', 'warn'],
  canceled: ['Cancelado', 'bad'],
}
const FILTERS: [PromoCode['status'] | 'all', string][] = [
  ['all', 'Todos'],
  ['active', 'Ativos'],
  ['used-up', 'Esgotados'],
  ['expired', 'Vencidos'],
  ['canceled', 'Cancelados'],
]
const ACCOUNT_STATUS: Record<AdminAccount['status'], [string, string]> = {
  'no-code': ['Sem código', 'muted'],
  enabled: ['Liberada', 'ok'],
  revoked: ['Acesso retirado', 'bad'],
}

/** A code read in groups of four, as people copy it: "K7QM 3XRT 9PWD". */
const grouped = (code: string) => code.match(/.{1,4}/g)?.join(' ') ?? code
const count = (value: number) => value.toLocaleString('pt-BR')
const formatUsd = (value: number) => `US$ ${value.toLocaleString('pt-BR', { minimumFractionDigits: 2, maximumFractionDigits: value > 0 && value < 0.01 ? 4 : 2 })}`
const formatPct = (rate: number) => `${Math.round(Math.max(0, Math.min(1, rate)) * 100)}%`
const formatMs = (ms: number | null | undefined): string => {
  if (ms === null || ms === undefined || Number.isNaN(ms)) return '—'
  if (ms < 1000) return `${Math.round(ms)} ms`
  if (ms < 60_000) return `${(ms / 1000).toFixed(1).replace('.', ',')} s`
  const mins = Math.floor(ms / 60_000)
  const secs = Math.round((ms % 60_000) / 1000)
  return secs > 0 ? `${mins}m ${secs}s` : `${mins}m`
}

const JOB_KIND_LABEL: Record<string, string> = {
  write: 'Aula / explicação',
  note: 'Nota / aula',
  ata: 'Ata de reunião',
  ata_screen: 'Ata (telas)',
  exam: 'Prova',
  flashcards: 'Flashcards',
  cards: 'Flashcards',
  mapa: 'Mapa mental',
  map: 'Mapa mental',
  transcribe: 'Transcrição',
  video: 'Vídeo',
  audio: 'Áudio',
  langs: 'Idiomas',
  languages: 'Idiomas',
  tags: 'Tags',
  chat: 'Chat',
  tutor: 'Chat tutor',
  map_chat: 'Chat do mapa',
  screen_index: 'Índice de telas',
}
const kindLabel = (kind: string) => JOB_KIND_LABEL[kind] ?? kind

const DEGRADATION_LABEL: Record<string, string> = {
  truncation_retry: 'Truncamento',
  json_mode_dropped: 'Sem modo JSON',
  fallback_model: 'Reserva',
  salvage_json: 'JSON reparado',
  empty_retry: 'Resposta vazia',
}
const degradationLabel = (code: string) => DEGRADATION_LABEL[code] ?? code

const METRIC_STATUS: Record<'ok' | 'degraded' | 'failed', [string, string]> = {
  ok: ['OK', 'ok'],
  degraded: ['Degradado', 'warn'],
  failed: ['Falha', 'bad'],
}
/** Validity is a day: read in UTC, so it never slips to the day before. */
const utcDay = (iso: string | null) => (iso ? new Date(iso).toLocaleDateString('pt-BR', { timeZone: 'UTC' }) : 'sem data')
const localDay = (iso: string | null) => (iso ? new Date(iso).toLocaleDateString('pt-BR') : 'sem data')
const inThirtyDays = () => new Date(Date.now() + 30 * 86400000).toISOString().slice(0, 10)

function whoUsed(code: PromoCode): string {
  const names = code.accounts.map(account => account.name || account.email)
  if (!names.length) return ''
  return names.length <= 3 ? names.join(', ') : `${names.slice(0, 3).join(', ')} e mais ${names.length - 3}`
}

function Problem({ error }: { error: unknown }) {
  return (
    <div className="banner" role="alert">
      <Icon name="warn" />
      <span>{apiMessage(error)}</span>
    </div>
  )
}

function CodesTab() {
  const ui = useUiStore()
  const [codes, setCodes] = useState<PromoCode[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [filter, setFilter] = useState<PromoCode['status'] | 'all'>('all')
  const [madeFor, setMadeFor] = useState('')
  const [people, setPeople] = useState('1')
  const [until, setUntil] = useState(inThirtyDays)
  const [busy, setBusy] = useState(false)
  const [created, setCreated] = useState<PromoCode | null>(null)

  const load = () =>
    adminCodes()
      .then(list => {
        setCodes(list)
        setError(null)
      })
      .catch(setError)
  useEffect(() => void load(), [])

  const create = async (event: FormEvent) => {
    event.preventDefault()
    setBusy(true)
    try {
      const code = await adminCreateCode({ madeFor: madeFor.trim() || undefined, maxUses: Math.max(1, Number(people) || 1), validUntil: until })
      setCreated(code)
      setCodes(list => [code, ...(list ?? [])])
      setMadeFor('')
      setError(null)
    } catch (failure) {
      setError(failure)
    } finally {
      setBusy(false)
    }
  }

  const copy = async (code: string) => {
    try {
      await navigator.clipboard.writeText(grouped(code))
      ui.toast('Código copiado. Mande para a pessoa por mensagem.')
    } catch {
      ui.toast(`Não deu para copiar. O código é ${grouped(code)}.`)
    }
  }

  const cancel = (code: PromoCode) =>
    ui.open({
      kind: 'confirm',
      title: 'Cancelar este código?',
      text: `Ninguém mais consegue usar ${grouped(code.code)}. Quem já entrou com ele continua com acesso.`,
      ok: 'Cancelar o código',
      danger: true,
      onConfirm: async () => {
        try {
          // the app waits in its window until the list comes back with the code canceled
          await blocking('Cancelando o código…', async () => {
            await adminCancelCode(code.id)
            await load()
          })
        } catch (failure) {
          setError(failure)
        }
      },
    })

  const count = (status: PromoCode['status'] | 'all') => (codes ?? []).filter(code => status === 'all' || code.status === status).length
  const shown = (codes ?? []).filter(code => filter === 'all' || code.status === filter)

  return (
    <>
      <form className="adm-new" onSubmit={event => void create(event)}>
        <label className="field adm-for">
          <span className="lab">Para quem (opcional)</span>
          <input className="input" value={madeFor} onChange={event => setMadeFor(event.target.value)} placeholder="Ex.: turma de inglês da noite" maxLength={120} />
        </label>
        <label className="field adm-people">
          <span className="lab">Pessoas</span>
          <input className="input" type="number" min={1} max={1000} value={people} onChange={event => setPeople(event.target.value)} />
        </label>
        <label className="field adm-until">
          <span className="lab">Vale até</span>
          <input className="input" type="date" value={until} min={new Date().toISOString().slice(0, 10)} onChange={event => setUntil(event.target.value)} required />
        </label>
        <button className="btn primary" type="submit" disabled={busy}>
          <Icon name="plus" />
          {busy ? 'Criando…' : 'Criar código'}
        </button>
      </form>
      {created && (
        <div className="adm-created" role="status" aria-label="Código criado">
          <Icon name="check" />
          <span>
            Código criado{created.madeFor ? ` para ${created.madeFor}` : ''}: <code>{grouped(created.code)}</code>
            <small>
              {' '}
              · {created.maxUses === 1 ? '1 pessoa' : `${created.maxUses} pessoas`}, vale até {utcDay(created.validUntil)}
            </small>
          </span>
          <button className="btn" type="button" onClick={() => void copy(created.code)}>
            Copiar
          </button>
          <button className="ibtn" type="button" aria-label="Fechar o aviso" onClick={() => setCreated(null)}>
            <Icon name="x" />
          </button>
        </div>
      )}
      {error !== null && <Problem error={error} />}
      {codes === null ? (
        error === null && <p className="faint">Carregando os códigos…</p>
      ) : (
        <>
          <div className="seg adm-filter" role="group" aria-label="Situação">
            {FILTERS.map(([status, name]) => (
              <button key={status} aria-pressed={filter === status} onClick={() => setFilter(status)}>
                {name} <b>{count(status)}</b>
              </button>
            ))}
          </div>
          {shown.length ? (
            <div className="adm-table-wrap">
              <table className="adm-table adm-codes">
                <thead>
                  <tr>
                    <th scope="col">Código</th>
                    <th scope="col">Para quem</th>
                    <th scope="col">Usos</th>
                    <th scope="col">Vale até</th>
                    <th scope="col">Situação</th>
                    <th scope="col">Quem usou</th>
                    <th scope="col">
                      <span className="sr-only">Ação</span>
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {shown.map(code => {
                    const [label, tone] = CODE_STATUS[code.status]
                    return (
                      <tr key={code.id}>
                        <td data-label="Código">
                          <code>{grouped(code.code)}</code>
                        </td>
                        <td data-label="Para quem">{code.madeFor || <span className="faint">sem nome</span>}</td>
                        <td data-label="Usos" className="num">{`${code.uses} de ${code.maxUses}`}</td>
                        <td data-label="Vale até" className="num">
                          {utcDay(code.validUntil)}
                        </td>
                        <td data-label="Situação">
                          <span className={`adm-pill ${tone}`}>{label}</span>
                        </td>
                        <td data-label="Quem usou" title={code.accounts.map(account => `${account.name} · ${account.email}`).join('\n') || undefined}>
                          {whoUsed(code) || <span className="faint">ninguém ainda</span>}
                        </td>
                        <td className="adm-act">
                          {code.status === 'active' && (
                            <button className="btn danger" aria-label={`Cancelar o código ${grouped(code.code)}`} onClick={() => cancel(code)}>
                              Cancelar
                            </button>
                          )}
                        </td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          ) : (
            <p className="adm-empty">{codes.length ? 'Nenhum código nesta situação.' : 'Nenhum código ainda. Crie o primeiro acima e mande para a pessoa.'}</p>
          )}
        </>
      )}
    </>
  )
}

function AccountsTab({ selfId }: { selfId: string }) {
  const ui = useUiStore()
  const [accounts, setAccounts] = useState<AdminAccount[] | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    adminAccounts()
      .then(setAccounts)
      .catch(setError)
  }, [])

  const revoke = (account: AdminAccount) =>
    ui.open({
      kind: 'confirm',
      title: 'Retirar o acesso desta conta?',
      text: `${account.name || account.email} para de usar a estrutura do app agora. O que está na conta será apagado em 30 dias; até lá, a pessoa pode levar tudo para fora.`,
      ok: 'Retirar o acesso',
      danger: true,
      onConfirm: async () => {
        try {
          const { deleteAt } = await blocking('Retirando o acesso…', () => adminRevoke(account.id))
          setAccounts(list => (list ?? []).map(item => (item.id === account.id ? { ...item, status: 'revoked', appEnabled: false, deleteAt } : item)))
        } catch (failure) {
          setError(failure)
        }
      },
    })

  return (
    <>
      {error !== null && <Problem error={error} />}
      {accounts === null ? (
        error === null && <p className="faint">Carregando as contas…</p>
      ) : accounts.length ? (
        <div className="adm-table-wrap">
          <table className="adm-table adm-accounts">
            <thead>
              <tr>
                <th scope="col">Conta</th>
                <th scope="col">Situação</th>
                <th scope="col">Código</th>
                <th scope="col">Espaço</th>
                <th scope="col">Trabalhos</th>
                <th scope="col">IA</th>
                <th scope="col">Visto</th>
                <th scope="col">
                  <span className="sr-only">Ação</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {accounts.map(account => {
                const [label, tone] = ACCOUNT_STATUS[account.status]
                return (
                  <tr key={account.id}>
                    <td data-label="Conta">
                      <b>{account.name || account.email}</b>
                      <small className="faint">{account.email}</small>
                    </td>
                    <td data-label="Situação">
                      <span className={`adm-pill ${tone}`}>{label}</span>
                      {account.status === 'revoked' && <small className="faint">apaga em {localDay(account.deleteAt)}</small>}
                      {account.status === 'enabled' && !account.appEnabled && <small className="faint">estrutura desligada</small>}
                    </td>
                    <td data-label="Código">{account.code ? <code>{grouped(account.code)}</code> : <span className="faint">nenhum</span>}</td>
                    <td data-label="Espaço" className="num">{`${formatBytes(account.space.notes + account.space.media)} de ${formatBytes(account.space.limit)}`}</td>
                    <td data-label="Trabalhos">
                      {account.jobs && account.jobs.running + account.jobs.queued > 0 ? `${account.jobs.running} rodando, ${account.jobs.queued} na fila` : <span className="faint">nenhum</span>}
                      {account.jobs && account.jobs.done + account.jobs.failed > 0 && <small className="faint">{`${count(account.jobs.done)} prontos e ${count(account.jobs.failed)} com falha em 30 dias`}</small>}
                    </td>
                    <td data-label="IA" className="num">
                      {account.ai?.calls ? `${count(account.ai.calls)} ${account.ai.calls === 1 ? 'chamada' : 'chamadas'}` : <span className="faint">nenhum</span>}
                      {Boolean(account.ai?.calls) && (
                        <>
                          <small className="faint">{`${count(account.ai!.inputTokens)} tokens de entrada e ${count(account.ai!.outputTokens)} de saída em 30 dias`}</small>
                          {((account.ai!.cachedInputTokens && account.ai!.inputTokens > 0) || (typeof account.ai!.costUsd === 'number' && account.ai!.costUsd > 0)) && (
                            <small className="faint">
                              {[
                                account.ai!.cachedInputTokens && account.ai!.inputTokens > 0 ? `${formatPct(account.ai!.cachedInputTokens / account.ai!.inputTokens)} em cache` : null,
                                typeof account.ai!.costUsd === 'number' && account.ai!.costUsd > 0 ? formatUsd(account.ai!.costUsd) : null,
                              ]
                                .filter(Boolean)
                                .join(' · ')}
                            </small>
                          )}
                        </>
                      )}
                    </td>
                    <td data-label="Visto">{agoText(account.seenAt)}</td>
                    <td className="adm-act">
                      {account.status !== 'revoked' && account.id !== selfId && (
                        <button className="btn danger" aria-label={`Retirar o acesso de ${account.name || account.email}`} onClick={() => revoke(account)}>
                          Retirar acesso
                        </button>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      ) : (
        <p className="adm-empty">Nenhuma conta ainda.</p>
      )}
    </>
  )
}

/**
 * "IA do app" (spec 006): the AI screen of Configurações, for everyone with the structure: the providers with a key on the server and
 * the model of each use (the Recomendações set them all at once). No key here: each provider's key is the server's, from its env.
 */
function AppAiTab() {
  const [state, setState] = useState<{ config: AiConfig; available: string[]; recommendedFallbacks: Record<string, RecommendedFallback[]> } | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [saved, setSaved] = useState<string | null>(null)
  const [refreshing, setRefreshing] = useState(false)
  useEffect(() => {
    adminAi()
      .then(answer =>
        setState({
          config: toAppConfig(answer.uses, answer.providers),
          available: answer.providers,
          recommendedFallbacks: answer.recommendedFallbacks ?? {},
        }),
      )
      .catch(failure => setError(apiMessage(failure)))
  }, [])
  if (error) return <p className="acc-error" role="alert">{error}</p>
  if (!state) return <p className="muted">Lendo a IA do app…</p>
  const save = (next: AiConfig) => {
    const config = { ...next, providers: next.providers.map(provider => ({ ...provider, key: APP_KEY })) }
    setState(current => (current ? { ...current, config } : current))
    setSaved(null)
    adminSetAi(fromAppConfig(config))
      .then(() => {
        followAdminChoice(fromAppConfig(config))
        setSaved('Salvo: vale para todos que usam a estrutura do app em até 1 minuto.')
      })
      .catch(failure => setError(apiMessage(failure)))
  }
  const refreshCatalog = async () => {
    setRefreshing(true)
    setSaved(null)
    try {
      await adminRefreshCatalog()
      setSaved('Catálogo de modelos e preços atualizado no servidor.')
    } catch (failure) {
      setError(apiMessage(failure))
    } finally {
      setRefreshing(false)
    }
  }
  return (
    <div className="adm-ai">
      <div className="adm-ai-bar">
        <p className="muted">
          Vale para todos que usam a estrutura do app: eles não escolhem modelo nem veem a parte de IA. As chaves ficam no servidor{' '}
          {state.available.length ? `(com chave: ${state.available.join(', ')})` : '(nenhum provedor com chave no servidor)'}.
        </p>
        <button type="button" className="btn adm-nowrap" disabled={refreshing} onClick={() => void refreshCatalog()}>
          {refreshing ? 'Atualizando catálogo…' : 'Atualizar catálogo'}
        </button>
      </div>
      {saved && (
        <p className="muted" role="status">
          {saved}
        </p>
      )}
      {/* the AI screen's look lives under .ias, as in Configurações */}
      <div className="ias adm-ias">
        <AiConfigSource.Provider value={{ config: state.config, save, available: state.available, recommendedFallbacks: state.recommendedFallbacks }}>
          <AiSettings />
        </AiConfigSource.Provider>
      </div>
    </div>
  )
}

const METRIC_WINDOWS: ['24h' | '7d' | '30d', string][] = [
  ['24h', '24 horas'],
  ['7d', '7 dias'],
  ['30d', '30 dias'],
]

type MetricsView = 'kind' | 'stage' | 'model'
const METRIC_VIEWS: [MetricsView, string][] = [
  ['kind', 'Por tipo'],
  ['stage', 'Por etapa'],
  ['model', 'Por modelo'],
]

function MetricsTab() {
  const [windowRange, setWindowRange] = useState<'24h' | '7d' | '30d'>('7d')
  const [kind, setKind] = useState('')
  const [model, setModel] = useState('')
  const [onlyFallback, setOnlyFallback] = useState(false)
  const [onlyDegraded, setOnlyDegraded] = useState(false)
  const [view, setView] = useState<MetricsView>('kind')
  const [data, setData] = useState<AdminMetricsResponse | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<unknown>(null)
  const [expandedJobId, setExpandedJobId] = useState<string | null>(null)
  const [jobSteps, setJobSteps] = useState<Record<string, AdminJobMetricStep[]>>({})
  const [jobLoading, setJobLoading] = useState<string | null>(null)
  const [jobError, setJobError] = useState<Record<string, string>>({})

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const response = await adminMetrics({
        window: windowRange,
        kind: kind || undefined,
        model: model || undefined,
        onlyFallback: onlyFallback || undefined,
        onlyDegraded: onlyDegraded || undefined,
        limit: 50,
      })
      setData(response)
      setError(null)
    } catch (failure) {
      setError(failure)
    } finally {
      setLoading(false)
    }
  }, [windowRange, kind, model, onlyFallback, onlyDegraded])

  useEffect(() => {
    setExpandedJobId(null)
    setJobSteps({})
    setJobError({})
    void load()
  }, [load])

  const toggleJob = async (jobId: string) => {
    if (expandedJobId === jobId) {
      setExpandedJobId(null)
      return
    }
    setExpandedJobId(jobId)
    if (jobSteps[jobId]) return
    setJobLoading(jobId)
    try {
      const detail = await adminJobMetrics(jobId)
      setJobSteps(current => ({ ...current, [jobId]: detail.steps }))
      setJobError(current => {
        const next = { ...current }
        delete next[jobId]
        return next
      })
    } catch (failure) {
      setJobError(current => ({ ...current, [jobId]: apiMessage(failure) }))
    } finally {
      setJobLoading(current => (current === jobId ? null : current))
    }
  }

  const kindOptions = Array.from(new Set([...(data?.byKind.map(row => row.jobKind) ?? []), ...(kind ? [kind] : [])])).sort()
  const modelOptions = Array.from(new Set([...(data?.byModel.map(row => row.model) ?? []), ...(model ? [model] : [])])).sort()
  const summary = data?.summary

  return (
    <div className="adm-metrics" aria-busy={loading}>
      <div className="adm-metrics-bar" role="region" aria-label="Filtros de desempenho">
        <div className="seg adm-filter" role="group" aria-label="Período">
          {METRIC_WINDOWS.map(([value, label]) => (
            <button key={value} type="button" aria-pressed={windowRange === value} onClick={() => setWindowRange(value)}>
              {label}
            </button>
          ))}
        </div>
        <label className="adm-metrics-select">
          <span className="sr-only">Filtrar por tipo de trabalho</span>
          <select className="input" aria-label="Tipo de trabalho" value={kind} onChange={event => setKind(event.target.value)}>
            <option value="">Todos os tipos</option>
            {kindOptions.map(item => (
              <option key={item} value={item}>
                {kindLabel(item)}
              </option>
            ))}
          </select>
        </label>
        <label className="adm-metrics-select">
          <span className="sr-only">Filtrar por modelo</span>
          <select className="input" aria-label="Modelo" value={model} onChange={event => setModel(event.target.value)}>
            <option value="">Todos os modelos</option>
            {modelOptions.map(item => (
              <option key={item} value={item}>
                {item}
              </option>
            ))}
          </select>
        </label>
        <label className="adm-metrics-check">
          <input type="checkbox" checked={onlyFallback} onChange={event => setOnlyFallback(event.target.checked)} />
          <span>Só fallbacks</span>
        </label>
        <label className="adm-metrics-check">
          <input type="checkbox" checked={onlyDegraded} onChange={event => setOnlyDegraded(event.target.checked)} />
          <span>Só degradações/erros</span>
        </label>
        <button type="button" className="btn adm-nowrap" disabled={loading} onClick={() => void load()}>
          {loading ? 'Atualizando…' : 'Atualizar'}
        </button>
      </div>

      {error !== null && <Problem error={error} />}

      {!data && loading ? (
        <div className="adm-metrics-loading" role="status" aria-label="Carregando as métricas de desempenho">
          <div className="adm-kpi-grid" aria-hidden="true">
            {Array.from({ length: 6 }, (_, index) => (
              <div key={index} className="adm-kpi adm-kpi-skel">
                <i className="sk w50" />
                <i className="sk w75" />
                <i className="sk w90" />
              </div>
            ))}
          </div>
          <p className="faint">Carregando as métricas de desempenho…</p>
        </div>
      ) : data && summary ? (
        <div className={`adm-metrics-body${loading ? ' is-loading' : ''}`}>
          <div className="adm-kpi-grid" aria-label="Resumo do período">
            <article className="adm-kpi">
              <span className="adm-kpi-label">Chamadas</span>
              <strong className="adm-kpi-value">{count(summary.totalCalls)}</strong>
              <small className="adm-kpi-sub">
                {`${formatPct(summary.successRate)} sucesso · ${count(summary.totalJobs)} ${summary.totalJobs === 1 ? 'trabalho' : 'trabalhos'}`}
              </small>
            </article>
            <article className="adm-kpi">
              <span className="adm-kpi-label">Duração média</span>
              <strong className="adm-kpi-value">{formatMs(summary.avgDurationMs)}</strong>
              <small className="adm-kpi-sub">{`p95 ${formatMs(summary.p95DurationMs)}`}</small>
            </article>
            <article className="adm-kpi">
              <span className="adm-kpi-label">1º texto (TTFT)</span>
              <strong className="adm-kpi-value">{formatMs(summary.avgTtftMs)}</strong>
              <small className="adm-kpi-sub">tempo até o 1º trecho ao vivo</small>
            </article>
            <article className="adm-kpi">
              <span className="adm-kpi-label">Cache de contexto</span>
              <strong className="adm-kpi-value">{formatPct(summary.cacheReuseRate)}</strong>
              <small className="adm-kpi-sub">{`${count(summary.totalCachedInputTokens)} de ${count(summary.totalInputTokens)} entrada`}</small>
            </article>
            <article className={`adm-kpi${summary.failedCount > 0 ? ' is-bad' : summary.fallbackCount > 0 || summary.degradedCount > 0 ? ' is-warn' : ''}`}>
              <span className="adm-kpi-label">Fallbacks e alertas</span>
              <strong className="adm-kpi-value">{count(summary.fallbackCount)}</strong>
              <small className="adm-kpi-sub">
                {`${count(summary.truncationCount)} trunc. · ${count(summary.degradedCount)} degrad. · ${count(summary.failedCount)} falhas`}
              </small>
            </article>
            <article className="adm-kpi">
              <span className="adm-kpi-label">Custo estimado</span>
              <strong className="adm-kpi-value">{formatUsd(summary.totalCostUsd)}</strong>
              <small className="adm-kpi-sub">{`${count(summary.totalInputTokens + summary.totalOutputTokens)} tokens no período`}</small>
            </article>
          </div>

          {summary.totalCalls === 0 ? (
            <p className="adm-empty">Nenhuma chamada de IA registrada no servidor neste período com os filtros atuais.</p>
          ) : (
            <>
              <div className="adm-metrics-section" aria-live="polite">
                <div className="adm-metrics-head">
                  <h2>Comparativo</h2>
                  <div className="seg adm-filter" role="group" aria-label="Agrupamento comparativo">
                    {METRIC_VIEWS.map(([id, label]) => (
                      <button key={id} type="button" aria-pressed={view === id} onClick={() => setView(id)}>
                        {label}
                      </button>
                    ))}
                  </div>
                </div>
                <div className="adm-table-wrap">
                  {view === 'kind' && (
                    <table className="adm-table">
                      <caption className="sr-only">Métricas comparativas por tipo de trabalho</caption>
                      <thead>
                        <tr>
                          <th scope="col">Tipo</th>
                          <th scope="col">Trabalhos</th>
                          <th scope="col">Chamadas</th>
                          <th scope="col">Sucesso</th>
                          <th scope="col">Média / p95</th>
                          <th scope="col">1º texto</th>
                          <th scope="col">Cache</th>
                          <th scope="col">Fallbacks</th>
                          <th scope="col">Custo</th>
                        </tr>
                      </thead>
                      <tbody>
                        {data.byKind.map(row => (
                          <tr key={row.jobKind}>
                            <td data-label="Tipo">
                              <b>{kindLabel(row.jobKind)}</b>
                            </td>
                            <td data-label="Trabalhos" className="num">
                              {count(row.jobs)}
                            </td>
                            <td data-label="Chamadas" className="num">
                              {count(row.calls)}
                            </td>
                            <td data-label="Sucesso" className="num">
                              {formatPct(row.successRate)}
                            </td>
                            <td data-label="Média / p95" className="num">
                              {`${formatMs(row.avgDurationMs)} / ${formatMs(row.p95DurationMs)}`}
                            </td>
                            <td data-label="1º texto" className="num">
                              {formatMs(row.avgTtftMs)}
                            </td>
                            <td data-label="Cache" className="num">
                              {formatPct(row.cacheReuseRate)}
                            </td>
                            <td data-label="Fallbacks" className="num">
                              {count(row.fallbackCount)}
                              {row.degradedCount > 0 && <small className="faint">{`${count(row.degradedCount)} degrad.`}</small>}
                            </td>
                            <td data-label="Custo" className="num">
                              {formatUsd(row.costUsd)}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  )}
                  {view === 'stage' && (
                    <table className="adm-table">
                      <thead>
                        <tr>
                          <th scope="col">Tipo · Etapa</th>
                          <th scope="col">Chamadas</th>
                          <th scope="col">Sucesso</th>
                          <th scope="col">Média / p95</th>
                          <th scope="col">Tentativas</th>
                          <th scope="col">Cache</th>
                          <th scope="col">Fallbacks / trunc.</th>
                          <th scope="col">Custo</th>
                        </tr>
                      </thead>
                      <tbody>
                        {data.byStage.map(row => (
                          <tr key={`${row.jobKind}:${row.stage}`}>
                            <td data-label="Tipo · Etapa">
                              <b>{row.stage}</b>
                              <small className="faint">{kindLabel(row.jobKind)}</small>
                            </td>
                            <td data-label="Chamadas" className="num">
                              {count(row.calls)}
                            </td>
                            <td data-label="Sucesso" className="num">
                              {formatPct(row.successRate)}
                            </td>
                            <td data-label="Média / p95" className="num">
                              {`${formatMs(row.avgDurationMs)} / ${formatMs(row.p95DurationMs)}`}
                            </td>
                            <td data-label="Tentativas" className="num">
                              {row.avgAttempts.toFixed(1).replace('.', ',')}
                            </td>
                            <td data-label="Cache" className="num">
                              {formatPct(row.cacheReuseRate)}
                            </td>
                            <td data-label="Fallbacks / trunc." className="num">
                              {`${count(row.fallbackCount)} / ${count(row.truncationCount)}`}
                            </td>
                            <td data-label="Custo" className="num">
                              {formatUsd(row.costUsd)}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  )}
                  {view === 'model' && (
                    <table className="adm-table">
                      <thead>
                        <tr>
                          <th scope="col">Modelo</th>
                          <th scope="col">Chamadas</th>
                          <th scope="col">Sucesso</th>
                          <th scope="col">Média / p95</th>
                          <th scope="col">1º texto</th>
                          <th scope="col">Cache</th>
                          <th scope="col">Como reserva</th>
                          <th scope="col">Custo</th>
                        </tr>
                      </thead>
                      <tbody>
                        {data.byModel.map(row => (
                          <tr key={`${row.provider}:${row.model}`}>
                            <td data-label="Modelo">
                              <b>{row.model}</b>
                              <small className="faint">{row.provider}</small>
                            </td>
                            <td data-label="Chamadas" className="num">
                              {count(row.calls)}
                            </td>
                            <td data-label="Sucesso" className="num">
                              {formatPct(row.successRate)}
                            </td>
                            <td data-label="Média / p95" className="num">
                              {`${formatMs(row.avgDurationMs)} / ${formatMs(row.p95DurationMs)}`}
                            </td>
                            <td data-label="1º texto" className="num">
                              {formatMs(row.avgTtftMs)}
                            </td>
                            <td data-label="Cache" className="num">
                              {formatPct(row.cacheReuseRate)}
                            </td>
                            <td data-label="Como reserva" className="num">
                              {count(row.fallbackCount)}
                            </td>
                            <td data-label="Custo" className="num">
                              {formatUsd(row.costUsd)}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  )}
                </div>
              </div>

              <div className="adm-metrics-section">
                <div className="adm-metrics-head">
                  <h2>Trabalhos recentes</h2>
                  <span className="faint small">{`${count(data.recentJobs.length)} exibidos · clique em Detalhes para ver cada etapa`}</span>
                </div>
                <div className="adm-table-wrap">
                  <table className="adm-table adm-jobs-table">
                    <thead>
                      <tr>
                        <th scope="col">Trabalho</th>
                        <th scope="col">Situação</th>
                        <th scope="col">Duração</th>
                        <th scope="col">Modelos</th>
                        <th scope="col">Tokens / cache</th>
                        <th scope="col">Custo</th>
                        <th scope="col">Quando</th>
                        <th scope="col">
                          <span className="sr-only">Detalhes</span>
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      {data.recentJobs.map(job => {
                        const [statusLabel, statusTone] = METRIC_STATUS[job.status]
                        const expanded = expandedJobId === job.jobId
                        const steps = jobSteps[job.jobId]
                        const cacheRate = job.inputTokens > 0 ? job.cachedInputTokens / job.inputTokens : 0
                        return (
                          <Fragment key={job.jobId}>
                            <tr className={expanded ? 'adm-row-expanded' : undefined}>
                              <td data-label="Trabalho">
                                <b>{kindLabel(job.jobKind)}</b>
                                <small className="faint">
                                  {job.userEmail || 'sistema'} · {job.stagesCount} {job.stagesCount === 1 ? 'etapa' : 'etapas'}
                                </small>
                              </td>
                              <td data-label="Situação">
                                <span className={`adm-pill ${statusTone}`}>{statusLabel}</span>
                                {job.usedFallback && <span className="adm-pill warn adm-pill-gap">Reserva</span>}
                                {job.degradedEvents.map(code => (
                                  <span key={code} className="adm-pill adm-pill-gap">
                                    {degradationLabel(code)}
                                  </span>
                                ))}
                              </td>
                              <td data-label="Duração" className="num">
                                {formatMs(job.totalDurationMs)}
                                {job.ttftMs !== null && <small className="faint">{`1º texto ${formatMs(job.ttftMs)}`}</small>}
                              </td>
                              <td data-label="Modelos">
                                <span className="adm-models-list" title={job.models.join(', ') || undefined}>
                                  {job.models.join(', ') || '—'}
                                </span>
                                {job.totalAttempts > job.stagesCount && <small className="faint">{`${count(job.totalAttempts)} tentativas`}</small>}
                              </td>
                              <td data-label="Tokens / cache" className="num">
                                {`${count(job.inputTokens)} / ${count(job.outputTokens)}`}
                                {cacheRate > 0 && <small className="faint">{`${formatPct(cacheRate)} em cache`}</small>}
                              </td>
                              <td data-label="Custo" className="num">
                                {formatUsd(job.costUsd)}
                              </td>
                              <td data-label="Quando">{agoText(job.createdAt)}</td>
                              <td className="adm-act">
                                <button
                                  type="button"
                                  className="btn quiet"
                                  aria-expanded={expanded}
                                  aria-controls={`adm-job-detail-${job.jobId}`}
                                  onClick={() => void toggleJob(job.jobId)}
                                >
                                  {expanded ? 'Ocultar' : 'Detalhes'}
                                </button>
                              </td>
                            </tr>
                            {expanded && (
                              <tr id={`adm-job-detail-${job.jobId}`} className="adm-step-row">
                                <td colSpan={8}>
                                  <div className="adm-step-panel">
                                    {jobLoading === job.jobId ? (
                                      <p className="faint" role="status">
                                        Carregando etapas do trabalho…
                                      </p>
                                    ) : jobError[job.jobId] ? (
                                      <p className="acc-error" role="alert">
                                        {jobError[job.jobId]}
                                      </p>
                                    ) : steps && steps.length > 0 ? (
                                      <ol className="adm-step-list">
                                        {steps.map(step => {
                                          const [stepLabel, stepTone] = METRIC_STATUS[step.status]
                                          return (
                                            <li key={step.id} className="adm-step-item">
                                              <div className="adm-step-main">
                                                <b>{step.stage}</b>
                                                <span className={`adm-pill ${stepTone}`}>{stepLabel}</span>
                                                <code className="adm-step-model">{`${step.provider}/${step.model}`}</code>
                                                {step.isFallback && (
                                                  <span className="adm-pill warn">
                                                    {`Reserva${step.fallbackFromModel ? ` de ${step.fallbackFromModel}` : ''}${step.fallbackReason ? ` (${step.fallbackReason})` : ''}`}
                                                  </span>
                                                )}
                                                {step.finishReason && step.finishReason !== 'stop' && (
                                                  <span className="adm-pill">{`fim: ${step.finishReason}`}</span>
                                                )}
                                                {step.degradationEvents.map(code => (
                                                  <span key={code} className="adm-pill">
                                                    {degradationLabel(code)}
                                                  </span>
                                                ))}
                                              </div>
                                              <div className="adm-step-meta num">
                                                <span>{`Duração: ${formatMs(step.durationMs)}`}</span>
                                                {step.ttftMs !== null && <span>{`1º texto: ${formatMs(step.ttftMs)}`}</span>}
                                                <span>{`Tentativas: ${step.attempts}`}</span>
                                                <span>{`Tokens: ${count(step.inputTokens)} in · ${count(step.outputTokens)} out`}</span>
                                                {step.cachedInputTokens > 0 && <span>{`Cache: ${count(step.cachedInputTokens)}`}</span>}
                                                {step.costUsd !== null && <span>{`${formatUsd(step.costUsd)}${step.costEstimated ? ' (est.)' : ''}`}</span>}
                                              </div>
                                              {step.errorMessage && (
                                                <div className="adm-step-err">{`${step.errorCode ? `[${step.errorCode}] ` : ''}${step.errorMessage}`}</div>
                                              )}
                                            </li>
                                          )
                                        })}
                                      </ol>
                                    ) : (
                                      <p className="faint">Nenhuma etapa detalhada registrada para este trabalho.</p>
                                    )}
                                  </div>
                                </td>
                              </tr>
                            )}
                          </Fragment>
                        )
                      })}
                    </tbody>
                  </table>
                </div>
              </div>
            </>
          )}
        </div>
      ) : null}
    </div>
  )
}

function SettingsTab() {
  const [requireCode, setRequireCode] = useState<boolean | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    adminSettings()
      .then(answer => setRequireCode(answer.requireCode))
      .catch(setError)
  }, [])
  const flip = async () => {
    if (requireCode === null) return
    setBusy(true)
    try {
      setRequireCode((await blocking('Salvando a configuração…', () => adminSetSettings(!requireCode))).requireCode)
      setError(null)
    } catch (failure) {
      setError(failure)
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      {error !== null && <Problem error={error} />}
      {requireCode === null ? (
        error === null && <p className="faint">Carregando…</p>
      ) : (
        <div className="adm-setting">
          <div>
            <b id="require-code">Exigir código para usar a estrutura do app</b>
            <p className="muted">{requireCode ? 'Só liga a estrutura do app quem tiver um código que você criou.' : 'Qualquer conta que entrar pode ligar a estrutura do app, sem código.'}</p>
          </div>
          <button className="adm-switch" role="switch" aria-checked={requireCode} aria-labelledby="require-code" disabled={busy} onClick={() => void flip()}>
            <span aria-hidden="true" />
          </button>
        </div>
      )}
    </>
  )
}

function NotFound() {
  const navigate = useNavigate()
  return (
    <div className="welcome adm-missing">
      <h1>Página não encontrada</h1>
      <p className="muted">Este endereço não existe ou não é para esta conta.</p>
      <button className="btn primary" onClick={() => navigate('/')}>
        Voltar ao app
      </button>
    </div>
  )
}

/**
 * Administração (spec 003, FR-005, FR-058, SC-013; layout 4·A): only the admin account sees it. Códigos to create, follow and cancel,
 * Contas to see and take the access away, and Configuração to turn the code requirement off and on. Any other account, or nobody signed
 * in, sees "Página não encontrada" and nothing of the owner's is asked to the server.
 */
export default function AdminPage() {
  const navigate = useNavigate()
  const me = useServerAccount(state => state.me)
  const status = useServerAccount(state => state.status)
  const [tab, setTab] = useState<Tab>('codes')
  useEffect(() => {
    if (useServerAccount.getState().status === 'unknown')
      void useServerAccount
        .getState()
        .refresh()
        .catch(() => undefined)
  }, [])

  // The tabs as a WAI-ARIA tablist: arrows, Home and End move between them, and the focus follows.
  const onTabKey = (event: KeyboardEvent<HTMLDivElement>) => {
    const at = TABS.findIndex(([id]) => id === tab)
    const to = { ArrowRight: at + 1, ArrowLeft: at - 1, Home: 0, End: TABS.length - 1 }[event.key]
    if (to === undefined) return
    event.preventDefault()
    const [next] = TABS[(to + TABS.length) % TABS.length]
    setTab(next)
    event.currentTarget.querySelector<HTMLButtonElement>(`#adm-tab-${next}`)?.focus()
  }

  if (status === 'unknown')
    return (
      <div className="welcome" role="status">
        <span className="muted">Abrindo…</span>
      </div>
    )
  if (status === 'offline' && !me)
    return (
      <div className="welcome adm-missing">
        <h1>Sem conexão com o servidor</h1>
        <p className="muted">Confira a internet e abra de novo.</p>
      </div>
    )
  if (!me?.user.admin) return <NotFound />

  return (
    <div className="adm-page">
      <div className="adm-inner">
        <header className="adm-head">
          <h1>Administração</h1>
          <button className="btn" onClick={() => navigate('/')}>
            <Icon name="back" />
            Voltar ao app
          </button>
        </header>
        <div className="tabs adm-tabs" role="tablist" aria-label="Partes da Administração" onKeyDown={onTabKey}>
          {TABS.map(([id, name]) => (
            <button
              key={id}
              role="tab"
              id={`adm-tab-${id}`}
              aria-selected={tab === id}
              aria-controls={tab === id ? `adm-panel-${id}` : undefined}
              tabIndex={tab === id ? 0 : -1}
              onClick={() => setTab(id)}
            >
              {name}
            </button>
          ))}
        </div>
        <section className="adm-panel" role="tabpanel" id={`adm-panel-${tab}`} aria-labelledby={`adm-tab-${tab}`}>
          {tab === 'codes' && <CodesTab />}
          {tab === 'accounts' && <AccountsTab selfId={me.user.id} />}
          {tab === 'ai' && <AppAiTab />}
          {tab === 'metrics' && <MetricsTab />}
          {tab === 'settings' && <SettingsTab />}
        </section>
      </div>
    </div>
  )
}
