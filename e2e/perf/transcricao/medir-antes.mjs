#!/usr/bin/env node
// O lado "antes" (T208, SC-015): a transcrição como era antes da porta para Go: o código do app em TypeScript do último commit sem ela
// (d44dc11, 27/11; git archive, só leitura), que o servidor rodava num Chromium, com a escolha de produção de então (DeepInfra: os tempos
// do Whisper large-v3, o texto do Voxtral Small, quem fala pelo Nemotron; acabamento, nomes e revisão pelo DeepSeek V4 Flash). Roda aqui
// no Node, sem mudar o código: só o decodificador do navegador (OfflineAudioContext) vira o ffmpeg. Sem tela (áudio).
// Uso: node medir-antes.mjs <áudio.webm> <saída.json>    (sai também <saída>.medida.json)
// Travado: flock /var/tmp/estudo-heavy.lock systemd-run --user --scope -q -p MemoryMax=1G -p MemorySwapMax=0 -p CPUQuota=100% -- node …
import { execFileSync } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { createRequire } from 'node:module'

const COMMIT = 'd44dc11'
const raiz = resolve(dirname(fileURLToPath(import.meta.url)), '../../..')
const trabalho = process.env.ESTUDO_QUALIDADE || '/var/tmp/estudo-qualidade'
const [midia, saida] = process.argv.slice(2).map(caminho => resolve(caminho))
if (!saida) {
  console.error('uso: node medir-antes.mjs <áudio.webm> <saída.json>')
  process.exit(2)
}

// as chaves, sem mostrá-las
const chaves = Object.fromEntries(
  readFileSync(join(raiz, '.env.server'), 'utf8')
    .split('\n')
    .map(linha => linha.trim().match(/^(DEEPINFRA_API_KEY)=(.*)$/))
    .filter(Boolean)
    .map(([, nome, valor]) => [nome, valor.replace(/^"|"$/g, '')]),
)

// o código do app de antes, junto num arquivo só
const antes = join(trabalho, 'ts-antes')
if (!existsSync(join(antes, 'src'))) {
  mkdirSync(antes, { recursive: true })
  execFileSync('bash', ['-c', `git -C "${raiz}" archive ${COMMIT} src | tar -x -C "${antes}"`])
}
const { build } = createRequire(join(raiz, 'package.json'))('esbuild')
const pacote = join(antes, 'caminho-de-antes.mjs')
await build({
  stdin: {
    contents: `
      export { transcribe } from '@/lib/transcription/index'
      export { transcriptText } from '@/lib/transcription/export'
      export { polishTranscript } from '@/lib/generation/polish'
      export { GenerationSession } from '@/lib/generation/session'
    `,
    resolveDir: antes,
    loader: 'ts',
  },
  bundle: true,
  format: 'esm',
  platform: 'node',
  outfile: pacote,
  alias: { '@': join(antes, 'src') },
  nodePaths: [join(raiz, 'node_modules')],
  define: { 'import.meta.env': '{}' },
  logLevel: 'error',
})

// o decodificador do navegador: o ffmpeg, já em 16 kHz
globalThis.OfflineAudioContext = class {
  constructor(_canais, _tamanho, taxa) {
    this.taxa = taxa
  }
  async decodeAudioData() {
    const canais = Math.min(2, Number(execFileSync('ffprobe', ['-v', 'error', '-select_streams', 'a:0', '-show_entries', 'stream=channels', '-of', 'csv=p=0', midia]).toString().trim()) || 1)
    const som = execFileSync('ffmpeg', ['-nostdin', '-loglevel', 'error', '-i', midia, '-ac', String(canais), '-ar', String(this.taxa), '-f', 'f32le', '-'], { maxBuffer: 1 << 29 })
    const juntos = new Float32Array(som.buffer, som.byteOffset, som.byteLength >> 2)
    const separados = Array.from({ length: canais }, (_, c) => Float32Array.from({ length: Math.floor(juntos.length / canais) }, (_, n) => juntos[n * canais + c]))
    return { numberOfChannels: canais, duration: separados[0].length / this.taxa, separados }
  }
  createBufferSource() {
    const fonte = { buffer: null, connect() {}, start: () => (this.fonte = fonte) }
    return fonte
  }
  async startRendering() {
    const { separados } = this.fonte.buffer
    return { getChannelData: canal => separados[canal] }
  }
}

