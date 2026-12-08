package main

// Avaliações (Problema 3): a lista do que o usuário pode avaliar (separada do que já avaliou),
// a central de avaliações (recebidas e feitas) e o aviso a quem foi avaliado.
// As avaliações em si estão SÓ na blockchain: aqui elas são lidas do nó desta empresa e
// ganham uma descrição legível da viagem a partir dos dados locais.

import (
	"encoding/hex"
	"fmt"
	"time"

	"VaiJunto/internal/blockchain"
	"VaiJunto/internal/estado"
	"VaiJunto/internal/modelos"

	"github.com/ethereum/go-ethereum/common"
)

// descritor traduz um itinerário da rede (bytes32) em uma descrição legível da viagem.
type descritor struct {
	itinerarios map[[32]byte]modelos.Itinerario // itinerários dos passageiros desta empresa
	caronas     map[[32]byte]modelos.Carona     // caronas dos motoristas desta empresa
}

func novoDescritor() *descritor {
	d := &descritor{itinerarios: map[[32]byte]modelos.Itinerario{}, caronas: map[[32]byte]modelos.Carona{}}
	estado.Itinerarios.Range(func(_, v any) bool {
		it := v.(modelos.Itinerario)
		d.itinerarios[blockchain.IDItinerario(it.ID)] = it
		return true
	})
	estado.Caronas.Range(func(_, v any) bool {
		reg := v.(*estado.RegistroCarona)
		reg.Lock()
		c := reg.Dados
		reg.Unlock()
		d.caronas[blockchain.IDCarona(c.ID)] = c
		return true
	})
	return d
}

func quando(t time.Time) string {
	return t.In(blockchain.FusoConsorcio).Format("02/01/2006 15:04")
}

// viagem descreve o trecho `indice` do itinerário (ou a viagem inteira, com indice < 0)
func (d *descritor) viagem(id [32]byte, indice int, trechos []blockchain.TrechoNaRede) string {
	if it, ok := d.itinerarios[id]; ok {
		if indice >= 0 && indice < len(it.Trechos) {
			t := it.Trechos[indice]
			return fmt.Sprintf("%s → %s (saída %s)", t.Origem, t.Destino, t.HorarioSaida)
		}
		return fmt.Sprintf("%s → %s (saída %s)", it.Origem, it.Destino, it.Trechos[0].HorarioSaida)
	}
	if indice < 0 && len(trechos) > 0 {
		indice = 0
	}
	if indice >= 0 && indice < len(trechos) {
		if c, ok := d.caronas[trechos[indice].Carona]; ok {
			return fmt.Sprintf("%s → %s (saída %s)", c.Origem, c.Destino, c.DataHora)
		}
		return "viagem com saída em " + quando(time.Unix(int64(trechos[indice].Saida), 0))
	}
	return "itinerário " + hex.EncodeToString(id[:4])
}

// trechoDoMotorista: índice do trecho dirigido por `motorista` (-1 se não houver)
func trechoDoMotorista(trechos []blockchain.TrechoNaRede, motorista common.Address) int {
	for i, t := range trechos {
		if t.Motorista == motorista {
			return i
		}
	}
	return -1
}

