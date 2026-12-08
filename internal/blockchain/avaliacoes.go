package blockchain

// Consultas de avaliações e viagens na rede (central de avaliações, lista do que ainda pode
// ser avaliado, bloqueio do cancelamento de carona já realizada) e o acompanhamento dos
// eventos de avaliação, que alimenta as notificações de quem foi avaliado.

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"VaiJunto/internal/blockchain/contrato"

	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
)

// AvaliacaoNaRede é uma avaliação gravada no contrato.
type AvaliacaoNaRede struct {
	Itinerario  [32]byte
	Avaliador   common.Address
	Avaliado    common.Address
	AvaliadorID string
	AvaliadoID  string
	Nota        uint8
	Comentario  string
	Quando      time.Time
}

// TrechoNaRede é um trecho como o contrato o guarda.
type TrechoNaRede = contrato.VaiJuntoTrecho

// ViagemNaRede é um itinerário como o contrato o guarda.
type ViagemNaRede struct {
	Estado     uint8
	Passageiro common.Address
	Trechos    []contrato.VaiJuntoTrecho
}

// NomeDaConta devolve o login do usuário dono da conta (ou o começo do endereço).
func (l *Ledger) NomeDaConta(c common.Address) string {
	if u, err := l.vj.Usuarios(nil, c); err == nil && u.Id != "" {
		return u.Id
	}
	return c.Hex()[:10]
}

// Viagem lê o estado, o passageiro e os trechos de um itinerário.
func (l *Ledger) Viagem(id [32]byte) (ViagemNaRede, error) {
	it, err := l.vj.Itinerarios(nil, id)
	if err != nil {
		return ViagemNaRede{}, traduzir(err)
	}
	v := ViagemNaRede{Estado: it.Estado, Passageiro: it.Passageiro}
	if it.Estado == EstadoInexistente {
		return v, nil
	}
	v.Trechos, err = l.vj.TrechosDe(nil, id)
	return v, traduzir(err)
}

// ItinerariosDaCarona lista os itinerários (de qualquer empresa) que usam a carona.
func (l *Ledger) ItinerariosDaCarona(caronaID string) ([][32]byte, error) {
	ids, err := l.vj.ItinerariosDaCarona(nil, IDCarona(caronaID))
	return ids, traduzir(err)
}

// CaronaRealizada: algum passageiro (de qualquer empresa) já concluiu a viagem nesta carona,
// isto é, a viagem aconteceu e o pagamento foi liberado. Uma carona assim não pode ser cancelada.
func (l *Ledger) CaronaRealizada(caronaID string) (bool, error) {
	ids, err := l.ItinerariosDaCarona(caronaID)
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		it, err := l.vj.Itinerarios(nil, id)
		if err != nil {
			return false, traduzir(err)
		}
		if it.Estado == EstadoConcluido {
			return true, nil
		}
	}
	return false, nil
}

// AvaliacoesRecebidas lê do contrato as avaliações que a conta recebeu.
func (l *Ledger) AvaliacoesRecebidas(endereco string) ([]AvaliacaoNaRede, error) {
	c, err := conta(endereco)
	if err != nil {
		return nil, err
	}
	lista, err := l.vj.AvaliacoesDe(nil, c)
	if err != nil {
		return nil, traduzir(err)
	}
	nomeDela := l.NomeDaConta(c)
	var r []AvaliacaoNaRede
	for _, a := range lista {
		r = append(r, AvaliacaoNaRede{
			Itinerario: a.Itinerario, Avaliador: a.Avaliador, Avaliado: c,
			AvaliadorID: l.NomeDaConta(a.Avaliador), AvaliadoID: nomeDela,
			Nota: a.Nota, Comentario: a.Comentario, Quando: time.Unix(int64(a.Quando), 0),
		})
	}
	return r, nil
}

// AvaliacoesFeitas lê dos eventos da rede as avaliações que a conta deu.
func (l *Ledger) AvaliacoesFeitas(endereco string) ([]AvaliacaoNaRede, error) {
	c, err := conta(endereco)
	if err != nil {
		return nil, err
	}
	return l.eventosAvaliado(&bind.FilterOpts{Start: 0}, []common.Address{c})
}

func (l *Ledger) eventosAvaliado(opts *bind.FilterOpts, avaliador []common.Address) ([]AvaliacaoNaRede, error) {
	it, err := l.vj.FilterAvaliado(opts, nil, avaliador, nil)
	if err != nil {
		return nil, traduzir(err)
	}
	defer it.Close()
	var r []AvaliacaoNaRede
	for it.Next() {
		e := it.Event
		a := AvaliacaoNaRede{
			Itinerario: e.Itinerario, Avaliador: e.Avaliador, Avaliado: e.Avaliado,
			AvaliadorID: l.NomeDaConta(e.Avaliador), AvaliadoID: l.NomeDaConta(e.Avaliado),
			Nota: e.Nota, Comentario: e.Comentario,
		}
		if cab, err := l.cli.HeaderByNumber(context.Background(), new(big.Int).SetUint64(e.Raw.BlockNumber)); err == nil {
			a.Quando = time.Unix(int64(cab.Time), 0)
		}
		r = append(r, a)
	}
	return r, it.Error()
}

// AcompanharAvaliacoes avisa (pela função `aviso`) cada nova avaliação gravada na rede cujo
// AVALIADO está cadastrado hoje nesta empresa. Cada empresa acompanha a rede pelo próprio nó:
// o passageiro da empresa A avalia o motorista da B, e quem avisa o motorista é a B, sem
// nenhuma mensagem entre os servidores. Não retorna (rodar em goroutine).
func (l *Ledger) AcompanharAvaliacoes(intervalo time.Duration, aviso func(AvaliacaoNaRede)) {
	ctx := context.Background()
	inicio, err := l.cli.BlockNumber(ctx)
	for err != nil {
		time.Sleep(intervalo)
		inicio, err = l.cli.BlockNumber(ctx)
	}
	inicio++ // só avaliações novas: as anteriores já foram avisadas antes
	for range time.Tick(intervalo) {
		topo, err := l.cli.BlockNumber(ctx)
		if err != nil || topo < inicio {
			continue
		}
		novas, err := l.eventosAvaliado(&bind.FilterOpts{Start: inicio, End: &topo}, nil)
		if err != nil {
			fmt.Printf("[BLOCKCHAIN] Falha ao ler avaliações novas: %v\n", err)
			continue
		}
		for _, a := range novas {
			if u, err := l.vj.Usuarios(nil, a.Avaliado); err == nil && u.Empresa == l.Empresa {
				aviso(a)
			}
		}
		inicio = topo + 1
	}
}
