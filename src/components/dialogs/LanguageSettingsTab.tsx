import { useEffect, useState } from 'react'

import { Icon } from '@/components/ui/Icon'
import {
  getRoadmap,
  getTutorPreferences,
  type LanguageSummary,
  langsMessage,
  listLanguages,
  type RoadmapView,
  saveTutorPreferences,
  type StructureStatus,
  type TutorPreferences,
} from '@/controllers/langs.controller'
import { axisLabel } from '@/lib/langs/stage'
import '@/styles/langs.css'

const PRESET_MINUTES = [10, 15, 20, 30, 45]
const DEFAULT_PREFS: TutorPreferences = { dailyGoalMinutes: 15, foundationPace: 'normal', foundationMode: 'mixed' }

function statusLabel(status: StructureStatus): string {
  switch (status) {
    case 'mastered':
      return 'Dominado'
    case 'partial':
      return 'Parcial'
    case 'acquiring':
      return 'Em aquisição'
    case 'regressed':
      return 'Precisa reforço'
    default:
      return 'Não visto'
  }
}

/**
 * Configurações › Idiomas (Spec 013 / FR-009 & FR-010):
 * - Configurable daily goal in minutes (5..120, default 15) + Stage 0 Fundação pace & mode preferences.
 * - Discreet, strictly read-only Canonical A1–C2 Roadmap showing automatic CEFR calibration,
 *   progressions, and honest regressions ("Precisa reforço") — zero manual node selection.
 */