// listarAvaliaveis: as viagens do usuário, cada uma como "pode avaliar", "já avaliada"
// ou "ainda não concluída" (essa só aceita denúncia/ausência).
func listarAvaliaveis(u *modelos.Usuario) ([]modelos.ItemAvaliacao, error) {
	feitas, err := ledger.AvaliacoesFeitas(u.Conta)
	if err != nil {
		return nil, err
	}
	// Notas já dadas, por (itinerário, avaliado), na ordem em que foram dadas
	type chave struct {
		id      [32]byte
		avaliado common.Address
	}
	notas := map[chave][]uint8{}
	for _, a := range feitas {
		k := chave{a.Itinerario, a.Avaliado}
		notas[k] = append(notas[k], a.Nota)
	}
	situacao := func(estadoRede uint8, k chave) (string, uint8) {
		if estadoRede != blockchain.EstadoConcluido {
			return modelos.SituacaoNaoConcluida, 0
		}
		if ns := notas[k]; len(ns) > 0 {
			notas[k] = ns[1:] // cada nota dada "consome" um trecho com o mesmo avaliado
			return modelos.SituacaoAvaliada, ns[0]
		}
		return modelos.SituacaoPodeAvaliar, 0
	}

	d := novoDescritor()
	var itens []modelos.ItemAvaliacao
	if u.Tipo == modelos.TipoPassageiro {
		// Passageiro: cada trecho da viagem (cada um pode ter um motorista diferente)
		for _, it := range estado.ListarItinerariosPassageiro(u.ID) {
			id := blockchain.IDItinerario(it.ID)
			v, err := ledger.Viagem(id)
			if err != nil || v.Estado == blockchain.EstadoInexistente || v.Estado == blockchain.EstadoCancelado {
				continue
			}
			for i, t := range v.Trechos {
				sit, nota := situacao(v.Estado, chave{id, t.Motorista})
				itens = append(itens, modelos.ItemAvaliacao{
					Itinerario: hex.EncodeToString(id[:]), Indice: i, Viagem: d.viagem(id, i, v.Trechos),
					Contraparte: "motorista " + ledger.NomeDaConta(t.Motorista), Situacao: sit, Nota: nota,
				})
			}
		}
		return itens, nil
	}

	// Motorista: cada passageiro (de qualquer empresa) de cada uma das suas caronas
	minhaConta := common.HexToAddress(u.Conta)
	for _, c := range estado.ListarCaronasMotorista(u.ID) {
		ids, err := ledger.ItinerariosDaCarona(c.ID)
		if err != nil {
			continue
		}
		for _, id := range ids {
			v, err := ledger.Viagem(id)
			if err != nil || v.Estado == blockchain.EstadoInexistente || v.Estado == blockchain.EstadoCancelado {
				continue
			}
			i := trechoDoMotorista(v.Trechos, minhaConta)
			if i < 0 {
				continue
			}
			sit, nota := situacao(v.Estado, chave{id, v.Passageiro})
			itens = append(itens, modelos.ItemAvaliacao{
				Itinerario: hex.EncodeToString(id[:]), Indice: i,
				Viagem:      fmt.Sprintf("%s → %s (saída %s)", c.Origem, c.Destino, c.DataHora),
				Contraparte: "passageiro " + ledger.NomeDaConta(v.Passageiro), Situacao: sit, Nota: nota,
			})
		}
	}
	return itens, nil
}

// centralAvaliacoes: reputação + avaliações recebidas e feitas, lidas da blockchain.
func centralAvaliacoes(u *modelos.Usuario) (modelos.CentralAvaliacoes, error) {
	var central modelos.CentralAvaliacoes
	rep, err := ledger.Reputacao(u.Conta)
	if err != nil {
		return central, err
	}
	central.Media, central.Total = rep.Media, rep.Avaliacoes

	recebidas, err := ledger.AvaliacoesRecebidas(u.Conta)
	if err != nil {
		return central, err
	}
	feitas, err := ledger.AvaliacoesFeitas(u.Conta)
	if err != nil {
		return central, err
	}
	d := novoDescritor()
	converter := func(lista []blockchain.AvaliacaoNaRede) []modelos.AvaliacaoRegistrada {
		r := []modelos.AvaliacaoRegistrada{}
		for _, a := range lista {
			r = append(r, modelos.AvaliacaoRegistrada{
				Viagem: descreverAvaliacao(d, a), De: a.AvaliadorID, Para: a.AvaliadoID,
				Nota: a.Nota, Comentario: a.Comentario, Quando: quando(a.Quando),
			})
		}
		return r
	}
	central.Recebidas, central.Feitas = converter(recebidas), converter(feitas)
	return central, nil
}

// A viagem de uma avaliação: o trecho dirigido pelo motorista envolvido (avaliador ou avaliado)
func descreverAvaliacao(d *descritor, a blockchain.AvaliacaoNaRede) string {
	v, err := ledger.Viagem(a.Itinerario)
	if err != nil {
		return d.viagem(a.Itinerario, -1, nil)
	}
	i := trechoDoMotorista(v.Trechos, a.Avaliado)
	if i < 0 {
		i = trechoDoMotorista(v.Trechos, a.Avaliador)
	}
	return d.viagem(a.Itinerario, i, v.Trechos)
}

// avisarAvaliacoes: cada avaliação nova na rede cujo avaliado é cliente desta empresa vira uma
// notificação para ele. Vale também quando quem avaliou é de outra empresa.
func avisarAvaliacoes() {
	ledger.AcompanharAvaliacoes(3*time.Second, func(a blockchain.AvaliacaoNaRede) {
		viagem := descreverAvaliacao(novoDescritor(), a)
		if estado.NotificarAvaliacao(a.Avaliado.Hex(), a.AvaliadorID, a.Nota, a.Comentario, viagem) {
			fmt.Printf("[BLOCKCHAIN] %s foi avaliado por %s (nota %d): notificado\n", a.AvaliadoID, a.AvaliadorID, a.Nota)
		}
	})
}
