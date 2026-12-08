// Package blockchain liga o VaiJunto ao contrato VaiJunto.sol da rede do consórcio.
//
// Este arquivo monta as AUTORIZAÇÕES que os usuários assinam. Cada função ConteudoX
// reproduz byte a byte o `keccak256(abi.encodePacked(...))` da função equivalente do
// contrato. Se os bytes diferirem, o contrato recusa com "assinatura invalida".
package blockchain

import (
	"crypto/ecdsa"
	"encoding/binary"
	"math/big"

	"VaiJunto/internal/blockchain/contrato"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// Tipos de usuário e de ocorrência, na mesma ordem dos enums do contrato
const (
	TipoPassageiro uint8 = 1
	TipoMotorista  uint8 = 2

	OcorrenciaAusenciaEmbarque   uint8 = 0
	OcorrenciaCancelamentoTardio uint8 = 1
	OcorrenciaDenuncia           uint8 = 2
)

// IDItinerario converte o id textual do itinerário (ex.: "itin_123") no bytes32 do contrato.
func IDItinerario(id string) [32]byte { return crypto.Keccak256Hash([]byte(id)) }

// IDCarona converte o id textual da carona (ex.: "carona_123") no bytes32 do contrato.
func IDCarona(id string) [32]byte { return crypto.Keccak256Hash([]byte(id)) }

// HashDocumento converte o documento do usuário (ex.: CPF) no bytes32 guardado no contrato.
// Só o hash vai para a blockchain, que é pública.
func HashDocumento(documento string) [32]byte { return crypto.Keccak256Hash([]byte(documento)) }

// --- codificação "encodePacked" dos tipos usados
func u256(x *big.Int) []byte { return common.LeftPadBytes(x.Bytes(), 32) }
func u64(x uint64) []byte    { b := make([]byte, 8); binary.BigEndian.PutUint64(b, x); return b }

func keccak(partes ...[]byte) [32]byte { return crypto.Keccak256Hash(partes...) }

// ConteudoReservar: o passageiro autoriza pagar `total` pelos trechos exatos (motorista, valor, horários).
func ConteudoReservar(id [32]byte, trechos []contrato.VaiJuntoTrecho) [32]byte {
	total := new(big.Int)
	var hashTrechos [32]byte
	for _, t := range trechos {
		total.Add(total, t.Valor)
		hashTrechos = keccak(hashTrechos[:], t.Motorista.Bytes(), t.Carona[:], u256(t.Valor), u64(t.Saida), u64(t.Chegada))
	}
	return keccak([]byte("RESERVAR"), id[:], u256(total), hashTrechos[:])
}

// ConteudoConcluir: o passageiro confirma que a viagem aconteceu (libera o pagamento).
func ConteudoConcluir(id [32]byte) [32]byte { return keccak([]byte("CONCLUIR"), id[:]) }

// ConteudoCancelar: o passageiro pede o cancelamento do itinerário.
func ConteudoCancelar(id [32]byte) [32]byte { return keccak([]byte("CANCELAR"), id[:]) }

// ConteudoCancelarCarona: o motorista cancela a carona inteira (todos os itinerários que a usam).
func ConteudoCancelarCarona(carona [32]byte) [32]byte {
	return keccak([]byte("CANCELAR_CARONA"), carona[:])
}

// ConteudoAvaliar: avaliação de um trecho (nota de 1 a 5 + comentário).
func ConteudoAvaliar(id [32]byte, indiceTrecho int64, nota uint8, comentario string) [32]byte {
	hc := keccak([]byte(comentario))
	return keccak([]byte("AVALIAR"), id[:], u256(big.NewInt(indiceTrecho)), []byte{nota}, hc[:])
}

// ConteudoOcorrencia: ausência no embarque ou denúncia sobre um trecho.
func ConteudoOcorrencia(id [32]byte, indiceTrecho int64, tipo uint8, descricao string) [32]byte {
	hd := keccak([]byte(descricao))
	return keccak([]byte("OCORRENCIA"), id[:], u256(big.NewInt(indiceTrecho)), []byte{tipo}, hd[:])
}

// ConteudoMigrar: o usuário aceita passar para `novaEmpresa` (sal = número único do pedido).
func ConteudoMigrar(novaEmpresa common.Address, sal *big.Int) [32]byte {
	return keccak([]byte("MIGRAR"), novaEmpresa.Bytes(), u256(sal))
}

// ConteudoResgatar: o usuário troca `valor` em créditos por dinheiro na empresa dele.
func ConteudoResgatar(valor, sal *big.Int) [32]byte {
	return keccak([]byte("RESGATAR"), u256(valor), u256(sal))
}

// Digesto é o que de fato é assinado. Prende a autorização a esta rede (chainID), a este
// contrato e a esta conta, e por isso ela não pode ser reaproveitada em outro lugar.
func Digesto(chainID *big.Int, enderecoContrato, conta common.Address, conteudo [32]byte) [32]byte {
	return keccak(u256(chainID), enderecoContrato.Bytes(), conta.Bytes(), conteudo[:])
}

// Assinar produz a assinatura de 65 bytes (r, s, v) que o contrato confere com ecrecover.
// Usa o prefixo "\x19Ethereum Signed Message:\n32" (padrão EIP-191), o mesmo do contrato.
func Assinar(chave *ecdsa.PrivateKey, chainID *big.Int, enderecoContrato common.Address, conteudo [32]byte) ([]byte, error) {
	conta := crypto.PubkeyToAddress(chave.PublicKey)
	d := Digesto(chainID, enderecoContrato, conta, conteudo)
	assinatura, err := crypto.Sign(accounts.TextHash(d[:]), chave)
	if err != nil {
		return nil, err
	}
	assinatura[64] += 27 // o Go gera v = 0/1; o ecrecover espera 27/28
	return assinatura, nil
}
