#!/usr/bin/env node
// Monta a reunião montada (T208, SC-015): cada fala do roteiro dita pela voz da sua pessoa (Kokoro-82M na DeepInfra, as vozes em português),
// juntas pelo ffmpeg num WebM só de áudio (Opus 32 kb/s mono, como a gravação só de áudio do app). Saem, ao lado do roteiro:
//   montada/reuniao.webm     o áudio
//   montada/texto-certo.json as falas com quem disse e quando (o texto certo do avaliador)
// Uso: node e2e/perf/transcricao/montar-montada.mjs [pasta de trabalho, padrão /var/tmp/estudo-qualidade/montada]
// A chave vem de DEEPINFRA_API_KEY ou de .env.server (sem mostrá-la). Cada pedaço dito fica guardado na pasta de trabalho: rodar de novo
// não paga de novo. Custo: ~6 mil caracteres a US$ 0,99 por milhão (~US$ 0,006).
import { createHash } from 'node:crypto'
import { execFileSync } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const pasta = join(here, 'montada')
const trabalho = process.argv[2] || '/var/tmp/estudo-qualidade/montada'
mkdirSync(join(trabalho, 'pedacos'), { recursive: true })

// Kokoro em português: pf_dora (voz feminina), pm_alex e pm_santa (masculinas). A do Joaquim vai um pouco mais grave, para as duas vozes
// masculinas não saírem parecidas demais (R29: na montada anterior, a separação juntou as duas).
const VOZES = { Mariana: { voz: 'pf_dora', tom: 1 }, Rafael: { voz: 'pm_alex', tom: 1 }, Joaquim: { voz: 'pm_santa', tom: 0.9 } }
const TAXA = 24000
const ENTRE_FALAS = 0.5
const ENTRE_PEDACOS = 0.2

function chave() {
  if (process.env.DEEPINFRA_API_KEY) return process.env.DEEPINFRA_API_KEY
  const env = join(here, '../../../.env.server')
  for (const linha of readFileSync(env, 'utf8').split('\n')) {
    const [nome, ...resto] = linha.trim().split('=')
    if (nome === 'DEEPINFRA_API_KEY') return resto.join('=').replace(/^"|"$/g, '')
  }
  throw new Error('sem DEEPINFRA_API_KEY')
}

// O Kokoro da DeepInfra só diz o primeiro pedaço até um ".", ":", "?" ou "!" (o resto sai embolado): cada pedaço vai num pedido.
const pedacosDe = texto => texto.match(/[^.:?!]+[.:?!]*/g).map(pedaco => pedaco.trim()).filter(Boolean)

async function dito(voz, texto) {
  const arquivo = join(trabalho, 'pedacos', createHash('sha1').update(`${voz}|${texto}`).digest('hex') + '.mp3')
  if (existsSync(arquivo)) return arquivo
  const resposta = await fetch('https://api.deepinfra.com/v1/openai/audio/speech', {
    method: 'POST',
    headers: { Authorization: `Bearer ${chave()}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ model: 'hexgrad/Kokoro-82M', input: texto, voice: voz, response_format: 'mp3' }),
  })
  if (!resposta.ok) throw new Error(`Kokoro ${resposta.status}: ${await resposta.text()}`)
  writeFileSync(arquivo, Buffer.from(await resposta.arrayBuffer()))
  return arquivo
}

// O som de um pedaço, em PCM 16 bits mono na taxa de TAXA, com o tom da pessoa.
function amostras(arquivo, tom) {
  const filtro = tom === 1 ? 'anull' : `asetrate=${Math.round(TAXA * tom)},aresample=${TAXA},atempo=${(1 / tom).toFixed(4)}`
  return execFileSync('ffmpeg', ['-nostdin', '-loglevel', 'error', '-i', arquivo, '-af', filtro, '-ac', '1', '-ar', String(TAXA), '-f', 's16le', '-'], { maxBuffer: 1 << 28 })
}

const silencio = segundos => Buffer.alloc(Math.round(segundos * TAXA) * 2)

const falas = readFileSync(join(pasta, 'roteiro.txt'), 'utf8')
  .split('\n')
  .filter(linha => linha.trim())
  .map(linha => {
    const at = linha.indexOf(':')
    return { pessoa: linha.slice(0, at).trim(), texto: linha.slice(at + 1).trim() }
  })

const partes = []
const certo = []
let agora = 0
let caracteres = 0
for (const fala of falas) {
  const { voz, tom } = VOZES[fala.pessoa]
  const inicio = agora
  for (const [n, pedaco] of pedacosDe(fala.texto).entries()) {
    if (n) {
      partes.push(silencio(ENTRE_PEDACOS))
      agora += ENTRE_PEDACOS
    }
    caracteres += pedaco.length
    const som = amostras(await dito(voz, pedaco), tom)
    partes.push(som)
    agora += som.length / 2 / TAXA
  }
  certo.push({ pessoa: fala.pessoa, inicio: +inicio.toFixed(2), fim: +agora.toFixed(2), texto: fala.texto })
  partes.push(silencio(ENTRE_FALAS))
  agora += ENTRE_FALAS
}

const pcm = join(trabalho, 'reuniao.pcm')
writeFileSync(pcm, Buffer.concat(partes))
execFileSync('ffmpeg', ['-nostdin', '-loglevel', 'error', '-y', '-f', 's16le', '-ar', String(TAXA), '-ac', '1', '-i', pcm, '-c:a', 'libopus', '-b:a', '32k', '-application', 'voip', join(pasta, 'reuniao.webm')])
writeFileSync(join(pasta, 'texto-certo.json'), JSON.stringify({ fonte: 'roteiro.txt, dito pelo Kokoro-82M (DeepInfra)', vozes: VOZES, falas: certo }, null, 1) + '\n')
console.log(`${falas.length} falas, ${agora.toFixed(1)} s, ${caracteres} caracteres ditos (~US$ ${((caracteres / 1e6) * 0.99).toFixed(4)})`)
