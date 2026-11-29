#!/bin/bash
# A transcrição no Go etapa por etapa (go/etapas_test.go), numa cópia de api/, com a IA de verdade. Uso:
#   medir-etapas.sh <áudio> <pasta de saída>   (variantes: ESTUDO_ETAPAS_TEMPOS, _OUVINTE, _PARTE, _VOZES, _REVISAR=1; ver o teste)
# COPIAR=1 refaz a cópia de api/ (senão, usa a que existe).
set -e
midia=$(realpath "$1"); saida=$(realpath -m "$2")
aqui=$(cd "$(dirname "$0")" && pwd); raiz=$(cd "$aqui/../../.." && pwd)
T=${ESTUDO_QUALIDADE:-/var/tmp/estudo-qualidade}; C=${ESTUDO_COPIA:-$T/api-etapas}
CACHE=${ESTUDO_GOCACHE:-/var/tmp/estudo-gocache-4be4}
TRAVA="flock /var/tmp/estudo-heavy.lock systemd-run --user --scope -q -p MemorySwapMax=0 -p CPUQuota=100%"
while IFS= read -r linha; do
  case "$linha" in
    DEEPINFRA_API_KEY=*|OPENROUTER_API_KEY=*) v="${linha#*=}"; v="${v%\"}"; v="${v#\"}"; export "${linha%%=*}=$v";;
  esac
done < "$raiz/.env.server"
if [ -n "$COPIAR" ] || [ ! -d "$C" ]; then
  rm -rf "$C"; mkdir -p "$C"; cp -a "$raiz/api/." "$C/"
fi
cp "$aqui/go/etapas_test.go" "$C/internal/transcribe/etapas_medida_test.go"
bin="$C/etapas.test"
if [ ! -x "$bin" ] || [ -n "$COPIAR" ] || [ "$aqui/go/etapas_test.go" -nt "$bin" ]; then
  (cd "$C" && $TRAVA -p MemoryMax=1G -- env GOMAXPROCS=1 GOCACHE="$CACHE" GOTMPDIR="$CACHE" TMPDIR="$CACHE" "${GO:-/home/edu/.local/go/bin/go}" test -c -o "$bin" ./internal/transcribe)
fi
mkdir -p "$saida"
cd "$C/internal/transcribe"
ESTUDO_ETAPAS_MIDIA="$midia" ESTUDO_ETAPAS_SAIDA="$saida" TMPDIR="$saida" GOMAXPROCS=1 $TRAVA -p MemoryMax=256M -- "$bin" -test.run 'TestEtapas$' -test.v -test.timeout 15m 2>&1 | grep -E "etapas_medida|FAIL|ok|panic" | tail -3
