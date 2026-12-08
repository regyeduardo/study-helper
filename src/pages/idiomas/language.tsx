import { useEffect, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'

import { ReaderShell } from '@/components/layout/ReaderShell'
import { NewTermsDialog } from '@/components/langs/NewTermsDialog'
import { NewTextDialog } from '@/components/langs/NewTextDialog'
import { Icon } from '@/components/ui/Icon'
import {
  type AddTermsResult,
  type Area,
  deleteTerm,
  deleteText,
  failedReason,
  type LanguageDetail,
  langsMessage,
  retryText,
  type StandaloneTerm,
  type TextRow,
} from '@/controllers/langs.controller'
import { langPlace, useLangsPlace } from '@/lib/langs/browser'
import { stageLabel, taxonomyKicker } from '@/lib/langs/stage'
import { paths } from '@/lib/paths'
import { useLangsStore } from '@/stores/langs'
import { useUiStore } from '@/stores/ui'
import '@/styles/langs.css'

/**
 * The page of a language (Spec 013 — Tutor Dinâmico para Fluência e Confiança):
 * - Primary Tutor CTA ("Estudar agora") directing the learner based on daily goal, 2-day cutoff,
 *   light spiral, and unexpected Real Context Challenges (no manual Roadmap node picking).
 * - Honest mastery breakdown (Dominados [Escrita + Fala] · Parciais · Em aquisição · Precisa reforço)
 *   + discreet link to Configurações › Idiomas for daily goal & read-only A1–C2 Roadmap.
 * - Direct text cards (with Tutor active inside) + "+ Termo ou tópico" (words, expressions AND grammar topics).
 */

export const AREAS: [Area, string][] = [
  ['lexico', 'Léxico'],
  ['gramatica', 'Gramática'],
  ['semantica', 'Sentidos'],
  ['fonologia', 'Pronúncia'],
  ['ortografia', 'Escrita'],
  ['registro', 'Registro'],
  ['pragmatica', 'Uso e discurso'],
]

function TutorHero({ code, detail }: { code: string; detail: LanguageDetail }) {
  const navigate = useNavigate()
  const ui = useUiStore()
  const hasContent = detail.texts.some(t => t.status === 'ready') || (detail.standalone?.length ?? 0) > 0 || detail.items > 0

  const tutorDue = detail.tutorDue ?? detail.due
  const criticalDue = detail.criticalDue ?? 0
  const goalMin = detail.dailyGoalMinutes ?? 15
  const hasHonestStats = (detail.mastered ?? 0) + (detail.partial ?? 0) + (detail.acquiring ?? 0) + (detail.regressed ?? 0) > 0

  return (
    <section className="lg-tutor-hero" aria-label="Tutor proativo de fluência">
      <div className="lg-tutor-hero-main">
        <div className="lg-tutor-hero-head">
          <span className="lg-tutor-badge">Tutor Proativo</span>
          <span className="lg-cefr-pill">Nível: {detail.estimatedCefr || 'A1'}</span>
          {criticalDue > 0 && <span className="lg-due-pill">{criticalDue} em prioridade crítica</span>}
          <span className="faint">Meta diária: {goalMin} min</span>
        </div>
        <h3>
          {!hasContent
            ? 'Comece agora pelo currículo A1–C2 guiado pelo Tutor'
            : tutorDue > 0
              ? `${tutorDue} ${tutorDue === 1 ? 'estrutura pronta' : 'estruturas prontas'} para praticar agora`
              : 'Sessão guiada disponível para avançar no Roadmap A1–C2'}
        </h3>
        <p className="lg-tutor-hero-desc">
          {!hasContent
            ? 'Mesmo sem enviar textos, o Tutor ensina cada conceito antes de cobrar e conduz você pelos 4 pilares de fluência (Ensino + Callan, Ouvido Real, Conversa Viva e Imersão).'
            : 'Ensina antes de cobrar, treina reflexo falado e auditivo sem múltipla escolha e prioriza os textos e tópicos que você adicionar.'}
        </p>

        {hasHonestStats && (
          <div className="lg-mastery-strip" aria-label="Domínio real das estruturas">
            <span className="lg-m-chip mastered">
              <b>{detail.mastered ?? 0}</b> dominados (Escrita + Fala)
            </span>
            <span className="lg-m-chip partial">
              <b>{detail.partial ?? 0}</b> parciais
            </span>
            <span className="lg-m-chip acquiring">
              <b>{detail.acquiring ?? 0}</b> em aquisição
            </span>
            {(detail.regressed ?? 0) > 0 && (
              <span className="lg-m-chip regressed">
                <b>{detail.regressed}</b> precisam reforço
              </span>
            )}
          </div>
        )}
      </div>

      <div className="lg-tutor-hero-actions">
        <button className="btn primary lg-tutor-cta" onClick={() => navigate(paths.languageTutor(code))}>
          <Icon name="play" />
          Estudar agora
        </button>
        <button type="button" className="btn quiet lg-roadmap-link" onClick={() => ui.open({ kind: 'settings', tab: 'languages' })}>
          Meta e Roadmap A1–C2
        </button>
      </div>
    </section>
  )
}

function StagesStrip({ code, detail }: { code: string; detail: LanguageDetail }) {
  const navigate = useNavigate()
  const stages = detail.stages?.filter(s => s.total > 0) ?? []
  if (!stages.length) return null
  return (
    <section className="blk lg-stages" aria-labelledby="lg-stages-h">
      <div className="lg-sec-head">
        <h3 className="blk-h" id="lg-stages-h">
          Etapas de estudo <span>1 a 3 · entram na revisão</span>
        </h3>
        {detail.due > 0 && (
          <button className="btn quiet lg-quick-review" onClick={() => navigate(paths.languageReview(code))}>
            <Icon name="play" />
            Revisar cards ({detail.due})
          </button>
        )}
      </div>
      <div className="lg-stage-grid">
        {stages.map(s => {
          const pct = s.total > 0 ? Math.round((s.seen * 100) / s.total) : 0
          return (
            <Link key={s.slug} to={`${paths.languageReview(code)}?stage=${s.slug}`} className="lg-stage-card">
              <div className="lg-stage-card-top">
                <b>{s.label}</b>
                {s.due > 0 ? <span className="lg-due-pill">{s.due} para revisar</span> : <span className="lg-ok-pill">Em dia</span>}
              </div>
              <div className="lg-stage-card-meta">
                <span>
                  {s.seen} de {s.total} vistos ({pct}%)
                </span>
                <span>{s.fixed} fixados</span>
              </div>
              <span className="lg-bar" aria-hidden="true">
                <i className="fixed" style={{ flexGrow: s.fixed }} />
                <i className="learning" style={{ flexGrow: Math.max(0, s.seen - s.fixed) }} />
                <i className="unseen" style={{ flexGrow: Math.max(0, s.total - s.seen) }} />
              </span>
            </Link>
          )
        })}
      </div>
    </section>
  )
}

function Base({ code, detail }: { code: string; detail: LanguageDetail }) {
  const navigate = useNavigate()
  const rows = AREAS.map(([area, name]) => ({ area, name, ...(detail.areas[area] ?? { total: 0, seen: 0, fixed: 0 }) })).filter(row => row.total > 0)
  if (!rows.length) return null
  return (
    <section className="blk lg-base" aria-labelledby="lg-base-h">
      <h3 className="blk-h" id="lg-base-h">
        O que você já sabe
      </h3>
      <div className="lg-legend" aria-hidden="true">
        <span className="fixed">Fixado</span>
        <span className="learning">Aprendendo</span>
        <span className="unseen">Não visto</span>
      </div>
      <table className="lg-areas">
        <thead>
          <tr>
            <th scope="col">Área</th>
            <th scope="col">Fixado</th>
            <th scope="col">Aprendendo</th>
            <th scope="col">Não visto</th>
          </tr>
        </thead>
        <tbody>
          {rows.map(row => {
            const learning = row.seen - row.fixed
            const unseen = row.total - row.seen
            return (
              <tr key={row.area} className="lg-area-row" onClick={event => (event.target as HTMLElement).closest('a') || navigate(paths.languageArea(code, row.area))}>
                <th scope="row">
                  <Link to={paths.languageArea(code, row.area)} title={`Estudar ${row.name} com todos os textos`}>
                    {row.name}
                    <Icon name="fwd" />
                  </Link>
                  <span className="lg-bar" aria-hidden="true">
                    <i className="fixed" style={{ flexGrow: row.fixed }} />
                    <i className="learning" style={{ flexGrow: learning }} />
                    <i className="unseen" style={{ flexGrow: unseen }} />
                  </span>
                </th>
                <td>{row.fixed}</td>
                <td>{learning}</td>
                <td>{unseen}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </section>
  )
}

function StandaloneSection({ code, terms, onAdd, onChanged }: { code: string; terms: StandaloneTerm[]; onAdd: () => void; onChanged: () => void }) {
  const navigate = useNavigate()
  const ui = useUiStore()
  const remove = (term: StandaloneTerm) =>
    ui.open({
      kind: 'confirm',
      title: 'Remover da lista de termos e tópicos?',
      text: `“${term.term}” sai da sua lista. O histórico de revisões e o catálogo compartilhado são preservados.`,
      ok: 'Remover',
      danger: true,
      onConfirm: async () => {
        try {
          await deleteTerm(code, term.id)
          onChanged()
        } catch (error) {
          ui.toast(langsMessage(error))
        }
      },
    })

  return (
    <section className="blk lg-terms-sec" aria-labelledby="lg-terms-h">
      <div className="lg-sec-head">
        <h3 className="blk-h" id="lg-terms-h">
          Termos e tópicos específicos <span>{terms.length}</span>
        </h3>
        <div className="lg-sec-actions">
          {terms.length > 0 && (
            <button className="btn" onClick={() => navigate(paths.languageTerms(code))}>
              <Icon name="play" />
              Estudar avulsos
            </button>
          )}
          <button className="btn quiet" onClick={onAdd}>
            <Icon name="plus" />
            Adicionar
          </button>
        </div>
      </div>
      {terms.length > 0 ? (
        <ul className="lg-terms-list">
          {terms.map(term => (
            <li key={term.id} className="lg-term-row">
              <div className="lg-term-main">
                <span className="lg-term-title">
                  <b lang={code}>{term.term}</b>
                  <span className={`lg-stage-tag s${term.stage}`}>
                    {term.axis || term.subcategory ? taxonomyKicker(term.axis, term.subcategory) : stageLabel(term.stage)}
                  </span>
                </span>
                <span className="lg-text-sub">
                  {term.meaning}
                  {term.due ? ' · revisão pendente' : term.known ? ' · em dia' : ''}
                </span>
              </div>
              <button className="ibtn" aria-label={`Remover “${term.term}”`} title="Remover da lista" onClick={() => remove(term)}>
                <Icon name="trash" />
              </button>
            </li>
          ))}
        </ul>
      ) : (
        <p className="lg-terms-empty">
          Estude palavras, phrasal verbs, expressões ou tópicos de gramática (ex.: “Present Perfect vs Past Simple”) sem precisar colar um texto inteiro.
        </p>
      )}
    </section>
  )
}

function TextLine({ code, text, onChanged }: { code: string; text: TextRow; onChanged: () => void }) {
  const navigate = useNavigate()
  const ui = useUiStore()
  const [busy, setBusy] = useState(false)
  const retry = async () => {
    setBusy(true)
    try {
      await retryText(code, text.id)
      onChanged()
    } catch (error) {
      ui.toast(langsMessage(error))
    } finally {
      setBusy(false)
    }
  }
  const remove = () =>
    ui.open({
      kind: 'confirm',
      title: 'Apagar o texto?',
      text: `“${text.title}” sai da lista. O que você já aprendeu com ele continua na sua base.`,
      ok: 'Apagar',
      danger: true,
      onConfirm: async () => {
        try {
          await deleteText(code, text.id)
          onChanged()
        } catch (error) {
          ui.toast(langsMessage(error))
        }
      },
    })
  return (
    <li className={`lg-text ${text.status}`}>
      <div className="lg-text-main">
        <b>{text.title}</b>
        {text.status === 'generating' && (
          <span className="lg-text-sub" role="status">
            <span className="spin" aria-hidden="true" />
            <span className="lg-gen">
              {generationLines(text.generation, Date.now()).map(line => (
                <span key={line}>{line}</span>
              ))}
            </span>
          </span>
        )}
        {text.status === 'failed' && <span className="lg-text-sub bad">Não deu para gerar: {failedReason(text.error)}</span>}
        {text.status === 'ready' && (
          <span className="lg-text-sub">
            você já sabe {text.known}%{text.progress === 'done' ? ' · terminado' : ''}
          </span>
        )}
      </div>
      <div className="lg-text-act">
        {text.status === 'ready' && (
          <button className={`btn ${text.progress === 'done' ? '' : 'primary'}`} onClick={() => navigate(paths.study(code, text.id))}>
            <Icon name="play" />
            {text.progress === 'continue' ? 'Continuar' : text.progress === 'done' ? 'Estudar de novo' : 'Começar'}
          </button>
        )}
        {text.status === 'failed' && text.error === 'ai_not_configured' && langPlace() !== 'app' && (
          <button className="btn primary" onClick={() => ui.open({ kind: 'settings', tab: 'ai' })}>
            Escolher o modelo
          </button>
        )}
        {text.status === 'failed' && (
          <button className="btn" disabled={busy} onClick={() => void retry()}>
            <Icon name="sync" />
            {busy ? 'Pedindo…' : 'Tentar de novo'}
          </button>
        )}
        {text.status !== 'generating' && (
          <button className="ibtn" aria-label={`Apagar “${text.title}”`} title="Apagar o texto" onClick={remove}>
            <Icon name="trash" />
          </button>
        )}
      </div>
    </li>
  )
}

export default function LanguagePage() {
  const { code = '' } = useParams()
  const navigate = useNavigate()
  const ui = useUiStore()
  const { place, ready } = useLangsPlace()
  const { details, error, open, follow } = useLangsStore()
  const detail = details[code]
  const [writing, setWriting] = useState(false)
  const [addingTerms, setAddingTerms] = useState(false)

  useEffect(() => {
    if (!ready) return
    void open(code)
    return follow(code)
  }, [code, ready, place])

  const handleTermsAdded = (res: AddTermsResult) => {
    setAddingTerms(false)
    const parts: string[] = []
    if (res.reused > 0) parts.push(`${res.reused} ${res.reused === 1 ? 'reaproveitado do catálogo' : 'reaproveitados do catálogo'}`)
    if (res.generated > 0) parts.push(`${res.generated} ${res.generated === 1 ? 'gerado' : 'gerados'}`)
    ui.toast(parts.length ? `Adicionados: ${parts.join(', ')}.` : 'Itens adicionados.')
    void open(code)
  }

  return (
    <ReaderShell>
      <div className="libwrap">
        <div className="libhead">
          <Link className="ibtn" to={paths.languages} aria-label="Voltar a Idiomas" title="Idiomas">
            <Icon name="back" />
          </Link>
          <h2>{detail?.name ?? 'Idioma'}</h2>
          {detail && (
            <div className="lg-head-actions">
              <button className="btn" onClick={() => setAddingTerms(true)}>
                <Icon name="plus" />
                Termo ou tópico
              </button>
              <button className="btn primary" onClick={() => setWriting(true)}>
                <Icon name="plus" />
                Novo texto
              </button>
            </div>
          )}
        </div>
        {!detail ? (
          error ? (
            <p className="lg-error" role="alert">
              {error === 'not_found'
                ? 'Este idioma não está na sua lista.'
                : error === 'app_disabled'
                  ? 'Os idiomas usam a estrutura do app. Ligue em Configurações › Outros.'
                  : 'Não deu para abrir agora. Tente de novo.'}
            </p>
          ) : (
            <p className="faint">Abrindo…</p>
          )
        ) : (
          <div className="libbody lg-page">
            <TutorHero code={code} detail={detail} />

            <StagesStrip code={code} detail={detail} />

            <section className="blk" aria-labelledby="lg-texts-h">
              <h3 className="blk-h" id="lg-texts-h">
                Textos <span>{detail.texts.length}</span>
              </h3>
              {detail.texts.length ? (
                <ul className="lg-texts">
                  {[...detail.texts].reverse().map(text => (
                    <TextLine key={text.id} code={code} text={text} onChanged={() => void open(code)} />
                  ))}
                </ul>
              ) : (
                <div className="lg-empty small">
                  <p>Mande um texto que você quer entender: uma música, um artigo, um diálogo. Ele já calibra seu nível automaticamente e cria o estudo em 5 etapas (Fundação, Vocabulário, Gramática, Expressões e Contexto).</p>
                  <button className="btn primary" onClick={() => setWriting(true)}>
                    <Icon name="plus" />
                    Novo texto
                  </button>
                </div>
              )}
            </section>

            <StandaloneSection code={code} terms={detail.standalone ?? []} onAdd={() => setAddingTerms(true)} onChanged={() => void open(code)} />

            <Base code={code} detail={detail} />
          </div>
        )}
      </div>
      {writing && detail && (
        <NewTextDialog
          code={code}
          languageName={detail.name}
          onClose={() => setWriting(false)}
          onSent={() => {
            setWriting(false)
            void open(code)
          }}
        />
      )}
      {addingTerms && detail && <NewTermsDialog code={code} languageName={detail.name} onClose={() => setAddingTerms(false)} onAdded={handleTermsAdded} />}
    </ReaderShell>
  )
}

const clock = (iso: string) => new Date(iso).toLocaleTimeString('pt-BR', { hour: '2-digit', minute: '2-digit' })

function ago(ms: number): string {
  const seconds = Math.max(0, Math.round(ms / 1000))
  if (seconds < 60) return `${seconds} s`
  const minutes = Math.round(seconds / 60)
  return `${minutes} min`
}

/** Constitution IV: what is happening, how far it is, around when it ends and that it did not stall (or that it is taking long). */
export function generationLines(generation: TextRow['generation'], now: number): string[] {
  if (!generation) return ['Na fila: começa quando o texto anterior terminar.']
  const { done, total, startedAt, lastAt, endsAt } = generation
  const since = now - Date.parse(lastAt ?? startedAt)
  const head = `Gerando os cards: ${done} de ${total} ${total === 1 ? 'parte pronta' : 'partes prontas'}`
  const lines = [endsAt ? `${head} · termina por volta de ${clock(endsAt)}` : `${head} · começou às ${clock(startedAt)}`]
  if (since > 8 * 60_000) lines.push(`A IA está demorando nesta parte (há ${ago(since)}); o app continua tentando.`)
  else lines.push(lastAt ? `Andando: a última parte saiu há ${ago(since)}.` : `Andando: a primeira parte está sendo feita há ${ago(since)}.`)
  return lines
}
