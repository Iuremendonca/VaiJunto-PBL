package blockchain

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/accounts/keystore"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
)

// CarregarContaEmpresa abre a conta seladora de uma empresa (blockchain/nos/<empresa>):
// é com ela que a empresa assina as transações que envia ao contrato.
func CarregarContaEmpresa(dirRede, empresa string) (*keystore.Key, error) {
	dir := filepath.Join(dirRede, "nos", empresa)
	senha, err := os.ReadFile(filepath.Join(dir, "senha.txt"))
	if err != nil {
		return nil, err
	}
	arquivos, err := filepath.Glob(filepath.Join(dir, "keystore", "*"))
	if err != nil || len(arquivos) == 0 {
		return nil, fmt.Errorf("keystore de %s não encontrado", empresa)
	}
	json, err := os.ReadFile(arquivos[0])
	if err != nil {
		return nil, err
	}
	return keystore.DecryptKey(json, strings.TrimSpace(string(senha)))
}

// EnderecosEmpresas lê os endereços das empresas do consórcio (blockchain/nos/*/endereco.txt).
func EnderecosEmpresas(dirRede string, empresas ...string) ([]common.Address, error) {
	var lista []common.Address
	for _, e := range empresas {
		b, err := os.ReadFile(filepath.Join(dirRede, "nos", e, "endereco.txt"))
		if err != nil {
			return nil, err
		}
		lista = append(lista, common.HexToAddress(strings.TrimSpace(string(b))))
	}
	return lista, nil
}

// Transator prepara as opções de envio de transação assinadas pela chave da empresa.
// Gás grátis na rede do consórcio: preço mínimo e limite estimado automaticamente.
func Transator(cliente *ethclient.Client, chave *keystore.Key) (*bind.TransactOpts, error) {
	chainID, err := cliente.ChainID(context.Background())
	if err != nil {
		return nil, err
	}
	return bind.NewKeyedTransactorWithChainID(chave.PrivateKey, chainID)
}

// AguardarTransacao espera a transação entrar num bloco e confere se ela deu certo.
func AguardarTransacao(cliente *ethclient.Client, tx *types.Transaction) (*types.Receipt, error) {
	ctx, cancelar := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancelar()
	recibo, err := bind.WaitMined(ctx, cliente, tx)
	if err != nil {
		return nil, err
	}
	if recibo.Status != types.ReceiptStatusSuccessful {
		return recibo, fmt.Errorf("transação %s revertida no bloco %d", tx.Hash().Hex(), recibo.BlockNumber)
	}
	return recibo, nil
}
