import type { Item } from '@/controllers/langs.controller'
import { Player } from '@/components/langs/cards/ListenCard'
import { Icon } from '@/components/ui/Icon'
import { taxonomyKicker } from '@/lib/langs/stage'

interface Props {
  item: Item
  /** The labels of the items the base has, to say what this one uses. */
  labels: Record<string, string>
  facets: { id: string; area: string; name: string }[]
  locale: string
  language: string
  /** Optional compact mode when embedded inside Stage 0 Fundação or RealContext remediation. */
  compact?: boolean
  headingLevel?: 'h1' | 'h2' | 'h3'
  fastAudio?: boolean
  repeatTwice?: boolean
}

function splitExample(raw: string): { target: string; pt?: string } {
  const eq = raw.indexOf(' = ')
  if (eq > 0) return { target: raw.slice(0, eq).trim(), pt: raw.slice(eq + 3).trim() }
  return { target: raw.trim() }
}

/**
 * Rich LearnCard (Spec 013 / FR-004):
 * Displays 2-level taxonomy (never generic "Léxico"), class-specific mold
 * (verb paradigm, +/−/? tense matrix, SCOBA "Quando usar X vs Y", regency, morphology, PT-BR trap),
 * translated examples, and collapsible detailed facets.
 */
export function LearnCard({ item, labels, facets, locale, language, compact = false, headingLevel, fastAudio = false, repeatTwice = false }: Props) {
  const aspects = facets.filter(facet => item.facets?.[facet.id])
  const uses = (item.needs ?? []).map(id => labels[id]).filter(Boolean)
  const mold = item.mold
  const badge = taxonomyKicker(item.axis, item.subcategory ?? mold?.subcategory)
  const hasParadigm =
    item.axis === 'verbo' &&
    Boolean(mold?.paradigm && (mold.paradigm.base || mold.paradigm.past || mold.paradigm.participle || mold.paradigm.ing || mold.paradigm.thirdPerson))
  const hasMatrix = Boolean(mold?.matrix && (mold.matrix.affirmative || mold.matrix.negative || mold.matrix.question))
  const hasDecision = Boolean(mold?.decisionMap && (mold.decisionMap.useWhen || (mold.decisionMap.contrastWith?.length ?? 0) > 0))
  const level = headingLevel ?? (compact ? 'h2' : 'h1')

  return (
    <div className={`lg-card-body lg-learn ${compact ? 'compact' : ''}`}>
      <div className="lg-mold-head">
        <span className="lg-taxonomy-badge">{badge}</span>
        {mold?.registerLevel && <span className="lg-register-badge">{mold.registerLevel}</span>}
      </div>

      {level === 'h1' ? (
        <h1 className="lg-q" tabIndex={-1} lang={language}>
          {item.label}
        </h1>
      ) : level === 'h2' ? (
        <h2 className="lg-learn-subhead" lang={language}>
          {item.label}
        </h2>
      ) : (
        <h3 className="lg-learn-subhead" lang={language}>
          {item.label}
        </h3>
      )}

      <Player texts={[item.say || item.label]} locale={locale} autoPlay={false} fast={fastAudio} repeatTwice={repeatTwice} />
      <p className="lg-meaning">{item.meaning}</p>

      {mold?.ruleShort && (
        <p className="lg-rule-short">
          <b>Regra prática:</b> {mold.ruleShort}
        </p>
      )}

      {item.word && item.pattern && <p className="faint">{`Sentido de “${item.word}” · padrão: ${item.pattern}`}</p>}
      {item.core && <p className="lg-core">{`Sentido central de “${item.word || item.label}”: ${item.core}`}</p>}
      {uses.length > 0 && <p className="faint">{`Pré-requisitos: ${uses.join(', ')}`}</p>}
      {item.expl && item.expl !== mold?.ruleShort && <p className="lg-explain">{item.expl}</p>}

      {hasParadigm && mold?.paradigm && (
        <section className="lg-mold-box" aria-label="Formas do verbo">
          <h4>Formas do verbo</h4>
          <dl className="lg-paradigm">
            {mold.paradigm.base && (
              <div>
                <dt>Base</dt>
                <dd lang={language}>{mold.paradigm.base}</dd>
              </div>
            )}
            {mold.paradigm.thirdPerson && (
              <div>
                <dt>3ª pessoa</dt>
                <dd lang={language}>{mold.paradigm.thirdPerson}</dd>
              </div>
            )}
            {mold.paradigm.past && (
              <div>
                <dt>Passado</dt>
                <dd lang={language}>{mold.paradigm.past}</dd>
              </div>
            )}
            {mold.paradigm.participle && (
              <div>
                <dt>Particípio</dt>
                <dd lang={language}>{mold.paradigm.participle}</dd>
              </div>
            )}
            {mold.paradigm.ing && (
              <div>
                <dt>-ing / Gerúndio</dt>
                <dd lang={language}>{mold.paradigm.ing}</dd>
              </div>
            )}
          </dl>
        </section>
      )}

      {hasMatrix && mold?.matrix && (
        <section className="lg-mold-box" aria-label="Matriz de uso">
          <h4>Como montar (+ / − / ?)</h4>
          <dl className="lg-matrix">
            {mold.matrix.affirmative && (
              <div>
                <dt className="pos">+</dt>
                <dd lang={language}>{mold.matrix.affirmative}</dd>
              </div>
            )}
            {mold.matrix.negative && (
              <div>
                <dt className="neg">−</dt>
                <dd lang={language}>{mold.matrix.negative}</dd>
              </div>
            )}
            {mold.matrix.question && (
              <div>
                <dt className="ask">?</dt>
                <dd lang={language}>{mold.matrix.question}</dd>
              </div>
            )}
          </dl>
        </section>
      )}

      {hasDecision && mold?.decisionMap && (
        <section className="lg-mold-box lg-scoba" aria-label="Quando usar e contrastes">
          <h4>Quando usar (mapa de decisão)</h4>
          {mold.decisionMap.useWhen && <p>{mold.decisionMap.useWhen}</p>}
          {(mold.decisionMap.contrastWith?.length ?? 0) > 0 && (
            <ul className="lg-contrasts">
              {mold.decisionMap.contrastWith!.map((c, idx) => (
                <li key={`${c.other}-${idx}`}>
                  <strong lang={language}>vs {c.other}:</strong> {c.difference}
                </li>
              ))}
            </ul>
          )}
        </section>
      )}

      {(mold?.regency || mold?.morphology || mold?.position) && (
        <div className="lg-mold-notes">
          {mold.regency && (
            <p>
              <b>Regência / combinações:</b> {mold.regency}
            </p>
          )}
          {mold.morphology && (
            <p>
              <b>Formação / flexão:</b> {mold.morphology}
            </p>
          )}
          {mold.position && (
            <p>
              <b>Posição na frase:</b> {mold.position}
            </p>
          )}
        </div>
      )}

      {mold?.trapPtBr && (
        <p className="lg-trap">
          <Icon name="info" />
          <span>
            <b>Cuidado (armadilha PT-BR):</b> {mold.trapPtBr}
          </span>
        </p>
      )}

      {(item.ex ?? []).length > 0 && (
        <ul className="lg-examples">
          {item.ex!.map(example => {
            const { target, pt } = splitExample(example)
            return (
              <li key={example}>
                <span lang={language}>{target}</span>
                {pt && <span className="lg-ex-pt"> · {pt}</span>}
              </li>
            )
          })}
        </ul>
      )}

      {!compact && aspects.length > 0 && (
        <details className="lg-aspects">
          <summary>{`Tudo sobre “${item.label}” (${aspects.length})`}</summary>
          <ul>
            {aspects.map(facet => (
              <li key={facet.id}>
                <b>{facet.name}:</b> {item.facets![facet.id]}
              </li>
            ))}
          </ul>
        </details>
      )}
    </div>
  )
}