export function LanguageSettingsTab() {
  const [prefs, setPrefs] = useState<TutorPreferences>(DEFAULT_PREFS)
  const [loadingPrefs, setLoadingPrefs] = useState(true)
  const [saving, setSaving] = useState(false)
  const [savedMsg, setSavedMsg] = useState<string | null>(null)
  const [prefsError, setPrefsError] = useState<string | null>(null)

  const [languages, setLanguages] = useState<LanguageSummary[]>([])
  const [selectedLang, setSelectedLang] = useState<string>('')
  const [roadmap, setRoadmap] = useState<RoadmapView | null>(null)
  const [loadingRoadmap, setLoadingRoadmap] = useState(false)
  const [roadmapError, setRoadmapError] = useState<string | null>(null)

  useEffect(() => {
    let alive = true
    ;(async () => {
      try {
        const [loadedPrefs, langs] = await Promise.all([
          getTutorPreferences().catch(() => DEFAULT_PREFS),
          listLanguages().catch(() => [] as LanguageSummary[]),
        ])
        if (!alive) return
        setPrefs(loadedPrefs)
        setLanguages(langs)
        if (langs.length > 0) setSelectedLang(langs[0].code)
      } finally {
        if (alive) setLoadingPrefs(false)
      }
    })()
    return () => {
      alive = false
    }
  }, [])

  useEffect(() => {
    if (!selectedLang) return
    let alive = true
    setLoadingRoadmap(true)
    setRoadmapError(null)
    getRoadmap(selectedLang)
      .then(view => {
        if (alive) setRoadmap(view)
      })
      .catch(err => {
        if (alive) {
          setRoadmap(null)
          setRoadmapError(langsMessage(err))
        }
      })
      .finally(() => {
        if (alive) setLoadingRoadmap(false)
      })
    return () => {
      alive = false
    }
  }, [selectedLang])

  const persist = async (next: TutorPreferences) => {
    const clamped: TutorPreferences = {
      ...next,
      dailyGoalMinutes: Math.max(5, Math.min(120, Math.round(next.dailyGoalMinutes || 15))),
    }
    setPrefs(clamped)
    setSaving(true)
    setSavedMsg(null)
    setPrefsError(null)
    try {
      const saved = await saveTutorPreferences(clamped)
      setPrefs(saved)
      setSavedMsg('Preferências salvas.')
    } catch (err) {
      setPrefsError(langsMessage(err))
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="lg-settings-tab">
      {/* Daily Goal in Minutes (FR-010) */}
      <div className="field">
        <label htmlFor="lg-daily-goal">Meta diária do Tutor (minutos)</label>
        <div className="lg-goal-row">
          <div className="lg-goal-presets" role="group" aria-label="Atalhos de meta diária">
            {PRESET_MINUTES.map(min => (
              <button
                key={min}
                type="button"
                className={`btn quiet ${prefs.dailyGoalMinutes === min ? 'on' : ''}`}
                disabled={loadingPrefs || saving}
                onClick={() => void persist({ ...prefs, dailyGoalMinutes: min })}
              >
                {min} min
              </button>
            ))}
          </div>
          <input
            id="lg-daily-goal"
            className="input lg-goal-input"
            type="number"
            min={5}
            max={120}
            step={5}
            disabled={loadingPrefs || saving}
            value={prefs.dailyGoalMinutes}
            onChange={e => setPrefs({ ...prefs, dailyGoalMinutes: Number(e.target.value) })}
            onBlur={() => void persist(prefs)}
            aria-label="Minutos por dia"
            aria-describedby="lg-goal-help"
          />
        </div>
        <span id="lg-goal-help" className="faint" style={{ fontSize: 12 }}>
          5 a 120 minutos por dia.
        </span>
      </div>

      {/* Audio Pace */}
      <div className="field">
        <span className="lab">Ritmo de áudio</span>
        <div className="opts" role="radiogroup" aria-label="Ritmo da Fundação">
          <button
            type="button"
            className="opt"
            role="radio"
            aria-checked={prefs.foundationPace === 'normal'}
            disabled={loadingPrefs || saving}
            onClick={() => void persist({ ...prefs, foundationPace: 'normal' })}
          >
            <span className="radio" />
            <span>
              <b>Velocidade natural</b>
              <span>Ritmo padrão de conversação.</span>
            </span>
          </button>
          <button
            type="button"
            className="opt"
            role="radio"
            aria-checked={prefs.foundationPace === 'fast_2x'}
            disabled={loadingPrefs || saving}
            onClick={() => void persist({ ...prefs, foundationPace: 'fast_2x' })}
          >
            <span className="radio" />
            <span>
              <b>Ritmo rápido Callan (2×)</b>
              <span>Duas vezes seguidas a 1,2×.</span>
            </span>
          </button>
        </div>
      </div>

      {/* Practice Mode */}
      <div className="field">
        <span className="lab">Modo de prática</span>
        <div className="opts" role="radiogroup" aria-label="Modo da Fundação">
          <button
            type="button"
            className="opt"
            role="radio"
            aria-checked={prefs.foundationMode === 'mixed'}
            disabled={loadingPrefs || saving}
            onClick={() => void persist({ ...prefs, foundationMode: 'mixed' })}
          >
            <span className="radio" />
            <span>
              <b>Voz + teclado livre</b>
              <span>Falar ou digitar frase completa.</span>
            </span>
          </button>
          <button
            type="button"
            className="opt"
            role="radio"
            aria-checked={prefs.foundationMode === 'oral_only'}
            disabled={loadingPrefs || saving}
            onClick={() => void persist({ ...prefs, foundationMode: 'oral_only' })}
          >
            <span className="radio" />
            <span>
              <b>Somente oral</b>
              <span>Prioriza resposta falada.</span>
            </span>
          </button>
        </div>
      </div>

      {/* Hands-Free VAD Mode (Spec 014 FR-009) */}
      <div className="field">
        <span className="lab">Microfone</span>
        <button
          type="button"
          className="opt"
          role="switch"
          aria-checked={Boolean(prefs.handsFree)}
          disabled={loadingPrefs || saving}
          onClick={() => void persist({ ...prefs, handsFree: !prefs.handsFree })}
        >
          <span className="radio" />
          <span>
            <b>Modo Mãos-livres</b>
            <span>Abre após a fala do Tutor e envia ao silenciar.</span>
          </span>
        </button>
      </div>

      {savedMsg && (
        <p className="lg-settings-ok" role="status">
          <Icon name="check" /> {savedMsg}
        </p>
      )}
      {prefsError && (
        <p className="lg-error" role="alert">
          {prefsError}
        </p>
      )}

      {/* Read-Only Canonical A1–C2 Roadmap (FR-009) */}
      <section className="field lg-roadmap-sec" aria-labelledby="lg-roadmap-h">
        <div className="lg-roadmap-head">
          <div>
            <span className="lab" id="lg-roadmap-h">
              Roadmap A1–C2
            </span>
            <p className="faint" style={{ margin: '2px 0 0', fontSize: 12 }}>
              Somente leitura · calibrado pelo seu desempenho real.
            </p>
          </div>
          {languages.length > 0 && (
            <select
              className="input lg-roadmap-lang"
              aria-label="Idioma do Roadmap"
              value={selectedLang}
              onChange={e => setSelectedLang(e.target.value)}
            >
              {languages.map(lang => (
                <option key={lang.code} value={lang.code}>
                  {lang.name}
                </option>
              ))}
            </select>
          )}
        </div>

        {languages.length === 0 ? (
          <p className="muted" style={{ fontSize: 13 }}>
            Adicione um idioma e envie seu primeiro texto para o Tutor calibrar automaticamente seu Roadmap A1–C2.
          </p>
        ) : loadingRoadmap ? (
          <p className="faint" role="status">
            Carregando mapa A1–C2…
          </p>
        ) : roadmapError ? (
          <p className="lg-error" role="alert">
            {roadmapError}
          </p>
        ) : roadmap ? (
          <div className="lg-roadmap-body">
            <div className="lg-roadmap-summary">
              <div className="lg-roadmap-cefr">
                <span className="faint">Fronteira atual</span>
                <b>{roadmap.calibrated ? roadmap.estimatedCefr : 'Aguardando 1º texto'}</b>
              </div>
              <div className="lg-roadmap-counts">
                <span className="lg-m-chip mastered">
                  <b>{roadmap.summary.mastered}</b> dominados
                </span>
                <span className="lg-m-chip partial">
                  <b>{roadmap.summary.partial}</b> parciais
                </span>
                <span className="lg-m-chip acquiring">
                  <b>{roadmap.summary.acquiring}</b> em aquisição
                </span>
                {roadmap.summary.regressed > 0 && (
                  <span className="lg-m-chip regressed">
                    <b>{roadmap.summary.regressed}</b> precisam reforço
                  </span>
                )}
              </div>
            </div>

            {roadmap.recentRegressions.length > 0 && (
              <div className="lg-roadmap-alert bad" role="status">
                <b>Regressões detectadas:</b>
                <ul>
                  {roadmap.recentRegressions.map(ev => (
                    <li key={`${ev.nodeId}-${ev.at}`}>
                      [{ev.cefr}] {ev.title}
                    </li>
                  ))}
                </ul>
              </div>
            )}

            {roadmap.recentProgressions.length > 0 && (
              <div className="lg-roadmap-alert ok" role="status">
                <b>Progressões recentes:</b>
                <ul>
                  {roadmap.recentProgressions.map(ev => (
                    <li key={`${ev.nodeId}-${ev.at}`}>
                      [{ev.cefr}] {ev.title}
                    </li>
                  ))}
                </ul>
              </div>
            )}

            <div className="lg-roadmap-levels" aria-label="Níveis A1 a C2">
              {roadmap.levels.map(level => (
                <details
                  key={level.cefr}
                  className="lg-roadmap-level"
                  open={level.cefr === roadmap.estimatedCefr || level.nodes.some(n => n.status !== 'unseen')}
                >
                  <summary>
                    <b>
                      {level.cefr} · {level.label}
                    </b>
                    <span className="faint">
                      {level.mastered}/{level.total} dominados{level.partial > 0 ? ` · ${level.partial} parciais` : ''}
                    </span>
                  </summary>
                  <ul className="lg-roadmap-nodes">
                    {level.nodes.map(node => (
                      <li key={node.id} className={`lg-roadmap-node st-${node.status}`}>
                        <div className="lg-rm-node-main">
                          <span className="lg-rm-node-title">{node.title}</span>
                          <span className="lg-rm-node-axis">{axisLabel(node.axis)}</span>
                        </div>
                        <span className={`lg-rm-status st-${node.status}`}>
                          <Icon name={node.status === 'mastered' ? 'check' : node.status === 'regressed' ? 'x' : 'info'} />
                          {statusLabel(node.status)}
                        </span>
                      </li>
                    ))}
                  </ul>
                </details>
              ))}
            </div>
          </div>
        ) : null}
      </section>
    </div>
  )
}
