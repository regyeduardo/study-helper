#!/bin/bash
# O lado "agora" (T208, SC-015): a transcrição no Go, pelo trabalho da conta, com a IA de verdade (api/internal/server/medida_real_test.go,
# TestMedidaReal), num áudio. A medida do repositório só faz vídeo: aqui roda uma CÓPIA de api/ com a nota de áudio (sem tela), no disco.
# Uso: medir-agora.sh <áudio.webm> <saída.json>    (sai também <saída>.medida.json)
# As chaves saem de .env.server, sem mostrá-las. Modelos: a escolha de produção da medida (ESTUDO_MEDIDA_USOS troca).
set -e
midia=$(realpath "$1"); saida=$(realpath -m "$2")
raiz=$(cd "$(dirname "$0")/../../.." && pwd)
T=${ESTUDO_QUALIDADE:-/var/tmp/estudo-qualidade}
TRAVA="flock /var/tmp/estudo-heavy.lock systemd-run --user --scope -q -p MemorySwapMax=0 -p CPUQuota=100%"
CACHE=${ESTUDO_GOCACHE:-/var/tmp/estudo-gocache-4be4}
# ESTUDO_BINARIO e ESTUDO_COPIA: outro binário e outra cópia (o Go de antes e depois de uma correção, lado a lado)
BIN=${ESTUDO_BINARIO:-$T/medida-agora}; COPIA=${ESTUDO_COPIA:-$T/api-agora}
while IFS= read -r linha; do
  case "$linha" in
    DEEPINFRA_API_KEY=*|OPENROUTER_API_KEY=*) v="${linha#*=}"; v="${v%\"}"; v="${v#\"}"; export "${linha%%=*}=$v";;
  esac
done < "$raiz/.env.server"
export GOMAXPROCS=1
if [ -z "$SEM_COMPILAR" ] || [ ! -x "$BIN" ]; then
  rm -rf "$COPIA"; mkdir -p "$COPIA"
  cp -a "$raiz/api/." "$COPIA/"
  # a cópia fica igual à árvore: o que saiu do repositório sai dela
  f="$COPIA/internal/server/medida_real_test.go"
  sed -i -e "s#'file', 'video', 'Reunião#'file', 'audio', 'Reunião#" -e 's#"type":"video","origin"#"type":"audio","origin"#' -e 's#"mime":"video/webm"#"mime":"audio/webm"#g' "$f"
  grep -q '"mime":"audio/webm","bytes"' "$f" || { echo "a medida mudou: o ajuste para áudio não pegou" >&2; exit 1; }
  (cd "$COPIA" && $TRAVA -p MemoryMax=1G -- env GOCACHE="$CACHE" GOTMPDIR="$CACHE" TMPDIR="$CACHE" "${GO:-/home/edu/.local/go/bin/go}" test -c -o "$BIN" ./internal/server)
fi
pasta=$(mktemp -d "$T/agora-XXXXXX"); mkdir -p "$pasta/tmp" "$pasta/disco" "$(dirname "$saida")"
cd "$COPIA/internal/server"
TMPDIR="$pasta/tmp" ESTUDO_MEDIDA_MIDIA="$midia" ESTUDO_MEDIDA_DISCO="$pasta/disco" ESTUDO_MEDIDA_SAIDA="$pasta" \
  $TRAVA -p MemoryMax=256M -- "$BIN" -test.run 'TestMedidaReal$' -test.v -test.timeout 15m > "$pasta/log-teste.txt" 2>&1 || { tail -20 "$pasta/log-teste.txt"; exit 1; }
cp "$pasta/transcript.json" "$saida"
node -e '
const [medida, saida, segundos] = process.argv.slice(1)
const [m] = JSON.parse(require("fs").readFileSync(medida, "utf8"))
// o Whisper da DeepInfra não diz o custo: pela tabela (turbo, US$ 0,012 por hora)
const whisper = Number(segundos) / 3600 * 0.012
require("fs").writeFileSync(saida, JSON.stringify({ segundos: m.segundos, custo_usd: m.custo_usd + whisper, custo_dito: m.custo_usd, whisper_pela_tabela: whisper, etapas: m.etapas, modelos: m.modelos, rss_go_mb: m.rss_go_mb, rss_ffmpeg_mb: m.rss_ffmpeg_mb }, null, 1) + "\n")
' "$pasta/medida.json" "${saida%.json}.medida.json" "$(ffprobe -v error -show_entries format=duration -of csv=p=0 "$midia")"
grep "transcrição:" "$pasta/log-teste.txt" | tail -1
