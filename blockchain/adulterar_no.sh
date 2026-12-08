#!/bin/sh
# =============================================================================
# Demonstração: um nó ADULTERA o próprio histórico e a rede rejeita a adulteração.
#
# O operador da empresa tira o nó da rede, sobe uma cópia ISOLADA usando a mesma base
# de dados e reescreve a história local: apaga os últimos N blocos (por exemplo, para
# sumir com uma avaliação negativa ou um pagamento) e tenta selar uma versão própria.
# Enquanto isso, os outros nós continuam operando (maioria). Ao voltar para a rede, o nó
# descarta sozinho a versão adulterada e adota a cadeia da maioria, sem intervenção manual.
#
# Uso (na máquina onde roda o nó a adulterar):
#   sh blockchain/adulterar_no.sh demo      empresa_c 20   # adultera, espera Enter, religa
#   sh blockchain/adulterar_no.sh adulterar empresa_c 20   # só adultera (apaga os últimos 20 blocos)
#   sh blockchain/adulterar_no.sh religar   empresa_c      # volta para a rede
#
# Durante a adulteração, compare as versões: go run ./cmd/auditor comparar
# =============================================================================
set -eu

ACAO=${1:-}
EMPRESA=${2:-empresa_c}
CONT=geth-$(echo "$EMPRESA" | tr '_' '-')
ISOLADO=$CONT-adulterado
ESTADO="$(cd "$(dirname "$0")" && pwd)/.adulteracao_$EMPRESA"

# Comando no console do geth (IPC) dentro do contêiner
console() { docker exec "$1" geth attach --exec "$2" /dados/geth.ipc 2>/dev/null | tr -d '"\r'; }
variavel() { docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$CONT" | sed -n "s/^$1=//p"; }
montagem() { docker inspect -f "{{range .Mounts}}{{if eq .Destination \"$1\"}}{{if .Name}}{{.Name}}{{else}}{{.Source}}{{end}}{{end}}{{end}}" "$CONT"; }
hash_do_bloco() { console "$1" "(eth.getBlock($2)||{hash:'(não existe)'}).hash"; }

esperar_console() {
    for _ in $(seq 1 30); do
        [ -n "$(console "$1" eth.blockNumber)" ] && return 0
        sleep 1
    done
    echo "o nó $1 não respondeu"; exit 1
}

adulterar() {
    BLOCOS=${1:-20}
    docker inspect "$CONT" >/dev/null 2>&1 || { echo "contêiner $CONT não existe"; exit 1; }
    altura=$(console "$CONT" eth.blockNumber)
    alvo=$((altura - BLOCOS))
    original=$(hash_do_bloco "$CONT" $((alvo + 1)))
    echo "$alvo $original" > "$ESTADO"

    echo "== 1. Nó $EMPRESA sai da rede (altura $altura) e sobe uma cópia ISOLADA com a mesma base"
    porta_rpc=$(variavel PORTA_RPC)
    docker stop "$CONT" >/dev/null
    docker run -d --name "$ISOLADO" -p "$porta_rpc:$porta_rpc" \
        -v "$(montagem /dados):/dados" -v "$(montagem /rede):/rede:ro" \
        -e EMPRESA="$EMPRESA" -e PORTA_P2P="$(variavel PORTA_P2P)" -e PORTA_RPC="$porta_rpc" -e PARES= \
        --entrypoint sh "$(docker inspect -f '{{.Config.Image}}' "$CONT")" /rede/entrypoint.sh >/dev/null
    esperar_console "$ISOLADO"

    echo "== 2. ADULTERAÇÃO: apaga os blocos $((alvo + 1)) a $altura da história local (debug.setHead)"
    sleep 3 # deixa o nó terminar de inicializar (um setHead no meio da carga se perde)
    for _ in $(seq 1 10); do
        console "$ISOLADO" "debug.setHead('0x$(printf '%x' "$alvo")')" >/dev/null
        sleep 1
        [ "$(console "$ISOLADO" eth.blockNumber)" -le $((alvo + 1)) ] && break
    done
    if [ "$(console "$ISOLADO" eth.blockNumber)" -gt $((alvo + 1)) ]; then
        echo "   não foi possível reescrever a história do nó"; exit 1
    fi
    sleep 6 # o nó isolado tenta selar sozinho uma versão própria da história
    adulterado=$(hash_do_bloco "$ISOLADO" $((alvo + 1)))
    echo "   bloco $((alvo + 1)) original:          $original"
    echo "   bloco $((alvo + 1)) no nó adulterado:  $adulterado"
    echo "   topo do nó adulterado: $(console "$ISOLADO" eth.blockNumber) (sozinho, o Clique não deixa avançar: falta maioria)"
    echo "   Os outros nós seguem produzindo blocos. Compare: go run ./cmd/auditor comparar"
}

religar() {
    [ -f "$ESTADO" ] || { echo "nenhuma adulteração em andamento para $EMPRESA"; exit 1; }
    read -r alvo original < "$ESTADO"
    echo "== 3. O nó $EMPRESA volta para a rede"
    docker rm -f "$ISOLADO" >/dev/null 2>&1 || true
    docker start "$CONT" >/dev/null
    esperar_console "$CONT"
    for i in $(seq 1 90); do
        # Sucesso = o bloco adulterado voltou a ser o ORIGINAL e o nó alcançou a cadeia da maioria
        if [ "$(hash_do_bloco "$CONT" $((alvo + 1)))" = "$original" ] && [ "$(console "$CONT" admin.peers.length)" -gt 0 ] &&
            [ "$(console "$CONT" eth.syncing)" = "false" ]; then
            echo "   Em ${i}s o nó descartou a versão adulterada e adotou a cadeia da maioria:"
            echo "   bloco $((alvo + 1)) = $original (o original), topo $(console "$CONT" eth.blockNumber)"
            echo "RESULTADO: histórico adulterado REJEITADO automaticamente, sem intervenção manual."
            rm -f "$ESTADO"
            return 0
        fi
        sleep 1
    done
    echo "RESULTADO: o nó não voltou à cadeia da maioria em 90 s"; exit 1
}

case "$ACAO" in
    adulterar) adulterar "${3:-20}" ;;
    religar) religar ;;
    demo)
        adulterar "${3:-20}"
        printf "\nPressione Enter para religar o nó adulterado... "
        read -r _
        religar
        ;;
    *) sed -n '2,18p' "$0"; exit 2 ;;
esac
