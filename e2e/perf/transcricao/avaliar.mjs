#!/usr/bin/env node
// O avaliador da transcrição (T208, SC-015, FR-083): compara cada transcrição com o texto certo e diz, lado a lado,
//   - as palavras erradas ou faltando (WER: trocadas + faltando + sobrando, sobre as palavras certas), com o português normalizado:
//     minúsculas, sem pontuação, números escritos de qualquer jeito viram o mesmo número ("15 mil e 660", "15.660" e "quinze mil
//     seiscentos e sessenta" são 15660; "18%" e "dezoito por cento" são "18 por cento"); os acentos contam (uma conta à parte, sem eles);
//     e, à parte, sem as hesitações (eh, ah, hum…), que o CORAA escreve e quem transcreve costuma tirar;
//   - as falas com a pessoa errada: cada palavra da transcrição herda quem falou o bloco dela; as vozes da transcrição são casadas uma a uma
//     com as pessoas do texto certo (o casamento que mais acerta palavras); uma fala está errada quando a maioria das palavras dela caiu
//     com outra pessoa (ou com uma voz que não casou com ninguém). Fala que sumiu inteira conta como palavras faltando, não como pessoa errada;
//   - os termos (nomes, siglas, números) de termos.json: cada vez que o termo aparece no texto certo, ele está certo se todas as palavras
//     dele casaram, no mesmo lugar, com as da transcrição.
//
// Uso: node e2e/perf/transcricao/avaliar.mjs <pasta> [transcrição.json ...]
//   <pasta>/texto-certo.json  {falas: [{pessoa, texto}]} (pessoa null: sem quem fala, como no CORAA)
//   <pasta>/termos.json       ["Thiago", "LGPD", "15 mil e 660", …] (opcional)
//   transcrição.json          a parte "transcript" da nota ({recording: {blocks: [{speaker, text}]}}); sem nenhuma, as de <pasta>/saidas/
//                             ao lado, <nome>.medida.json com {segundos, custo_usd} entra na tabela
// Escreve <pasta>/avaliacao.json e mostra a tabela.
import { existsSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { basename, join } from 'node:path'

/* ---------- o português normalizado ---------- */

const UNIDADES = { zero: 0, um: 1, uma: 1, dois: 2, duas: 2, três: 3, quatro: 4, cinco: 5, seis: 6, sete: 7, oito: 8, nove: 9, dez: 10, onze: 11, doze: 12, treze: 13, catorze: 14, quatorze: 14, quinze: 15, dezesseis: 16, dezessete: 17, dezoito: 18, dezenove: 19 }
const DEZENAS = { vinte: 20, trinta: 30, quarenta: 40, cinquenta: 50, sessenta: 60, setenta: 70, oitenta: 80, noventa: 90 }
const CENTENAS = { cem: 100, cento: 100, duzentos: 200, duzentas: 200, trezentos: 300, trezentas: 300, quatrocentos: 400, quatrocentas: 400, quinhentos: 500, quinhentas: 500, seiscentos: 600, seiscentas: 600, setecentos: 700, setecentas: 700, oitocentos: 800, oitocentas: 800, novecentos: 900, novecentas: 900 }
const MULTIPLOS = { mil: 1e3, milhão: 1e6, milhões: 1e6, bilhão: 1e9, bilhões: 1e9 }
const PALAVRA_NUMERO = { ...UNIDADES, ...DEZENAS, ...CENTENAS }
const ORDINAIS = ['primeiro', 'segundo', 'terceiro', 'quarto', 'quinto', 'sexto', 'sétimo', 'oitavo', 'nono', 'décimo']
export const HESITACOES = new Set(['eh', 'ehh', 'ah', 'ahh', 'ahn', 'ahm', 'hum', 'hm', 'hmm', 'uh', 'uhn', 'uhm', 'uhum', 'mhm', 'aham', 'hã', 'ãh', 'ãhn', 'éh', 'ã'])

/** O valor de um pedaço que é número sozinho: "15", "1.900" (milhar), "2,5" (decimal), "quinze". */
function valorDe(pedaco) {
  if (pedaco in PALAVRA_NUMERO) return PALAVRA_NUMERO[pedaco]
  if (/^\d{1,3}(\.\d{3})+$/.test(pedaco)) return Number(pedaco.replace(/\./g, ''))
  if (/^\d+([.,]\d+)?$/.test(pedaco)) return Number(pedaco.replace(',', '.'))
  return null
}

/** A casa mais baixa de um número inteiro (120 → 10, 123 → 1, 900 → 100): "e" só junta um número menor que ela ("cento e vinte"). */
function casa(valor) {
  if (!Number.isInteger(valor) || valor === 0) return 1
  let casa = 1
  while (valor % (casa * 10) === 0) casa *= 10
  return casa
}

const textoDoNumero = valor => String(Number(valor.toFixed(6)))

/** Junta os números escritos (em algarismos, por extenso ou misturados) de uma sequência de pedaços; "|" separa (pontuação). */
function comNumeros(pedacos) {
  const saida = []
  let i = 0
  while (i < pedacos.length) {
    // um número começa num valor, ou em "mil" sozinho (1000); "milhão" sozinho fica palavra
    if (valorDe(pedacos[i]) === null && pedacos[i] !== 'mil') {
      saida.push(pedacos[i++])
      continue
    }
    let total = 0
    let grupo = 0
    let comecou = false
    let ultimoMultiplo = Infinity
    let depoisDoMultiplo = false
    let ligado = false
    while (i < pedacos.length) {
      const pedaco = pedacos[i]
      const valor = valorDe(pedaco)
      if (valor !== null) {
        if (!comecou) grupo = valor
        else if (depoisDoMultiplo && grupo === 0 && valor < ultimoMultiplo) grupo = valor
        else if (ligado && grupo > 0 && Number.isInteger(valor) && valor < casa(grupo)) grupo += valor
        else break
        comecou = true
        depoisDoMultiplo = false
        ligado = false
        i++
        continue
      }
      if (pedaco in MULTIPLOS && !ligado) {
        const multiplo = MULTIPLOS[pedaco]
        if (comecou && multiplo >= ultimoMultiplo) break
        total += (comecou && grupo ? grupo : 1) * multiplo
        grupo = 0
        comecou = true
        ultimoMultiplo = multiplo
        depoisDoMultiplo = true
        i++
        continue
      }
      if (pedaco === 'e' && comecou && i + 1 < pedacos.length) {
        const seguinte = pedacos[i + 1]
        if ((seguinte === 'meio' || seguinte === 'meia') && depoisDoMultiplo) {
          total += ultimoMultiplo / 2
          i += 2
          break
        }
        if (valorDe(seguinte) !== null && !ligado) {
          ligado = true
          i++
          continue
        }
        break
      }
      if (pedaco === 'vírgula' && comecou && grupo && Number.isInteger(grupo) && valorDe(pedacos[i + 1] ?? '') !== null) {
        const decimal = valorDe(pedacos[i + 1])
        if (Number.isInteger(decimal)) {
          grupo += decimal / 10 ** String(decimal).length
          i += 2
          continue
        }
      }
      break
    }
    if (ligado) {
      // um "e" que não ligou nada volta a ser palavra
      i--
    }
    saida.push(textoDoNumero(total + grupo))
  }
  return saida
}

const semAcento = texto => texto.normalize('NFD').replace(/\p{M}/gu, '').normalize('NFC')

/** As palavras de um texto, normalizadas para comparar. */
export function palavras(texto, { acentos = true, hesitacoes = true } = {}) {
  let limpo = texto.normalize('NFC').toLowerCase()
  limpo = limpo.replace(/r\$\s*([\d.,]+(?:\s*(?:milhões|milhão|bilhões|bilhão|mil)(?![\p{L}]))?)/gu, '$1 reais')
  limpo = limpo.replace(/(\d)\s*%/g, '$1 por cento ').replace(/%/g, ' por cento ')
  // "por cento" é uma palavra só (o "cento" dele não é 100)
  limpo = limpo.replace(/\bpor\s+cento\b/g, 'porcento')
  limpo = limpo.replace(/\(\([^)]*\)\)/g, ' ')
  // os ordinais em algarismos ("7º andar") são o ordinal por extenso ("sétimo andar")
  limpo = limpo.replace(/\b(10|[1-9])\s*([ºª°])/g, (_, n, marca) => ORDINAIS[Number(n) - 1].replace(/o$/, marca === 'ª' ? 'a' : 'o'))
  // pedaços: números com vírgula ou ponto dentro, palavras (o hífen separa), e a pontuação que separa os números ("|")
  const pedacos = []
  for (const [pedaco] of limpo.matchAll(/\d+(?:[.,]\d+)*|[\p{L}\p{N}]+|[.,;:!?…()"“”]/gu)) {
    pedacos.push(/^[\p{L}\p{N}]/u.test(pedaco) ? pedaco : '|')
  }
  let saida = comNumeros(pedacos).filter(pedaco => pedaco !== '|')
  if (!hesitacoes) saida = saida.filter(pedaco => !HESITACOES.has(pedaco))
  if (!acentos) saida = saida.map(semAcento)
  return saida
}

/* ---------- o alinhamento ---------- */

/** Levenshtein com o caminho: para cada palavra certa, a da transcrição casada com ela (ou -1) e se é a mesma. */
export function alinhar(certas, ditas) {
  const n = certas.length
  const m = ditas.length
  const custo = new Uint32Array((n + 1) * (m + 1))
  const at = (i, j) => i * (m + 1) + j
  for (let i = 0; i <= n; i++) custo[at(i, 0)] = i
  for (let j = 0; j <= m; j++) custo[at(0, j)] = j
  for (let i = 1; i <= n; i++) {
    for (let j = 1; j <= m; j++) {
      const troca = custo[at(i - 1, j - 1)] + (certas[i - 1] === ditas[j - 1] ? 0 : 1)
      custo[at(i, j)] = Math.min(troca, custo[at(i - 1, j)] + 1, custo[at(i, j - 1)] + 1)
    }
  }
  const par = new Int32Array(n).fill(-1)
  const igual = new Uint8Array(n)
  let trocadas = 0
  let faltando = 0
  let sobrando = 0
  let i = n
  let j = m
  while (i > 0 || j > 0) {
    if (i > 0 && j > 0 && custo[at(i, j)] === custo[at(i - 1, j - 1)] + (certas[i - 1] === ditas[j - 1] ? 0 : 1)) {
      par[i - 1] = j - 1
      if (certas[i - 1] === ditas[j - 1]) igual[i - 1] = 1
      else trocadas++
      i--
      j--
    } else if (i > 0 && custo[at(i, j)] === custo[at(i - 1, j)] + 1) {
      faltando++
      i--
    } else {
      sobrando++
      j--
    }
  }
  return { par, igual, trocadas, faltando, sobrando, erradas: trocadas + faltando + sobrando }
}

/* ---------- a avaliação ---------- */

// Um número (já normalizado), fora o 1: "um" e "uma" são quase sempre artigo.
const ehNumero = palavra => /^\d+(\.\d+)?$/.test(palavra) && palavra !== '1'

/** Os números do texto certo que a transcrição trocou por outra coisa ou perdeu, e os que ela inventou onde não havia número. Trocado ou
 * inventado é o pior erro (o leitor vê um valor errado): os dois somados são os "corrompidos". */
function numerosDe(certas, ditas, feito) {
  const casadas = new Set()
  let total = 0
  let trocados = 0
  let faltando = 0
  const exemplos = []
  certas.forEach((certa, i) => {
    if (feito.par[i] >= 0) casadas.add(feito.par[i])
    if (!ehNumero(certa)) return
    total++
    if (feito.igual[i]) return
    if (feito.par[i] < 0) faltando++
    else trocados++
    if (exemplos.length < 12) exemplos.push(`${certa}→${feito.par[i] < 0 ? '∅' : ditas[feito.par[i]]}`)
  })
  let inventados = 0
  ditas.forEach((dita, j) => {
    if (casadas.has(j) || !ehNumero(dita)) return
    inventados++
    if (exemplos.length < 12) exemplos.push(`∅→${dita}`)
  })
  return { no_certo: total, trocados, faltando, inventados, corrompidos: trocados + inventados, exemplos }
}

const pct = (parte, todo) => (todo ? (100 * parte) / todo : 0)

function permutacoes(lista, tamanho) {
  if (!tamanho) return [[]]
  return lista.flatMap((item, n) => permutacoes([...lista.slice(0, n), ...lista.slice(n + 1)], tamanho - 1).map(resto => [item, ...resto]))
}

/** O texto e quem falou cada palavra, de uma transcrição como a nota guarda. */
function lidaDaNota(caminho) {
  const nota = JSON.parse(readFileSync(caminho, 'utf8'))
  const gravacao = nota.recording ?? nota
  const blocos = gravacao.blocks ?? []
  const texto = []
  const voz = []
  for (const bloco of blocos) {
    for (const palavra of palavras(bloco.text ?? '')) {
      texto.push(palavra)
      voz.push(bloco.speaker || '?')
    }
  }
  return { blocos, vozes: (gravacao.speakers ?? []).length, texto, voz, aviso: gravacao.warning ?? '' }
}

export function avaliar(certo, termos, caminho) {
  const falas = certo.falas
  const lida = lidaDaNota(caminho)
  // as palavras certas, com a fala de cada uma
  const certas = []
  const falaDe = []
  falas.forEach((fala, n) => {
    for (const palavra of palavras(fala.texto)) {
      certas.push(palavra)
      falaDe.push(n)
    }
  })
  const conta = (opcoes, filtro = () => true) => {
    const a = falas.flatMap(fala => palavras(fala.texto, opcoes)).filter(filtro)
    const b = lida.blocos.flatMap(bloco => palavras(bloco.text ?? '', opcoes)).filter(filtro)
    const feito = alinhar(a, b)
    return { certas: a.length, ditas: b.length, trocadas: feito.trocadas, faltando: feito.faltando, sobrando: feito.sobrando, wer: +pct(feito.erradas, a.length).toFixed(2) }
  }
  const feito = alinhar(certas, lida.texto)
  const resultado = {
    transcricao: basename(caminho),
    palavras: { certas: certas.length, ditas: lida.texto.length, trocadas: feito.trocadas, faltando: feito.faltando, sobrando: feito.sobrando, wer: +pct(feito.erradas, certas.length).toFixed(2) },
    palavras_sem_acentos: conta({ acentos: false }),
    palavras_sem_hesitacoes: conta({ hesitacoes: false }),
    blocos: lida.blocos.length,
    vozes: lida.vozes,
    numeros: numerosDe(certas, lida.texto, feito),
    ...(lida.aviso ? { aviso: lida.aviso } : {}),
    // as palavras trocadas ("certa→dita") ou faltando ("certa→∅"), as primeiras 60
    erros: certas.flatMap((certa, i) => (feito.igual[i] ? [] : [`${certa}→${feito.par[i] < 0 ? '∅' : lida.texto[feito.par[i]]}`])).slice(0, 60),
  }

  // quem fala
  const pessoas = [...new Set(falas.map(fala => fala.pessoa).filter(Boolean))]
  if (pessoas.length) {
    const vozes = [...new Set(lida.voz)]
    // quantas palavras casadas cada voz tem com cada pessoa
    const junto = new Map()
    for (let i = 0; i < certas.length; i++) {
      if (feito.par[i] < 0) continue
      const chave = `${lida.voz[feito.par[i]]}\u0000${falas[falaDe[i]].pessoa}`
      junto.set(chave, (junto.get(chave) ?? 0) + 1)
    }
    // o casamento um a um que mais acerta (poucas vozes: todas as combinações)
    let melhor = { acertos: -1, casamento: new Map() }
    const lado = vozes.length >= pessoas.length ? { de: pessoas, para: vozes } : { de: vozes, para: pessoas }
    for (const escolha of permutacoes(lado.para, lado.de.length)) {
      const casamento = new Map()
      let acertos = 0
      lado.de.forEach((item, n) => {
        const [voz, pessoa] = lado.de === pessoas ? [escolha[n], item] : [item, escolha[n]]
        casamento.set(voz, pessoa)
        acertos += junto.get(`${voz}\u0000${pessoa}`) ?? 0
      })
      if (acertos > melhor.acertos) melhor = { acertos, casamento }
    }
    let erradas = 0
    let semTexto = 0
    let palavrasCasadas = 0
    let palavrasErradas = 0
    const exemplos = []
    falas.forEach((fala, n) => {
      const votos = new Map()
      for (let i = 0; i < certas.length; i++) {
        if (falaDe[i] !== n || feito.par[i] < 0) continue
        const quem = melhor.casamento.get(lida.voz[feito.par[i]]) ?? '(voz sem par)'
        votos.set(quem, (votos.get(quem) ?? 0) + 1)
        palavrasCasadas++
        if (quem !== fala.pessoa) palavrasErradas++
      }
      if (!votos.size) {
        semTexto++
        return
      }
      const [quem] = [...votos].sort((a, b) => b[1] - a[1])[0]
      if (quem !== fala.pessoa) {
        erradas++
        if (exemplos.length < 8) exemplos.push(`${fala.pessoa} → ${quem}: ${fala.texto.slice(0, 60)}`)
      }
    })
    resultado.quem_fala = {
      falas: falas.length,
      pessoa_errada: erradas,
      sumidas: semTexto,
      pct_falas_erradas: +pct(erradas, falas.length - semTexto).toFixed(2),
      pct_palavras_erradas: +pct(palavrasErradas, palavrasCasadas).toFixed(2),
      pessoas: pessoas.length,
      vozes_na_transcricao: vozes.length,
      casamento: Object.fromEntries(melhor.casamento),
      exemplos,
    }
  }

  // os termos: o mais longo primeiro, cada palavra certa conta para um termo só
  if (termos.length) {
    const usada = new Uint8Array(certas.length)
    const porTermo = []
    let total = 0
    let certosTotal = 0
    const ordem = termos.map(termo => ({ termo, partes: palavras(termo) })).sort((a, b) => b.partes.length - a.partes.length)
    for (const { termo, partes } of ordem) {
      let vezes = 0
      let certos = 0
      for (let i = 0; i + partes.length <= certas.length; i++) {
        if (partes.some((parte, k) => certas[i + k] !== parte || usada[i + k])) continue
        vezes++
        let ok = true
        for (let k = 0; k < partes.length; k++) {
          usada[i + k] = 1
          if (!feito.igual[i + k]) ok = false
        }
        // as palavras do termo casadas com palavras seguidas da transcrição
        for (let k = 1; k < partes.length && ok; k++) if (feito.par[i + k] !== feito.par[i + k - 1] + 1) ok = false
        if (ok) certos++
      }
      total += vezes
      certosTotal += certos
      porTermo.push({ termo, vezes, certos })
    }
    resultado.termos = {
      mencoes: total,
      certas: certosTotal,
      pct: +pct(certosTotal, total).toFixed(1),
      erradas: porTermo.filter(item => item.certos < item.vezes).map(item => `${item.termo} (${item.certos}/${item.vezes})`),
      sem_mencao: porTermo.filter(item => !item.vezes).map(item => item.termo),
    }
  }

  const medida = caminho.replace(/\.json$/, '.medida.json')
  if (existsSync(medida)) resultado.medida = JSON.parse(readFileSync(medida, 'utf8'))
  return resultado
}

/** As rodadas do mesmo lado ("agora-1", "agora-2"…) numa coluna só, com a média de cada número. */
function medias(resultados) {
  const lados = new Map()
  for (const r of resultados) {
    const lado = coluna(r).replace(/-\d+$/, '')
    lados.set(lado, [...(lados.get(lado) ?? []), r])
  }
  const media = (lista, de) => {
    const valores = lista.map(de).filter(valor => typeof valor === 'number')
    return valores.length ? valores.reduce((soma, valor) => soma + valor, 0) / valores.length : null
  }
  return [...lados].map(([lado, lista]) => ({
    lado,
    rodadas: lista.length,
    wer: media(lista, r => r.palavras.wer),
    wer_sem_hesitacoes: media(lista, r => r.palavras_sem_hesitacoes.wer),
    corrompidos: media(lista, r => r.numeros.corrompidos),
    pessoa_errada: media(lista, r => r.quem_fala?.pessoa_errada),
    termos_pct: media(lista, r => r.termos?.pct),
    segundos: media(lista, r => r.medida?.segundos),
    custo_usd: media(lista, r => r.medida?.custo_usd),
    avisos: lista.filter(r => r.aviso).map(r => `${coluna(r)}: ${r.aviso}`),
  }))
}

function tabela(resultados) {
  const coluna = r => r.transcricao.replace(/\.json$/, '')
  const linhas = [
    ['', ...resultados.map(coluna)],
    ['palavras erradas (WER)', ...resultados.map(r => `${r.palavras.wer.toFixed(1)}% (${r.palavras.trocadas}T ${r.palavras.faltando}F ${r.palavras.sobrando}S / ${r.palavras.certas})`)],
    ['  sem acentos', ...resultados.map(r => `${r.palavras_sem_acentos.wer.toFixed(1)}%`)],
    ['  sem hesitações', ...resultados.map(r => `${r.palavras_sem_hesitacoes.wer.toFixed(1)}%`)],
  ]
  linhas.push(['números corrompidos (trocados+inventados)', ...resultados.map(r => `${r.numeros.corrompidos} (${r.numeros.trocados}+${r.numeros.inventados}; faltando ${r.numeros.faltando} de ${r.numeros.no_certo})`)])
  if (resultados.some(r => r.quem_fala)) {
    linhas.push(['falas com a pessoa errada', ...resultados.map(r => (r.quem_fala ? `${r.quem_fala.pessoa_errada} de ${r.quem_fala.falas - r.quem_fala.sumidas} (${r.quem_fala.pct_falas_erradas}%)` : '—'))])
    linhas.push(['  palavras com a pessoa errada', ...resultados.map(r => (r.quem_fala ? `${r.quem_fala.pct_palavras_erradas}%` : '—'))])
    linhas.push(['  vozes (certo: pessoas)', ...resultados.map(r => (r.quem_fala ? `${r.quem_fala.vozes_na_transcricao} (${r.quem_fala.pessoas})` : '—'))])
  }
  if (resultados.some(r => r.termos)) linhas.push(['termos certos', ...resultados.map(r => (r.termos ? `${r.termos.certas} de ${r.termos.mencoes} (${r.termos.pct}%)` : '—'))])
  if (resultados.some(r => r.medida)) {
    linhas.push(['tempo', ...resultados.map(r => (r.medida?.segundos != null ? `${r.medida.segundos.toFixed(1)} s` : '—'))])
    linhas.push(['custo', ...resultados.map(r => (r.medida?.custo_usd != null ? `US$ ${r.medida.custo_usd.toFixed(4)}` : '—'))])
  }
  const largura = linhas[0].map((_, c) => Math.max(...linhas.map(linha => String(linha[c]).length)))
  return linhas.map(linha => linha.map((celula, c) => String(celula).padEnd(largura[c])).join('  ')).join('\n')
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const [pasta, ...dadas] = process.argv.slice(2)
  if (!pasta) {
    console.error('uso: node avaliar.mjs <pasta> [transcrição.json ...]')
    process.exit(2)
  }
  const certo = JSON.parse(readFileSync(join(pasta, 'texto-certo.json'), 'utf8'))
  const termos = existsSync(join(pasta, 'termos.json')) ? JSON.parse(readFileSync(join(pasta, 'termos.json'), 'utf8')) : []
  const transcricoes = dadas.length
    ? dadas
    : readdirSync(join(pasta, 'saidas'))
        .filter(nome => nome.endsWith('.json') && !nome.endsWith('.medida.json'))
        .sort()
        .map(nome => join(pasta, 'saidas', nome))
  const resultados = transcricoes.map(caminho => avaliar(certo, termos, caminho))
  writeFileSync(join(pasta, 'avaliacao.json'), JSON.stringify(resultados, null, 1) + '\n')
  console.log(tabela(resultados))
  const casas = (valor, n) => (valor === null ? '—' : valor.toFixed(n))
  for (const m of medias(resultados)) {
    if (m.rodadas > 1) console.log(`média de ${m.rodadas} rodadas, ${m.lado}: WER ${casas(m.wer, 2)}% (sem hesitações ${casas(m.wer_sem_hesitacoes, 2)}%), números corrompidos ${casas(m.corrompidos, 1)}, falas erradas ${casas(m.pessoa_errada, 1)}, termos ${casas(m.termos_pct, 1)}%, ${casas(m.segundos, 1)} s, US$ ${casas(m.custo_usd, 4)}`)
    for (const aviso of m.avisos) console.log(`  aviso ${aviso}`)
  }
  for (const r of resultados) {
    if (r.termos?.erradas.length) console.log(`\n${coluna(r)}: termos errados: ${r.termos.erradas.join(', ')}`)
    if (r.quem_fala?.exemplos.length) console.log(`${coluna(r)}: pessoa errada: ${r.quem_fala.exemplos.join(' | ')}`)
  }
}

function coluna(r) {
  return r.transcricao.replace(/\.json$/, '')
}
