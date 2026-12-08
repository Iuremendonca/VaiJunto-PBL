package blockchain

import (
	"fmt"
	"math"
	"math/big"
	"time"

	"VaiJunto/internal/blockchain/contrato"
	"VaiJunto/internal/modelos"

	"github.com/ethereum/go-ethereum/common"
)

// FusoConsorcio é o fuso usado para converter "AAAA-MM-DD HH:MM" em horário unix.
// É FIXO (UTC-3, sem horário de verão) para o servidor e o cliente chegarem exatamente
// aos mesmos números, mesmo que os contêineres tenham fusos diferentes. Senão a
// assinatura do passageiro não bateria com a reserva montada pelo servidor.
var FusoConsorcio = time.FixedZone("BRT", -3*60*60)

// Centavos converte reais (float64 do sistema) em centavos (inteiro do contrato).
// A EVM não tem ponto flutuante; o arredondamento evita 0,1+0,2 virar 29,999... centavos.
func Centavos(reais float64) *big.Int { return big.NewInt(int64(math.Round(reais * 100))) }

// Reais converte centavos do contrato de volta para reais.
func Reais(centavos *big.Int) float64 {
	if centavos == nil {
		return 0
	}
	return float64(centavos.Int64()) / 100
}

// Unix converte "AAAA-MM-DD HH:MM" (modelos.FormatoDataHora) para segundos unix.
func Unix(dataHora string) (uint64, error) {
	t, err := time.ParseInLocation(modelos.FormatoDataHora, dataHora, FusoConsorcio)
	if err != nil {
		return 0, fmt.Errorf("horário inválido %q: %w", dataHora, err)
	}
	return uint64(t.Unix()), nil
}

// ContaValida diz se o texto é um endereço Ethereum (0x + 40 dígitos hexadecimais).
func ContaValida(conta string) bool {
	return common.IsHexAddress(conta) && common.HexToAddress(conta) != (common.Address{})
}

// TrechosParaContrato converte os trechos do itinerário no formato do contrato.
// O servidor (para reservar) e o cliente (para assinar) usam esta MESMA função.
func TrechosParaContrato(trechos []modelos.Trecho) ([]contrato.VaiJuntoTrecho, error) {
	lista := make([]contrato.VaiJuntoTrecho, 0, len(trechos))
	for _, t := range trechos {
		if !ContaValida(t.MotoristaConta) {
			return nil, fmt.Errorf("trecho %s -> %s: motorista %s sem conta na blockchain", t.Origem, t.Destino, t.MotoristaID)
		}
		saida, err := Unix(t.HorarioSaida)
		if err != nil {
			return nil, err
		}
		chegada, err := Unix(t.HorarioChegada)
		if err != nil {
			return nil, err
		}
		lista = append(lista, contrato.VaiJuntoTrecho{
			Motorista: common.HexToAddress(t.MotoristaConta),
			Carona:    IDCarona(t.CaronaID),
			Valor:     Centavos(t.Valor),
			Saida:     saida,
			Chegada:   chegada,
		})
	}
	return lista, nil
}