// o custo que cada serviço disse; o Whisper e o Voxtral da DeepInfra não dizem: pela tabela, por hora de áudio
const POR_HORA = { 'openai/whisper-large-v3': 0.027, 'mistralai/Voxtral-Small-24B-2507': 0.18 }
const horas = Number(execFileSync('ffprobe', ['-v', 'error', '-show_entries', 'format=duration', '-of', 'csv=p=0', midia])) / 3600
const conta = {}
const buscar = globalThis.fetch
globalThis.fetch = async (url, opcoes) => {
  const resposta = await buscar(url, opcoes)
  const modelo = opcoes?.body instanceof FormData ? (opcoes.body.get('model') ?? 'nvidia/Nemotron-3-Diarization') : (JSON.parse(String(opcoes?.body ?? '{}')).model ?? '?')
  const linha = (conta[modelo] ??= { chamadas: 0, custo_dito: 0, sem_custo: 0 })
  linha.chamadas++
  if (resposta.ok) {
    // a resposta pode vir em pedaços (SSE): vale o último custo dito nela
    const corpo = await resposta.clone().text()
    // ESTUDO_ANTES_CRU=<pasta>: cada resposta de cada modelo, para medir as etapas de antes (o Whisper só, o Voxtral só)
    if (process.env.ESTUDO_ANTES_CRU) {
      mkdirSync(process.env.ESTUDO_ANTES_CRU, { recursive: true })
      writeFileSync(join(process.env.ESTUDO_ANTES_CRU, `${modelo.replace(/\W+/g, '_')}-${linha.chamadas}.json`), corpo)
    }
    const ditos = [...corpo.matchAll(/"(?:estimated_cost|cost)"\s*:\s*([\d.eE-]+)/g)].map(([, valor]) => Number(valor))
    const custo = ditos.at(-1)
    if (typeof custo === 'number') linha.custo_dito += custo
    else linha.sem_custo++
  }
  return resposta
}

const { transcribe, transcriptText, polishTranscript, GenerationSession } = await import(pathToFileURL(pacote))
const credencial = { apiKey: chaves.DEEPINFRA_API_KEY, baseUrl: '', model: 'openai/whisper-large-v3', extra: '' }
const inicio = Date.now()
const ouvida = await transcribe(new File([readFileSync(midia)], 'reuniao.webm', { type: 'audio/webm' }), { engine: 'deepinfra', language: 'pt', terms: '', speakersEngine: '', credentials: { deepinfra: credencial } }, etapa => console.error(etapa), undefined, { microphoneOnLeft: true, recorder: 'Ana' })
const sessao = new GenerationSession({ provider: 'deepinfra', baseUrl: '', apiKey: chaves.DEEPINFRA_API_KEY, model: 'deepseek-ai/DeepSeek-V4-Flash-0731' })
const acabada = await polishTranscript(ouvida.recording, sessao, '', '')
const segundos = (Date.now() - inicio) / 1000

const custoDe = ([modelo, linha]) => linha.custo_dito + (linha.sem_custo ? (POR_HORA[modelo] ?? 0) * horas : 0)
mkdirSync(dirname(saida), { recursive: true })
writeFileSync(saida, JSON.stringify({ recording: acabada.recording, transcript: transcriptText(acabada.recording).trim(), titulo: acabada.title, ouvida: ouvida.recording }, null, 1) + '\n')
writeFileSync(saida.replace(/\.json$/, '.medida.json'), JSON.stringify({ segundos, custo_usd: Object.entries(conta).reduce((soma, linha) => soma + custoDe(linha), 0), etapas: ouvida.stages, modelos: conta, rss_node_mb: Math.round(process.resourceUsage().maxRSS / 1024) }, null, 1) + '\n')
console.log(`${acabada.recording.blocks.length} blocos, ${acabada.recording.speakers.length} vozes, ${segundos.toFixed(1)} s, aviso ${JSON.stringify(acabada.recording.warning ?? '')}`)
