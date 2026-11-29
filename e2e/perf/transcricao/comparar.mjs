#!/usr/bin/env node
// Dois lados lado a lado (T208, SC-015), com o intervalo: a diferença de palavras erradas sem hesitações (A − B, em pontos), a média das
// rodadas de cada lado, com o intervalo de 95% por bootstrap sobre as falas (5000 sorteios, as mesmas falas nos dois lados), e os números
// corrompidos somados. Uso: node comparar.mjs <pasta com texto-certo.json e saidas/> <lado A> <lado B>   (saidas/<lado>-<n>.json)
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { alinhar, avaliar, palavras } from './avaliar.mjs'

const [pasta, ladoA, ladoB] = process.argv.slice(2)
const certo = JSON.parse(readFileSync(join(pasta, 'texto-certo.json'), 'utf8'))
const termos = []
const falas = certo.falas
const opcoes = { hesitacoes: false }
const certas = []
const de = []
falas.forEach((fala, k) => palavras(fala.texto, opcoes).forEach(palavra => (certas.push(palavra), de.push(k))))
const total = falas.map(fala => palavras(fala.texto, opcoes).length)

/** Os erros de cada fala, na média das rodadas do lado (trocadas e faltando na fala; sobrando, na fala da palavra casada antes). */
function porFala(lado) {
  const rodadas = readdirSync(join(pasta, 'saidas')).filter(nome => new RegExp(`^${lado}-\\d+\\.json$`).test(nome))
  const erros = falas.map(() => 0)
  let corrompidos = 0
  for (const nome of rodadas) {
    const caminho = join(pasta, 'saidas', nome)
    const nota = JSON.parse(readFileSync(caminho, 'utf8'))
    const ditas = (nota.recording ?? nota).blocks.flatMap(bloco => palavras(bloco.text ?? '', opcoes))
    const { par, igual } = alinhar(certas, ditas)
    const onde = new Map()
    par.forEach((j, i) => j >= 0 && onde.set(j, de[i]))
    for (let i = 0; i < certas.length; i++) if (!igual[i]) erros[de[i]] += 1 / rodadas.length
    let fala = 0
    for (let j = 0; j < ditas.length; j++) {
      if (onde.has(j)) fala = onde.get(j)
      else erros[fala] += 1 / rodadas.length
    }
    corrompidos += avaliar(certo, termos, caminho).numeros.corrompidos
  }
  return { erros, rodadas: rodadas.length, corrompidos }
}

const a = porFala(ladoA)
const b = porFala(ladoB)
const n = total.reduce((soma, valor) => soma + valor, 0)
const wer = lado => (100 * lado.erros.reduce((soma, valor) => soma + valor, 0)) / n
let semente = 7
const sorteio = () => (semente = (semente * 1664525 + 1013904223) >>> 0) / 2 ** 32
const difs = []
for (let vez = 0; vez < 5000; vez++) {
  let erro = 0
  let palavrasCertas = 0
  for (let k = 0; k < falas.length; k++) {
    const x = Math.floor(sorteio() * falas.length)
    erro += a.erros[x] - b.erros[x]
    palavrasCertas += total[x]
  }
  difs.push((100 * erro) / palavrasCertas)
}
difs.sort((x, y) => x - y)
console.log(
  `${ladoA} ${wer(a).toFixed(2)}% (${a.rodadas} rodadas, ${a.corrompidos} números corrompidos) × ${ladoB} ${wer(b).toFixed(2)}% (${b.rodadas} rodadas, ${b.corrompidos} números corrompidos): ` +
    `diferença ${(wer(a) - wer(b)).toFixed(2)} pontos, intervalo de 95% [${difs[125].toFixed(2)}, ${difs[4874].toFixed(2)}] (sem hesitações, ${n} palavras, ${falas.length} falas)`,
)
