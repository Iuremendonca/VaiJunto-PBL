#!/bin/sh
# =============================================================================
# Inicia o nó geth de UMA empresa do consórcio.
#
# Variáveis de ambiente:
#   EMPRESA    empresa_a | empresa_b | empresa_c (escolhe a pasta blockchain/nos/<EMPRESA>)
#   PORTA_P2P  porta da rede P2P entre os nós (ex.: 30311)
#   PORTA_RPC  porta JSON-RPC usada pelo servidor da empresa e pelo auditor (ex.: 8545)
#   PARES      outros nós, separados por vírgula, no formato empresa@host:porta
#              ex.: empresa_b@192.168.0.12:30312,empresa_c@192.168.0.13:30313
#   IP_EXTERNO (opcional) IP desta máquina no laboratório, anunciado aos pares
# =============================================================================
set -eu

NO=/rede/nos/$EMPRESA
DADOS=/dados
ENDERECO=$(cat "$NO/endereco.txt")
NETWORK_ID=$(grep -o '"chainId": *[0-9]*' /rede/genesis.json | grep -o '[0-9]*$')

# 1. Primeira execução: cria o bloco gênesis a partir do genesis.json comum a todos
if [ ! -d "$DADOS/geth/chaindata" ]; then
    echo "[$EMPRESA] Inicializando a cadeia a partir do genesis.json"
    geth init --datadir "$DADOS" /rede/genesis.json
fi

# 2. Identidade do nó: conta do selador e chave P2P
mkdir -p "$DADOS/keystore" "$DADOS/geth"
cp "$NO"/keystore/* "$DADOS/keystore/"
cp "$NO/nodekey" "$DADOS/geth/nodekey"

# 3. Pares estáticos: o geth tenta reconectar sempre que um deles cair e voltar
ESTATICOS=""
for par in $(echo "${PARES:-}" | tr ',' ' '); do
    nome=${par%%@*}
    hostporta=${par#*@}
    host=${hostporta%:*}
    porta=${hostporta##*:}
    ip=$(getent hosts "$host" | awk '{print $1; exit}')
    if [ -z "$ip" ]; then
        echo "[$EMPRESA] AVISO: não consegui resolver $host; par $nome ignorado"
        continue
    fi
    ESTATICOS="$ESTATICOS\"enode://$(cat /rede/nos/$nome/enode.pub)@$ip:$porta\","
done
cat > /tmp/config.toml <<EOF
[Node.P2P]
StaticNodes = [${ESTATICOS%,}]
EOF
echo "[$EMPRESA] Pares: ${ESTATICOS%,}"

NAT=""
[ -n "${IP_EXTERNO:-}" ] && NAT="--nat extip:$IP_EXTERNO"

# 4. Sobe o nó selando blocos (Clique) com a conta da empresa.
#    gcmode=archive guarda o estado de todos os blocos: permite auditar saldos antigos.
exec geth \
    --config /tmp/config.toml \
    --datadir "$DADOS" \
    --networkid "$NETWORK_ID" \
    --port "$PORTA_P2P" \
    --nodiscover $NAT \
    --syncmode full --gcmode archive \
    --http --http.addr 0.0.0.0 --http.port "$PORTA_RPC" \
    --http.api eth,net,web3,clique,txpool \
    --http.vhosts '*' --http.corsdomain '*' \
    --mine --miner.etherbase "$ENDERECO" \
    --unlock "$ENDERECO" --password "$NO/senha.txt" --allow-insecure-unlock
