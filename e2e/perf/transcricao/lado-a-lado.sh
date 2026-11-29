#!/bin/bash
# A qualidade de antes e de agora, lado a lado (T208, SC-015), nas duas peças de áudio, N rodadas de cada lado (a IA varia de uma para outra).
# Uso: lado-a-lado.sh [rodadas, padrão 3]   (cada rodada: ~US$ 0,09 nas duas peças, ~4 min)
# Precisa da montada (montar-montada.mjs) e do trecho do CORAA (baixar-coraa.py e montar-coraa.mjs); as saídas ficam em $ESTUDO_QUALIDADE.
set -e
aqui=$(cd "$(dirname "$0")" && pwd)
T=${ESTUDO_QUALIDADE:-/var/tmp/estudo-qualidade}
N=${1:-3}
mkdir -p "$T/montada/saidas" "$T/coraa/sp/saidas"
cp "$aqui"/montada/{texto-certo,termos}.json "$T/montada/"
for n in $(seq 1 "$N"); do
  for peca in "montada:$aqui/montada/reuniao.webm:$T/montada" "coraa:$T/coraa/sp/trecho.webm:$T/coraa/sp"; do
    IFS=: read -r nome midia pasta <<< "$peca"
    echo "== $nome, rodada $n"
    "$aqui/medir-agora.sh" "$midia" "$pasta/saidas/agora-$n.json"
    export SEM_COMPILAR=1
    flock /var/tmp/estudo-heavy.lock systemd-run --user --scope -q -p MemoryMax=1G -p MemorySwapMax=0 -p CPUQuota=100% -- \
      node "$aqui/medir-antes.mjs" "$midia" "$pasta/saidas/antes-$n.json" 2>/dev/null
  done
done
node "$aqui/avaliar.mjs" "$T/montada"
echo
node "$aqui/avaliar.mjs" "$T/coraa/sp"
