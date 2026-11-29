#!/usr/bin/env node
// O trecho público (T208, SC-015): os segmentos seguidos do SP2010 (CORAA v1.1, teste; CC BY-NC-ND, só para avaliar, fora do repositório)
// que baixar-coraa.py trouxe, juntos pelo ffmpeg com 0,3 s entre eles num WebM só de áudio (Opus 32 kb/s mono). Saem, na mesma pasta:
//   trecho.webm      o áudio
//   texto-certo.json os segmentos em ordem, com o texto do CORAA (sem quem fala: o CORAA não diz)
// Uso: node e2e/perf/transcricao/montar-coraa.mjs [pasta, padrão /var/tmp/estudo-qualidade/coraa/sp]
import { execFileSync } from 'node:child_process'
import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

const pasta = process.argv[2] || '/var/tmp/estudo-qualidade/coraa/sp'
const TAXA = 16000
const ENTRE = 0.3

// segmentos.csv: arquivo,texto (o texto do CORAA não tem vírgulas, mas pode vir entre aspas)
const linhas = readFileSync(join(pasta, 'segmentos.csv'), 'utf8').trim().split('\n').slice(1)
const segmentos = linhas.map(linha => {
  const at = linha.indexOf(',')
  return { arquivo: linha.slice(0, at), texto: linha.slice(at + 1).replace(/^"|"$/g, '').replace(/""/g, '"').trim() }
})

const partes = []
const falas = []
let agora = 0
for (const segmento of segmentos) {
  const som = execFileSync('ffmpeg', ['-nostdin', '-loglevel', 'error', '-i', join(pasta, segmento.arquivo), '-ac', '1', '-ar', String(TAXA), '-f', 's16le', '-'], { maxBuffer: 1 << 26 })
  const inicio = agora
  partes.push(som, Buffer.alloc(Math.round(ENTRE * TAXA) * 2))
  agora += som.length / 2 / TAXA
  falas.push({ pessoa: null, inicio: +inicio.toFixed(2), fim: +agora.toFixed(2), texto: segmento.texto, arquivo: segmento.arquivo })
  agora += ENTRE
}
const pcm = join(pasta, 'trecho.pcm')
writeFileSync(pcm, Buffer.concat(partes))
execFileSync('ffmpeg', ['-nostdin', '-loglevel', 'error', '-y', '-f', 's16le', '-ar', String(TAXA), '-ac', '1', '-i', pcm, '-c:a', 'libopus', '-b:a', '32k', '-application', 'voip', join(pasta, 'trecho.webm')])
writeFileSync(join(pasta, 'texto-certo.json'), JSON.stringify({ fonte: 'CORAA v1.1, teste, SP2010 (CC BY-NC-ND 4.0)', falas }, null, 1) + '\n')
console.log(`${falas.length} segmentos, ${(agora / 60).toFixed(1)} min, ${falas.reduce((n, fala) => n + fala.texto.split(/\s+/).length, 0)} palavras`)
