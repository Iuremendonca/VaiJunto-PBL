#!/bin/sh
# =============================================================================
# Gera a identidade da rede blockchain do consórcio (rodar UMA vez):
#   - para cada empresa: conta Ethereum do selador (keystore + senha),
#     chave P2P do nó (nodekey) e a chave pública (enode.pub);
#   - o genesis.json com consenso Clique (Proof of Authority), em que
#     as 3 empresas são as autoridades que selam os blocos.
#
# Uso (na raiz do projeto):  sh blockchain/gerar_rede.sh
# Depois disso, TODOS os computadores do laboratório devem usar a mesma pasta
# blockchain/ (mesmo genesis), senão os nós não se reconhecem como a mesma rede.
#
# ATENÇÃO: as chaves geradas são de DEMONSTRAÇÃO (senha em texto puro).
# =============================================================================
set -eu

IMAGEM=ethereum/client-go:alltools-v1.13.15
EMPRESAS="empresa_a empresa_b empresa_c"
CHAIN_ID=2026
PERIODO_BLOCO=3 # segundos entre blocos

# --- Parte 1: roda no computador e chama o próprio script dentro do contêiner
if [ "${1:-}" != "--interno" ]; then
    DIR=$(cd "$(dirname "$0")" && pwd)
    if [ -f "$DIR/genesis.json" ] && [ "${1:-}" != "--forcar" ]; then
        echo "blockchain/genesis.json já existe. Use --forcar para gerar uma rede NOVA"
        echo "(isso invalida as chaves antigas e exige apagar os volumes: docker compose down -v)."
        exit 1
    fi
    exec docker run --rm -u "$(id -u):$(id -g)" -e HOME=/tmp \
        -v "$DIR:/rede" --entrypoint sh "$IMAGEM" /rede/gerar_rede.sh --interno
fi

# --- Parte 2: roda dentro do contêiner (tem geth e bootnode)
cd /rede
rm -rf nos
SELADORES=""
ALLOC=""
for empresa in $EMPRESAS; do
    dir="nos/$empresa"
    mkdir -p "$dir"

    # Senha aleatória da conta do selador
    head -c 18 /dev/urandom | base64 > "$dir/senha.txt"

    # Conta Ethereum que assina (sela) os blocos em nome da empresa
    geth account new --datadir /tmp/$empresa --password "$dir/senha.txt" > /dev/null 2>&1
    mkdir -p "$dir/keystore"
    cp /tmp/$empresa/keystore/* "$dir/keystore/"
    endereco=$(ls "$dir/keystore" | sed 's/.*--//')
    echo "0x$endereco" > "$dir/endereco.txt"

    # Identidade P2P do nó (fixa, para os outros nós saberem quem é quem)
    bootnode -genkey "$dir/nodekey"
    bootnode -nodekey "$dir/nodekey" -writeaddress > "$dir/enode.pub"

    SELADORES="$SELADORES$endereco"
    ALLOC="$ALLOC\"$endereco\": { \"balance\": \"0x200000000000000000000000000000000000000000000000000000000000000\" },"
    echo "$empresa: selador 0x$endereco"
done
ALLOC=${ALLOC%,}

# extradata do Clique = 32 bytes de vaidade + endereços dos seladores + 65 bytes da assinatura
ZEROS32=$(printf '0%.0s' $(seq 1 64))
ZEROS65=$(printf '0%.0s' $(seq 1 130))

# Forks até London (o Clique não suporta Shanghai/Cancun)
cat > genesis.json <<EOF
{
  "config": {
    "chainId": $CHAIN_ID,
    "homesteadBlock": 0,
    "eip150Block": 0,
    "eip155Block": 0,
    "eip158Block": 0,
    "byzantiumBlock": 0,
    "constantinopleBlock": 0,
    "petersburgBlock": 0,
    "istanbulBlock": 0,
    "berlinBlock": 0,
    "londonBlock": 0,
    "clique": { "period": $PERIODO_BLOCO, "epoch": 30000 }
  },
  "difficulty": "1",
  "gasLimit": "30000000",
  "extradata": "0x$ZEROS32$SELADORES$ZEROS65",
  "alloc": { $ALLOC }
}
EOF
echo "genesis.json gerado (chainId $CHAIN_ID, bloco a cada ${PERIODO_BLOCO}s)."
