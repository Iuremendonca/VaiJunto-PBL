package blockchain_test

// Teste do Ledger (a camada que o servidor usa) na rede real, com dados no formato do
// sistema (modelos.Trecho, reais, "AAAA-MM-DD HH:MM"). Pulado se os nós não estiverem no ar.
//
// Rodar: go test ./internal/blockchain/ -run TestLedgerNaRede -v -count=1

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"VaiJunto/internal/blockchain"
	"VaiJunto/internal/blockchain/contrato"
	"VaiJunto/internal/modelos"
)

func TestLedgerNaRede(t *testing.T) {
	a := conectar(t, "empresa_a", "http://localhost:8545") // pula se a rede estiver fora
	empresas, _ := blockchain.EnderecosEmpresas(dirRede, "empresa_a", "empresa_b", "empresa_c")
	end, tx, _, err := contrato.DeployVaiJunto(a.opts, a.cli, empresas)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := blockchain.AguardarTransacao(a.cli, tx); err != nil {
		t.Fatal(err)
	}

	// Um Ledger por empresa, cada um no SEU nó, como os servidores farão
	abrir := func(empresa, rpc string) *blockchain.Ledger {
		chave, err := blockchain.CarregarContaEmpresa(dirRede, empresa)
		if err != nil {
			t.Fatal(err)
		}
		l, err := blockchain.ConectarEm(rpc, chave, end)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	la, lb, lc := abrir("empresa_a", "http://localhost:8545"), abrir("empresa_b", "http://localhost:8546"), abrir("empresa_c", "http://localhost:8547")

	kP1, p1 := novaChave(t)
	kP2, p2 := novaChave(t)
	kM1, m1 := novaChave(t)
	_, m2 := novaChave(t)

	t.Log("1. Registro e créditos pelo Ledger (cada empresa no seu nó)")
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ok(la.RegistrarUsuario(p1.Hex(), "ana", modelos.TipoPassageiro, "cpf-p1"))
	ok(la.RegistrarUsuario(p2.Hex(), "beto", modelos.TipoPassageiro, "cpf-p2"))
	ok(lb.RegistrarUsuario(m1.Hex(), "bruno", modelos.TipoMotorista, "cpf-m1"))
	ok(lc.RegistrarUsuario(m2.Hex(), "carla", modelos.TipoMotorista, "cpf-m2"))
	ok(la.EmitirCredito(p1.Hex(), 100))
	ok(la.EmitirCredito(p2.Hex(), 50))

	// Trechos no formato do sistema: carona do m1 (empresa B) e depois carona do m2 (empresa C)
	saida := time.Now().Add(48 * time.Hour).In(blockchain.FusoConsorcio)
	fmtH := func(t time.Time) string { return t.Format(modelos.FormatoDataHora) }
	caronaM1 := fmt.Sprintf("carona_m1_%d", time.Now().UnixNano())
	trechoM1 := modelos.Trecho{ID: "tre_1", CaronaID: caronaM1, MotoristaID: "bruno", MotoristaConta: m1.Hex(),
		Origem: "fsa", Destino: "ssa", Valor: 30.5, HorarioSaida: fmtH(saida), HorarioChegada: fmtH(saida.Add(time.Hour))}
	trechoM2 := modelos.Trecho{ID: "tre_2", CaronaID: "carona_m2", MotoristaID: "carla", MotoristaConta: m2.Hex(),
		Origem: "ssa", Destino: "ara", Valor: 19.5, HorarioSaida: fmtH(saida.Add(time.Hour)), HorarioChegada: fmtH(saida.Add(3 * time.Hour))}

	// O cliente do passageiro assina (passo 5): aqui simulado com a chave dele
	sigReserva := func(itin string, trechos []modelos.Trecho, quem int) []byte {
		ts, err := blockchain.TrechosParaContrato(trechos)
		ok(err)
		chave := kP1
		if quem == 2 {
			chave = kP2
		}
		sig, err := blockchain.Assinar(chave, la.ChainID, end, blockchain.ConteudoReservar(blockchain.IDItinerario(itin), ts))
		ok(err)
		return sig
	}

	t.Log("2. Duas reservas SIMULTÂNEAS pela mesma empresa (a trava de envio evita nonce repetido)")
	itin1, itin2 := "itin_l1", "itin_l2"
	viagem1 := []modelos.Trecho{trechoM1, trechoM2} // 50,00
	viagem2 := []modelos.Trecho{trechoM1}           // 30,50
	var wg sync.WaitGroup
	erros := make([]error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		erros[0] = la.Reservar(itin1, p1.Hex(), viagem1, sigReserva(itin1, viagem1, 1))
	}()
	go func() {
		defer wg.Done()
		erros[1] = la.Reservar(itin2, p2.Hex(), viagem2, sigReserva(itin2, viagem2, 2))
	}()
	wg.Wait()
	ok(erros[0])
	ok(erros[1])
	if s, _ := lc.Saldo(p1.Hex()); s != 50 { // lido no nó C
		t.Fatalf("saldo do passageiro 1 = %v, esperado 50", s)
	}
	if s, _ := lc.Saldo(p2.Hex()); s != 19.5 {
		t.Fatalf("saldo do passageiro 2 = %v, esperado 19,5", s)
	}

	t.Log("3. Erros traduzidos: recusa do contrato x falha local")
	err = la.Reservar("itin_l3", p2.Hex(), viagem1, sigReserva("itin_l3", viagem1, 2)) // 50 > 19,5
	if !blockchain.EhRecusa(err) || !strings.Contains(err.Error(), "saldo insuficiente") {
		t.Fatalf("esperava recusa por saldo insuficiente, veio: %v", err)
	}
	semConta := []modelos.Trecho{trechoM1}
	semConta[0].MotoristaConta = ""
	if err := la.Reservar("itin_l4", p1.Hex(), semConta, nil); err == nil || blockchain.EhRecusa(err) {
		t.Fatalf("trecho sem conta deveria falhar ANTES de ir à rede, veio: %v", err)
	}

	t.Log("4. Motorista (empresa B) cancela a carona: reembolsa passageiros da empresa A")
	sigCanc, err := blockchain.Assinar(kM1, lb.ChainID, end, blockchain.ConteudoCancelarCarona(blockchain.IDCarona(caronaM1)))
	ok(err)
	ok(lb.CancelarCarona(caronaM1, m1.Hex(), sigCanc))
	for _, it := range []string{itin1, itin2} {
		if e, _ := la.EstadoItinerario(it); e != blockchain.EstadoCancelado {
			t.Fatalf("%s deveria estar cancelado, estado=%d", it, e)
		}
	}
	if s, _ := la.Saldo(p1.Hex()); s != 100 {
		t.Fatalf("passageiro 1 deveria ter recebido tudo de volta: %v", s)
	}
	if s, _ := la.Saldo(p2.Hex()); s != 50 {
		t.Fatalf("passageiro 2 deveria ter recebido tudo de volta: %v", s)
	}
	if err := lb.CancelarCarona(caronaM1, m1.Hex(), sigCanc); !blockchain.EhRecusa(err) {
		t.Fatalf("reaproveitar a autorização deveria ser recusado, veio: %v", err)
	}
	viagem3 := []modelos.Trecho{trechoM1}
	err = la.Reservar("itin_l5", p1.Hex(), viagem3, sigReserva("itin_l5", viagem3, 1))
	if !blockchain.EhRecusa(err) || !strings.Contains(err.Error(), "carona cancelada") {
		t.Fatalf("reserva em carona cancelada deveria ser recusada, veio: %v", err)
	}

	t.Log("5. Reputação lida pelo Ledger")
	r, err := lb.Reputacao(m1.Hex())
	ok(err)
	if r.Avaliacoes != 0 || r.Ocorrencias != 0 { // cancelou com 48h de antecedência: sem ocorrência
		t.Fatalf("reputação inesperada: %+v", r)
	}
}
