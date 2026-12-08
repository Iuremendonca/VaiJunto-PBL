#!/bin/sh
# =============================================================================
# Compila o contrato VaiJunto.sol e gera o binding Go (internal/blockchain/contrato).
# Usa Docker: não precisa instalar solc nem abigen.
#
#   --evm-version london: a rede usa Clique, que só vai até o fork London;
#     sem isso o solc gera a instrução PUSH0 (Shanghai), que a rede rejeita.
#   --via-ir: evita o erro "stack too deep" das funções com muitos parâmetros.
#
# Uso (na raiz do projeto):  sh blockchain/contrato/compilar.sh
# =============================================================================
set -eu
RAIZ=$(cd "$(dirname "$0")/../.." && pwd)
USUARIO="$(id -u):$(id -g)"

mkdir -p "$RAIZ/blockchain/contrato/build" "$RAIZ/internal/blockchain/contrato"

docker run --rm -u "$USUARIO" -v "$RAIZ/blockchain/contrato:/src" ethereum/solc:0.8.24 \
    --evm-version london --via-ir --optimize --overwrite \
    --abi --bin -o /src/build /src/VaiJunto.sol

docker run --rm -u "$USUARIO" -v "$RAIZ:/proj" --entrypoint abigen ethereum/client-go:alltools-v1.13.15 \
    --abi /proj/blockchain/contrato/build/VaiJunto.abi \
    --bin /proj/blockchain/contrato/build/VaiJunto.bin \
    --pkg contrato --type VaiJunto \
    --out /proj/internal/blockchain/contrato/vaijunto.go

echo "Contrato compilado: blockchain/contrato/build/ e internal/blockchain/contrato/vaijunto.go"
