import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'

import { SpeakCard } from '@/components/langs/cards/SpeakCard'
import type { Card, SpeechAssessment } from '@/controllers/langs.controller'

const speakCard: Card = {
  id: 's1',
  type: 'speak',
  skill: 'speak',
  stage: 3,
  mode: 'repeat',
  q: 'Ouça e repita:',
  qEn: 'Listen and repeat:',
  say: 'I think so.',
  target: 'I think so.',
  covers: ['think'],
}

describe('SpeakCard (wireframes A + B)', () => {
  it('exibe frase-alvo, botão segurar para falar e Pular (não conta) sempre visível', () => {
    const onSkip = vi.fn()
    render(<SpeakCard card={speakCard} locale="en-US" lang="native" language="en" assessment={null} assessing={false} audioUrl={null} error={null} onRecordComplete={vi.fn()} onSkip={onSkip} />)

    expect(screen.getByText('I think so.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /segure para falar/i })).toBeInTheDocument()
    const skipBtn = screen.getByRole('button', { name: /pular \(não conta\)/i })
    expect(skipBtn).toBeInTheDocument()
    fireEvent.click(skipBtn)
    expect(onSkip).toHaveBeenCalledTimes(1)
  })

  it('mostra palavras coloridas com ícones, caixa Como acertar em português e detalhes recolhíveis Como avaliamos', () => {
    const assessment: SpeechAssessment = {
      pass: false,
      transcript: 'I sink so',
      recordingId: 'rec_1',
      recordingUrl: '/v1/speech/recordings/rec_1',
      words: [
        { word: 'I', status: 'ok' },
        { word: 'think', status: 'issue', tip: "Coloque a ponta da língua entre os dentes no 'th'." },
        { word: 'so.', status: 'ok' },
      ],
      issues: [{ kind: 'pronunciation', word: 'think', expected: 'θɪŋk', heard: 'sɪŋk', tip: "Coloque a ponta da língua entre os dentes no 'th'." }],
      proofs: [
        { name: 'phonemes', label: 'Fonemas (local)', pass: false, detail: 'think: θ → s' },
        { name: 'whisper', label: 'Transcrição (Whisper)', pass: false, detail: 'I sink so' },
        { name: 'listener', label: 'Ouvinte fonético', pass: null, detail: 'Dispensado (erro já confirmado)' },
      ],
    }

    render(<SpeakCard card={speakCard} locale="en-US" lang="native" language="en" assessment={assessment} assessing={false} audioUrl="blob:voice" error={null} onRecordComplete={vi.fn()} onSkip={vi.fn()} />)

    expect(screen.getByText('Como acertar')).toBeInTheDocument()
    expect(screen.getByText(/ponta da língua entre os dentes/i)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /sua voz/i })).toBeInTheDocument()
    expect(screen.getByText('Como avaliamos')).toBeInTheDocument()
    expect(screen.getByText('Fonemas (local)')).toBeInTheDocument()
    expect(screen.getByText('Transcrição (Whisper)')).toBeInTheDocument()
  })
})
