#!/bin/sh
# =============================================================================
# Testa a rede blockchain do consórcio (3 nós geth, Clique) em uma máquina:
#   1. os 3 nós sobem, se conectam e ficam na mesma altura;
#   2. com 1 nó parado, os outros 2 continuam produzindo blocos;
#   3. o nó religado reconecta e sincroniza sozinho;
#   4. com só 1 nó no ar, a cadeia PARA (sem maioria, ninguém reescreve a história);
#   5. todos religados voltam a produzir blocos e sincronizam.
#
# Uso (na raiz do projeto):  sh blockchain/testar_rede.sh
# =============================================================================
set -u
cd "$(dirname "$0")/.."

FALHAS=0
ok()   { echo "  [OK]    $1"; }
erro() { echo "  [FALHA] $1"; FALHAS=$((FALHAS + 1)); }

# Chamada JSON-RPC ao nó; devolve só o campo "result"
rpc() {
    curl -s -m 3 -X POST -H 'Content-Type: application/json' \
        --data "{\"jsonrpc\":\"2.0\",\"method\":\"$2\",\"params\":[],\"id\":1}" "localhost:$1" |
        sed -n 's/.*"result":"\{0,1\}\([^"}]*\).*/\1/p'
}
bloco() { v=$(rpc "$1" eth_blockNumber); [ -n "$v" ] && printf '%d' "$v" || echo -1; }
pares() { v=$(rpc "$1" net_peerCount); [ -n "$v" ] && printf '%d' "$v" || echo -1; }
alturas() { echo "A=$(bloco 8545) B=$(bloco 8546) C=$(bloco 8547)"; }

# Espera (até $2 segundos) a condição $1 ficar verdadeira
esperar() {
    i=0
    while [ $i -lt "$2" ]; do
        eval "$1" && return 0
        sleep 1; i=$((i + 1))
    done
    return 1
}
sincronizados() { a=$(bloco 8545); b=$(bloco 8546); c=$(bloco 8547)
    [ "$a" -gt 0 ] && [ "$a" -eq "$b" ] && [ "$b" -eq "$c" ]; }

echo "== 1. Subindo os 3 nós"
docker compose up -d geth-empresa-a geth-empresa-b geth-empresa-c >/dev/null 2>&1
if esperar '[ "$(pares 8545)" -eq 2 ] && [ "$(pares 8546)" -eq 2 ] && [ "$(pares 8547)" -eq 2 ]' 40; then
    ok "cada nó está conectado aos outros 2"
else
    erro "pares: A=$(pares 8545) B=$(pares 8546) C=$(pares 8547) (esperado 2 em cada)"
fi
if esperar sincronizados 20; then ok "mesma altura nos 3 nós ($(alturas))"; else erro "fora de sincronia ($(alturas))"; fi

echo "== 2. Parando o nó da empresa C"
docker stop geth-empresa-c >/dev/null
inicio=$(bloco 8545); sleep 12; fim=$(bloco 8545)
if [ "$fim" -gt "$inicio" ]; then ok "A e B continuaram com 2 de 3 nós ($inicio -> $fim)"; else erro "a cadeia parou com 2 nós ($inicio -> $fim)"; fi

echo "== 3. Religando o nó da empresa C"
docker start geth-empresa-c >/dev/null
if esperar sincronizados 40; then ok "C reconectou e sincronizou ($(alturas))"; else erro "C não sincronizou ($(alturas))"; fi

echo "== 4. Deixando só o nó da empresa A"
docker stop geth-empresa-b geth-empresa-c >/dev/null
sleep 8; inicio=$(bloco 8545); sleep 12; fim=$(bloco 8545)
if [ "$fim" -eq "$inicio" ]; then ok "a cadeia parou sem maioria (ficou em $fim)"; else erro "A produziu blocos sozinho ($inicio -> $fim)"; fi

echo "== 5. Religando todos"
docker start geth-empresa-b geth-empresa-c >/dev/null
inicio=$(bloco 8545)
if esperar "sincronizados && [ \$(bloco 8545) -gt $inicio ]" 60; then
    ok "voltaram a produzir blocos em sincronia ($(alturas))"
else
    erro "não retomaram ($(alturas))"
fi

echo
if [ $FALHAS -eq 0 ]; then echo "RESULTADO: todos os testes passaram"; else echo "RESULTADO: $FALHAS teste(s) falharam"; fi
exit $FALHAS
