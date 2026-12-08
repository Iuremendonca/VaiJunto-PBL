// Package carteira guarda a chave privada do usuário NO CLIENTE (passageiro ou motorista)
// e produz as assinaturas que autorizam cada operação de valor ou de reputação.
//
// A chave nunca sai desta máquina: o servidor da empresa recebe apenas o endereço
// público (no cadastro) e as assinaturas (em cada operação). Por isso nem a empresa
// consegue gastar os créditos do usuário, reservar ou avaliar em nome dele.
//
// O arquivo da chave é cifrado com a senha do usuário (formato keystore do Ethereum,
// scrypt + AES): quem copiar o arquivo sem a senha não consegue usá-lo.
package carteira

import (
	"crypto/ecdsa"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"

	"VaiJunto/internal/blockchain"
	"VaiJunto/internal/modelos"

	"github.com/ethereum/go-ethereum/accounts/keystore"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/google/uuid"
)

// Pasta onde ficam as carteiras (variável VAIJUNTO_CARTEIRAS; padrão: ./carteiras)
func Pasta() string {
	if p := os.Getenv("VAIJUNTO_CARTEIRAS"); p != "" {
		return p
	}
	return "carteiras"
}

func arquivo(usuarioID string) string { return filepath.Join(Pasta(), usuarioID+".json") }

// ErrSemCarteira: este computador não tem a chave deste usuário.
var ErrSemCarteira = errors.New("carteira não encontrada neste computador")

// Carteira é a chave do usuário + os dados da rede para os quais as assinaturas valem.
type Carteira struct {
	chave    *ecdsa.PrivateKey
	Endereco string // 0x... (público; é o que vai para o cadastro)

	// Preenchidos com Configurar (vêm do servidor: INFO_BLOCKCHAIN). A assinatura inclui os
	// dois, então ela só vale nesta rede e neste contrato.
	chainID  *big.Int
	contrato common.Address
}

// Criar gera um par de chaves novo e grava cifrado com a senha. Não sobrescreve uma
// carteira existente (perder a chave = perder os créditos e a identidade).
func Criar(usuarioID, senha string) (*Carteira, error) {
	if _, err := os.Stat(arquivo(usuarioID)); err == nil {
		return nil, fmt.Errorf("já existe uma carteira para %s em %s", usuarioID, arquivo(usuarioID))
	}
	chave, err := crypto.GenerateKey()
	if err != nil {
		return nil, err
	}
	if err := gravar(usuarioID, senha, chave); err != nil {
		return nil, err
	}
	return &Carteira{chave: chave, Endereco: crypto.PubkeyToAddress(chave.PublicKey).Hex()}, nil
}

// Remover apaga a carteira (usado quando o cadastro é recusado pelo servidor).
func Remover(usuarioID string) { _ = os.Remove(arquivo(usuarioID)) }

// Abrir decifra a carteira com a senha.
func Abrir(usuarioID, senha string) (*Carteira, error) {
	dados, err := os.ReadFile(arquivo(usuarioID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrSemCarteira
	}
	if err != nil {
		return nil, err
	}
	k, err := keystore.DecryptKey(dados, senha)
	if err != nil {
		return nil, fmt.Errorf("não foi possível abrir a carteira (senha diferente da usada no cadastro?): %w", err)
	}
	return &Carteira{chave: k.PrivateKey, Endereco: k.Address.Hex()}, nil
}

func gravar(usuarioID, senha string, chave *ecdsa.PrivateKey) error {
	k := &keystore.Key{Id: uuid.New(), Address: crypto.PubkeyToAddress(chave.PublicKey), PrivateKey: chave}
	// LightScrypt: cifragem mais leve (o cliente abre a carteira a cada login)
	json, err := keystore.EncryptKey(k, senha, keystore.LightScryptN, keystore.LightScryptP)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(Pasta(), 0o700); err != nil {
		return err
	}
	return os.WriteFile(arquivo(usuarioID), json, 0o600)
}

// Configurar informa a rede e o contrato (dados de INFO_BLOCKCHAIN).
func (c *Carteira) Configurar(chainID int64, enderecoContrato string) {
	c.chainID = big.NewInt(chainID)
	c.contrato = common.HexToAddress(enderecoContrato)
}

func (c *Carteira) assinar(conteudo [32]byte) (string, error) {
	if c.chainID == nil {
		return "", errors.New("carteira sem dados da rede (INFO_BLOCKCHAIN)")
	}
	sig, err := blockchain.Assinar(c.chave, c.chainID, c.contrato, conteudo)
	if err != nil {
		return "", err
	}
	return common.Bytes2Hex(sig), nil
}

// AssinarMigracao: "aceito ser assumido pela empresa X" (usado no cadastro em outra empresa).
func (c *Carteira) AssinarMigracao(empresa string, sal int64) (string, error) {
	return c.assinar(blockchain.ConteudoMigrar(common.HexToAddress(empresa), big.NewInt(sal)))
}

// ===== Autorizações (cada uma devolve a assinatura em hexadecimal) =====

// AssinarReserva: "pago estes trechos (motoristas, valores e horários exatos) no itinerário X".
func (c *Carteira) AssinarReserva(itinerarioID string, trechos []modelos.Trecho) (string, error) {
	ts, err := blockchain.TrechosParaContrato(trechos)
	if err != nil {
		return "", err
	}
	return c.assinar(blockchain.ConteudoReservar(blockchain.IDItinerario(itinerarioID), ts))
}

// AssinarCancelamento: o passageiro cancela o itinerário (o contrato aplica as regras).
func (c *Carteira) AssinarCancelamento(itinerarioID string) (string, error) {
	return c.assinar(blockchain.ConteudoCancelar(blockchain.IDItinerario(itinerarioID)))
}

// AssinarConclusao: o passageiro confirma que a viagem aconteceu (libera o pagamento).
func (c *Carteira) AssinarConclusao(itinerarioID string) (string, error) {
	return c.assinar(blockchain.ConteudoConcluir(blockchain.IDItinerario(itinerarioID)))
}

// AssinarCancelamentoCarona: o motorista cancela a carona inteira.
func (c *Carteira) AssinarCancelamentoCarona(caronaID string) (string, error) {
	return c.assinar(blockchain.ConteudoCancelarCarona(blockchain.IDCarona(caronaID)))
}

// AssinarAvaliacao: nota de 1 a 5 para a contraparte do trecho `indice`.
func (c *Carteira) AssinarAvaliacao(itinerario [32]byte, indice int, nota uint8, comentario string) (string, error) {
	return c.assinar(blockchain.ConteudoAvaliar(itinerario, int64(indice), nota, comentario))
}

// AssinarOcorrencia: ausência no embarque ou denúncia sobre o trecho `indice`.
func (c *Carteira) AssinarOcorrencia(itinerario [32]byte, indice int, tipo uint8, descricao string) (string, error) {
	return c.assinar(blockchain.ConteudoOcorrencia(itinerario, int64(indice), tipo, descricao))
}
