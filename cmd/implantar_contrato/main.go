// Implanta o contrato VaiJunto.sol na rede do consórcio (rodar UMA vez por rede).
//
// A empresa A envia a transação de criação, mas não ganha nenhum poder especial:
// o construtor recebe as 3 empresas, que ficam iguais entre si, e o contrato não tem
// função de administrador. O endereço do contrato é gravado em
// blockchain/contrato/endereco.txt para os servidores das empresas usarem.
//
// Uso (na raiz do projeto, com os nós geth no ar):
//
//	go run ./cmd/implantar_contrato [-rpc http://localhost:8545]
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"VaiJunto/internal/blockchain"
	"VaiJunto/internal/blockchain/contrato"

	"github.com/ethereum/go-ethereum/ethclient"
)

func main() {
	rpc := flag.String("rpc", "http://localhost:8545", "nó geth usado para enviar a transação")
	dirRede := flag.String("rede", "blockchain", "pasta da rede (genesis e nos/)")
	empresa := flag.String("empresa", "empresa_a", "empresa que paga a implantação")
	flag.Parse()

	cliente, err := ethclient.Dial(*rpc)
	if err != nil {
		log.Fatalf("não conectou ao nó %s: %v", *rpc, err)
	}
	chave, err := blockchain.CarregarContaEmpresa(*dirRede, *empresa)
	if err != nil {
		log.Fatalf("conta da %s: %v", *empresa, err)
	}
	empresas, err := blockchain.EnderecosEmpresas(*dirRede, "empresa_a", "empresa_b", "empresa_c")
	if err != nil {
		log.Fatalf("endereços das empresas: %v", err)
	}
	opts, err := blockchain.Transator(cliente, chave)
	if err != nil {
		log.Fatal(err)
	}

	endereco, tx, _, err := contrato.DeployVaiJunto(opts, cliente, empresas)
	if err != nil {
		log.Fatalf("falha ao implantar: %v", err)
	}
	fmt.Printf("Transação enviada: %s\nAguardando o bloco...\n", tx.Hash().Hex())
	recibo, err := blockchain.AguardarTransacao(cliente, tx)
	if err != nil {
		log.Fatal(err)
	}

	// Confirma que o contrato responde e reconhece as 3 empresas
	vj, _ := contrato.NewVaiJunto(endereco, cliente)
	lista, err := vj.Empresas(nil)
	if err != nil {
		log.Fatalf("contrato não respondeu: %v", err)
	}
	chainID, _ := cliente.ChainID(context.Background())

	arquivo := filepath.Join(*dirRede, "contrato", "endereco.txt")
	if err := os.WriteFile(arquivo, []byte(endereco.Hex()+"\n"), 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Contrato implantado em %s (bloco %d, chainId %s)\n", endereco.Hex(), recibo.BlockNumber, chainID)
	for _, e := range lista {
		fmt.Printf("  empresa do consórcio: %s\n", e.Hex())
	}
	fmt.Printf("Endereço gravado em %s\n", arquivo)
}
