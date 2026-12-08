package blockchain_test

// Testes unitários (não precisam da rede): conversões e assinaturas, que precisam dar
// o MESMO resultado no cliente e no servidor.

import (
	"bytes"
	"math/big"
	"testing"

	"VaiJunto/internal/blockchain"
	"VaiJunto/internal/modelos"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

func TestCentavosSemErroDePontoFlutuante(t *testing.T) {
	casos := map[float64]int64{0.1 + 0.2: 30, 19.99: 1999, 0: 0, 25.5: 2550}
	for reais, esperado := range casos {
		if c := blockchain.Centavos(reais).Int64(); c != esperado {
			t.Errorf("Centavos(%v) = %d, esperado %d", reais, c, esperado)
		}
	}
	if r := blockchain.Reais(big.NewInt(1999)); r != 19.99 {
		t.Errorf("Reais(1999) = %v", r)
	}
}

func TestHorarioNoFusoFixoDoConsorcio(t *testing.T) {
	// 10:00 em UTC-3 = 13:00 UTC, independentemente do fuso da máquina
	u, err := blockchain.Unix("2026-12-08 10:00")
	if err != nil || u != 1796734800 {
		t.Fatalf("Unix = %d (%v), esperado 1796734800", u, err)
	}
	if _, err := blockchain.Unix("08/12/2026 10:00"); err == nil {
		t.Fatal("formato inválido deveria falhar")
	}
}

func TestTrechosParaContrato(t *testing.T) {
	motorista := "0x626642e5d23457cfd319842959125c2aa80db441"
	trechos := []modelos.Trecho{{
		CaronaID: "carona_1", MotoristaID: "bruno", MotoristaConta: motorista, Origem: "fsa", Destino: "ssa",
		Valor: 25.5, HorarioSaida: "2026-12-08 10:00", HorarioChegada: "2026-12-08 12:00",
	}}
	ts, err := blockchain.TrechosParaContrato(trechos)
	if err != nil {
		t.Fatal(err)
	}
	if ts[0].Motorista != common.HexToAddress(motorista) || ts[0].Valor.Int64() != 2550 ||
		ts[0].Saida != 1796734800 || ts[0].Chegada != 1796734800+7200 || ts[0].Carona != blockchain.IDCarona("carona_1") {
		t.Fatalf("conversão errada: %+v", ts[0])
	}

	trechos[0].MotoristaConta = "" // motorista cadastrado antes da blockchain
	if _, err := blockchain.TrechosParaContrato(trechos); err == nil {
		t.Fatal("trecho sem conta do motorista deveria ser recusado")
	}
}

func TestAssinaturaRecuperaQuemAssinou(t *testing.T) {
	chave, _ := crypto.GenerateKey()
	dono := crypto.PubkeyToAddress(chave.PublicKey)
	contratoEnd := common.HexToAddress("0x5684f0e658499ed3A0e2EE7d3816dC2674DBd61a")
	conteudo := blockchain.ConteudoCancelar(blockchain.IDItinerario("itin_1"))

	sig, err := blockchain.Assinar(chave, big.NewInt(2026), contratoEnd, conteudo)
	if err != nil || len(sig) != 65 || (sig[64] != 27 && sig[64] != 28) {
		t.Fatalf("assinatura malformada: %x (%v)", sig, err)
	}

	// Refaz o que o ecrecover do contrato faz
	recuperar := func(chainID int64, c [32]byte) common.Address {
		d := blockchain.Digesto(big.NewInt(chainID), contratoEnd, dono, c)
		s := bytes.Clone(sig)
		s[64] -= 27
		pub, err := crypto.SigToPub(accounts.TextHash(d[:]), s)
		if err != nil {
			return common.Address{}
		}
		return crypto.PubkeyToAddress(*pub)
	}
	if recuperar(2026, conteudo) != dono {
		t.Fatal("não recuperou o dono da assinatura")
	}
	if recuperar(1, conteudo) == dono {
		t.Fatal("a assinatura não pode valer em outra rede (chainId)")
	}
	if recuperar(2026, blockchain.ConteudoCancelar(blockchain.IDItinerario("itin_2"))) == dono {
		t.Fatal("a assinatura não pode valer para outro itinerário")
	}
}
