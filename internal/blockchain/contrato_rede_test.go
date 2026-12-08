package blockchain_test

// Teste de integração do contrato VaiJunto.sol na rede REAL do consórcio (3 nós geth).
// Cada empresa envia as suas transações pelo PRÓPRIO nó (A→8545, B→8546, C→8547),
// e as conferências são lidas de nós diferentes de quem escreveu.
//
// Pré-requisito:  docker compose up -d geth-empresa-a geth-empresa-b geth-empresa-c
// Rodar:          go test ./internal/blockchain/ -run TestContratoNaRede -v
// Sem os nós no ar, o teste é pulado (não quebra o `go test ./...`).

import (
	"context"
	"crypto/ecdsa"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"

	"VaiJunto/internal/blockchain"
	"VaiJunto/internal/blockchain/contrato"

	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
)

const dirRede = "../../blockchain"

// Uma empresa do consórcio: conectada ao seu nó e assinando com a sua conta
type empresa struct {
	nome string
	cli  *ethclient.Client
	opts *bind.TransactOpts
	vj   *contrato.VaiJunto
}

type ambiente struct {
	t          *testing.T
	a, b, c    *empresa
	chainID    *big.Int
	enderecoVJ common.Address
}

func conectar(t *testing.T, nome, url string) *empresa {
	cli, err := ethclient.Dial(url)
	if err == nil {
		ctx, cancelar := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancelar()
		_, err = cli.BlockNumber(ctx)
	}
	if err != nil {
		t.Skipf("nó %s (%s) fora do ar: suba a rede com docker compose (%v)", nome, url, err)
	}
	chave, err := blockchain.CarregarContaEmpresa(dirRede, nome)
	if err != nil {
		t.Fatal(err)
	}
	opts, err := blockchain.Transator(cli, chave)
	if err != nil {
		t.Fatal(err)
	}
	return &empresa{nome: nome, cli: cli, opts: opts}
}

// enviar manda a transação sem esperar o bloco (permite mandar várias de uma vez)
func (amb *ambiente) enviar(e *empresa, f func(*bind.TransactOpts) (*types.Transaction, error)) *types.Transaction {
	amb.t.Helper()
	tx, err := f(e.opts)
	if err != nil {
		amb.t.Fatalf("[%s] transação recusada: %v", e.nome, err)
	}
	return tx
}

// esperar aguarda as transações entrarem em bloco, todas com sucesso
func (amb *ambiente) esperar(e *empresa, txs ...*types.Transaction) {
	amb.t.Helper()
	for _, tx := range txs {
		if _, err := blockchain.AguardarTransacao(e.cli, tx); err != nil {
			amb.t.Fatalf("[%s] %v", e.nome, err)
		}
	}
}

func (amb *ambiente) executar(e *empresa, f func(*bind.TransactOpts) (*types.Transaction, error)) {
	amb.t.Helper()
	amb.esperar(e, amb.enviar(e, f))
}

// deveFalhar confere que o CONTRATO recusa a operação com o motivo esperado.
// O geth simula a transação antes de enviar (estimativa de gás) e devolve o "revert".
func (amb *ambiente) deveFalhar(e *empresa, motivo string, f func(*bind.TransactOpts) (*types.Transaction, error)) {
	amb.t.Helper()
	_, err := f(e.opts)
	if err == nil {
		amb.t.Fatalf("[%s] esperava recusa %q, mas a transação foi aceita", e.nome, motivo)
	}
	if !strings.Contains(err.Error(), motivo) {
		amb.t.Fatalf("[%s] esperava recusa %q, veio: %v", e.nome, motivo, err)
	}
	amb.t.Logf("  recusado como esperado: %q", motivo)
}

func (amb *ambiente) assinar(chave *ecdsa.PrivateKey, conteudo [32]byte) []byte {
	amb.t.Helper()
	sig, err := blockchain.Assinar(chave, amb.chainID, amb.enderecoVJ, conteudo)
	if err != nil {
		amb.t.Fatal(err)
	}
	return sig
}

func (amb *ambiente) saldo(e *empresa, conta common.Address) int64 {
	amb.t.Helper()
	s, err := e.vj.SaldoDe(nil, conta)
	if err != nil {
		amb.t.Fatal(err)
	}
	return s.Int64()
}

func (amb *ambiente) conferirSaldo(e *empresa, nome string, conta common.Address, esperado int64) {
	amb.t.Helper()
	if s := amb.saldo(e, conta); s != esperado {
		amb.t.Fatalf("saldo de %s lido no nó %s: %d, esperado %d", nome, e.nome, s, esperado)
	}
}

func novaChave(t *testing.T) (*ecdsa.PrivateKey, common.Address) {
	k, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return k, crypto.PubkeyToAddress(k.PublicKey)
}

func TestContratoNaRede(t *testing.T) {
	amb := &ambiente{t: t}
	amb.a = conectar(t, "empresa_a", "http://localhost:8545")
	amb.b = conectar(t, "empresa_b", "http://localhost:8546")
	amb.c = conectar(t, "empresa_c", "http://localhost:8547")
	amb.chainID, _ = amb.a.cli.ChainID(context.Background())

	// ---- Implantação de um contrato novo (isola este teste de execuções anteriores)
	empresas, _ := blockchain.EnderecosEmpresas(dirRede, "empresa_a", "empresa_b", "empresa_c")
	end, tx, _, err := contrato.DeployVaiJunto(amb.a.opts, amb.a.cli, empresas)
	if err != nil {
		t.Fatal(err)
	}
	amb.esperar(amb.a, tx)
	amb.enderecoVJ = end
	for _, e := range []*empresa{amb.a, amb.b, amb.c} {
		e.vj, _ = contrato.NewVaiJunto(end, e.cli) // cada empresa fala com o contrato pelo seu nó
	}
	t.Logf("contrato de teste em %s", end.Hex())
	a, b, c := amb.a, amb.b, amb.c

	// ---- Usuários: cada um com a SUA chave; cada empresa registra os seus
	kP1, p1 := novaChave(t) // passageiro da empresa A
	kM1, m1 := novaChave(t) // motorista da empresa B
	kM2, m2 := novaChave(t) // motorista da empresa C
	_, outra := novaChave(t)

	t.Log("1. Registro de usuários (cada empresa registra os seus)")
	amb.esperar(a, amb.enviar(a, func(o *bind.TransactOpts) (*types.Transaction, error) {
		return a.vj.RegistrarUsuario(o, p1, "ana", blockchain.TipoPassageiro, blockchain.HashDocumento("111"))
	}))
	amb.esperar(b, amb.enviar(b, func(o *bind.TransactOpts) (*types.Transaction, error) {
		return b.vj.RegistrarUsuario(o, m1, "bruno", blockchain.TipoMotorista, blockchain.HashDocumento("222"))
	}))
	amb.esperar(c, amb.enviar(c, func(o *bind.TransactOpts) (*types.Transaction, error) {
		return c.vj.RegistrarUsuario(o, m2, "carla", blockchain.TipoMotorista, blockchain.HashDocumento("333"))
	}))

	t.Log("2. Créditos: só a empresa do usuário emite")
	amb.deveFalhar(b, "usuario nao pertence a esta empresa", func(o *bind.TransactOpts) (*types.Transaction, error) {
		return b.vj.EmitirCredito(o, p1, big.NewInt(20000))
	})
	amb.executar(a, func(o *bind.TransactOpts) (*types.Transaction, error) {
		return a.vj.EmitirCredito(o, p1, big.NewInt(20000))
	})
	amb.conferirSaldo(c, "passageiro", p1, 20000) // escrito pelo nó A, lido no nó C

	agora := time.Now().Unix()
	// Itinerário de 2 trechos (carona do m1 e depois carona do m2), com saída daqui a `emSegundos`.
	// O id de cada carona depende do horário: itinerários com o mesmo horário compartilham a carona.
	caronaDe := func(motorista string, emSegundos int64) [32]byte {
		return blockchain.IDCarona(fmt.Sprintf("carona_%s_%d", motorista, emSegundos))
	}
	trechos := func(emSegundos int64, v1, v2 int64) []contrato.VaiJuntoTrecho {
		s := uint64(agora + emSegundos)
		return []contrato.VaiJuntoTrecho{
			{Motorista: m1, Carona: caronaDe("m1", emSegundos), Valor: big.NewInt(v1), Saida: s, Chegada: s + 3600},
			{Motorista: m2, Carona: caronaDe("m2", emSegundos), Valor: big.NewInt(v2), Saida: s + 3600, Chegada: s + 7200},
		}
	}
	reservar := func(e *empresa, id [32]byte, tr []contrato.VaiJuntoTrecho, sig []byte) func(*bind.TransactOpts) (*types.Transaction, error) {
		return func(o *bind.TransactOpts) (*types.Transaction, error) { return e.vj.Reservar(o, id, p1, tr, sig) }
	}

	t.Log("3. Reserva com custódia e as tentativas de fraude")
	id1 := blockchain.IDItinerario("itin_1")
	tr1 := trechos(48*3600, 3000, 2000)
	sig1 := amb.assinar(kP1, blockchain.ConteudoReservar(id1, tr1))

	amb.deveFalhar(b, "o pagamento e feito pela empresa do passageiro", reservar(b, id1, tr1, sig1))
	amb.deveFalhar(a, "assinatura invalida", // empresa tenta reservar em nome do passageiro sem a assinatura dele
		reservar(a, id1, tr1, amb.assinar(kM1, blockchain.ConteudoReservar(id1, tr1))))
	adulterado := trechos(48*3600, 3000, 2500) // empresa tenta mudar o valor depois da assinatura
	amb.deveFalhar(a, "assinatura invalida", reservar(a, id1, adulterado, sig1))
	amb.executar(a, reservar(a, id1, tr1, sig1))
	amb.conferirSaldo(b, "passageiro", p1, 15000)
	if cust, _ := b.vj.TotalEmCustodia(nil); cust.Int64() != 5000 {
		t.Fatalf("custódia = %d, esperado 5000", cust)
	}

	t.Log("4. Gasto duplo: o mesmo saldo não paga duas vezes")
	id2 := blockchain.IDItinerario("itin_2")
	tr2 := trechos(48*3600, 10000, 6000) // 16000 > 15000 de saldo
	amb.deveFalhar(a, "saldo insuficiente", reservar(a, id2, tr2, amb.assinar(kP1, blockchain.ConteudoReservar(id2, tr2))))

	t.Log("5. Conclusão: todos os motoristas recebem na MESMA transação")
	amb.deveFalhar(a, "so e possivel avaliar viagens concluidas", func(o *bind.TransactOpts) (*types.Transaction, error) {
		return a.vj.Avaliar(o, id1, big.NewInt(0), p1, 5, "x", amb.assinar(kP1, blockchain.ConteudoAvaliar(id1, 0, 5, "x")))
	})
	amb.deveFalhar(c, "viagem ainda nao concluida", func(o *bind.TransactOpts) (*types.Transaction, error) {
		return c.vj.Concluir(o, id1, nil)
	})
	amb.executar(c, func(o *bind.TransactOpts) (*types.Transaction, error) { // enviada pela empresa C
		return c.vj.Concluir(o, id1, amb.assinar(kP1, blockchain.ConteudoConcluir(id1)))
	})
	amb.conferirSaldo(a, "motorista 1", m1, 3000)
	amb.conferirSaldo(a, "motorista 2", m2, 2000)

	t.Log("6. Avaliações: só quem viajou, uma vez por trecho, sem se passar por outro")
	amb.executar(a, func(o *bind.TransactOpts) (*types.Transaction, error) {
		return a.vj.Avaliar(o, id1, big.NewInt(0), p1, 5, "otimo", amb.assinar(kP1, blockchain.ConteudoAvaliar(id1, 0, 5, "otimo")))
	})
	amb.deveFalhar(a, "registro ja feito para este trecho", func(o *bind.TransactOpts) (*types.Transaction, error) {
		return a.vj.Avaliar(o, id1, big.NewInt(0), p1, 1, "ruim", amb.assinar(kP1, blockchain.ConteudoAvaliar(id1, 0, 1, "ruim")))
	})
	amb.deveFalhar(c, "nao participou deste trecho", func(o *bind.TransactOpts) (*types.Transaction, error) {
		return c.vj.Avaliar(o, id1, big.NewInt(0), m2, 1, "x", amb.assinar(kM2, blockchain.ConteudoAvaliar(id1, 0, 1, "x")))
	})
	amb.deveFalhar(c, "assinatura invalida", func(o *bind.TransactOpts) (*types.Transaction, error) {
		// a empresa C tenta avaliar a própria motorista m2 com nota 5 em nome do passageiro
		return c.vj.Avaliar(o, id1, big.NewInt(1), p1, 5, "x", amb.assinar(kM2, blockchain.ConteudoAvaliar(id1, 1, 5, "x")))
	})
	amb.executar(b, func(o *bind.TransactOpts) (*types.Transaction, error) { // motorista avalia o passageiro
		return b.vj.Avaliar(o, id1, big.NewInt(0), m1, 4, "pontual", amb.assinar(kM1, blockchain.ConteudoAvaliar(id1, 0, 4, "pontual")))
	})
	if r, _ := c.vj.Reputacao(nil, m1); r.MediaX100.Int64() != 500 || r.Avaliacoes.Int64() != 1 {
		t.Fatalf("reputação do motorista 1: %+v", r)
	}
	if r, _ := c.vj.Reputacao(nil, p1); r.MediaX100.Int64() != 400 {
		t.Fatalf("reputação do passageiro: %+v", r)
	}

	t.Log("7. Regras de cancelamento aplicadas pelo contrato (relógio da rede)")
	type caso struct {
		id [32]byte
		tr []contrato.VaiJuntoTrecho
	}
	casos := map[string]caso{}
	for nome, em := range map[string]int64{"48h": 48 * 3600, "2h": 2 * 3600, "10min": 600, "mot30min": 1800, "passada": -4 * 3600} {
		id := blockchain.IDItinerario("itin_" + nome)
		tr := trechos(em, 1000, 1000)
		casos[nome] = caso{id, tr}
	}
	var txs []*types.Transaction
	for _, k := range []string{"48h", "2h", "10min", "mot30min", "passada"} { // várias reservas no mesmo bloco
		cs := casos[k]
		txs = append(txs, amb.enviar(a, reservar(a, cs.id, cs.tr, amb.assinar(kP1, blockchain.ConteudoReservar(cs.id, cs.tr)))))
	}
	amb.esperar(a, txs...)
	amb.conferirSaldo(a, "passageiro", p1, 15000-5*2000)

	cancelarP := func(k string) func(*bind.TransactOpts) (*types.Transaction, error) {
		id := casos[k].id
		return func(o *bind.TransactOpts) (*types.Transaction, error) {
			return a.vj.CancelarPorPassageiro(o, id, amb.assinar(kP1, blockchain.ConteudoCancelar(id)))
		}
	}
	// carona do motorista 1 no itinerário "mot30min": o trecho dele sai em 30 min (cancelamento tardio)
	caronaMot := caronaDe("m1", 1800)
	amb.esperar(a, amb.enviar(a, cancelarP("48h")), amb.enviar(a, cancelarP("2h")), amb.enviar(a, cancelarP("10min")))
	amb.deveFalhar(c, "assinatura invalida", func(o *bind.TransactOpts) (*types.Transaction, error) {
		// a motorista 2 tenta cancelar a carona do motorista 1 em nome dele
		return c.vj.CancelarCarona(o, caronaMot, m1, amb.assinar(kM2, blockchain.ConteudoCancelarCarona(caronaMot)))
	})
	amb.executar(b, func(o *bind.TransactOpts) (*types.Transaction, error) {
		// o motorista 1 (empresa B) cancela a CARONA inteira: o contrato acha e reembolsa os itinerários dela,
		// mesmo sendo de um passageiro da empresa A
		return b.vj.CancelarCarona(o, caronaMot, m1, amb.assinar(kM1, blockchain.ConteudoCancelarCarona(caronaMot)))
	})
	amb.deveFalhar(a, "assinatura invalida", func(o *bind.TransactOpts) (*types.Transaction, error) {
		// a empresa tenta cancelar uma reserva do passageiro sem a autorização dele
		id := casos["passada"].id
		return a.vj.CancelarPorPassageiro(o, id, amb.assinar(kM1, blockchain.ConteudoCancelar(id)))
	})
	// passageiro: 48h volta 2000, 2h volta 1600, 10min volta 1000, motorista cancelou volta 2000
	amb.conferirSaldo(b, "passageiro", p1, 5000+2000+1600+1000+2000)
	amb.conferirSaldo(b, "motorista 1", m1, 3000+200+500)
	amb.conferirSaldo(b, "motorista 2", m2, 2000+200+500)

	t.Log("8. Liberação automática após a chegada + ocorrências")
	idPassada := casos["passada"].id
	amb.executar(b, func(o *bind.TransactOpts) (*types.Transaction, error) { return b.vj.Concluir(o, idPassada, nil) })
	amb.conferirSaldo(c, "motorista 1", m1, 3700+1000)
	amb.executar(b, func(o *bind.TransactOpts) (*types.Transaction, error) {
		return b.vj.RegistrarOcorrencia(o, idPassada, big.NewInt(0), m1, blockchain.OcorrenciaAusenciaEmbarque, "nao apareceu",
			amb.assinar(kM1, blockchain.ConteudoOcorrencia(idPassada, 0, blockchain.OcorrenciaAusenciaEmbarque, "nao apareceu")))
	})
	amb.deveFalhar(a, "apenas o motorista registra ausencia", func(o *bind.TransactOpts) (*types.Transaction, error) {
		return a.vj.RegistrarOcorrencia(o, idPassada, big.NewInt(0), p1, blockchain.OcorrenciaAusenciaEmbarque, "x",
			amb.assinar(kP1, blockchain.ConteudoOcorrencia(idPassada, 0, blockchain.OcorrenciaAusenciaEmbarque, "x")))
	})
	amb.deveFalhar(a, "registrado automaticamente pelo contrato", func(o *bind.TransactOpts) (*types.Transaction, error) {
		return a.vj.RegistrarOcorrencia(o, idPassada, big.NewInt(0), p1, blockchain.OcorrenciaCancelamentoTardio, "x",
			amb.assinar(kP1, blockchain.ConteudoOcorrencia(idPassada, 0, blockchain.OcorrenciaCancelamentoTardio, "x")))
	})
	ocP1, _ := c.vj.OcorrenciasDe(nil, p1) // cancelamento tardio (10min) + ausência
	ocM1, _ := c.vj.OcorrenciasDe(nil, m1) // cancelamento tardio do motorista 1
	ocM2, _ := c.vj.OcorrenciasDe(nil, m2) // nenhuma
	if len(ocP1) != 2 || len(ocM2) != 0 || len(ocM1) != 1 || ocM1[0].Tipo != blockchain.OcorrenciaCancelamentoTardio {
		t.Fatalf("ocorrências: passageiro=%d, motorista1=%+v, motorista2=%d", len(ocP1), ocM1, len(ocM2))
	}

	t.Log("9. Migração: trocar de empresa não apaga o passado")
	amb.deveFalhar(c, "documento ja registrado no consorcio", func(o *bind.TransactOpts) (*types.Transaction, error) {
		return c.vj.RegistrarUsuario(o, outra, "bruno2", blockchain.TipoMotorista, blockchain.HashDocumento("222"))
	})
	empA := a.opts.From
	amb.executar(a, func(o *bind.TransactOpts) (*types.Transaction, error) {
		return a.vj.MigrarUsuario(o, m1, big.NewInt(1), amb.assinar(kM1, blockchain.ConteudoMigrar(empA, big.NewInt(1))))
	})
	if u, _ := c.vj.Usuarios(nil, m1); u.Empresa != empA {
		t.Fatalf("motorista 1 deveria estar na empresa A, está em %s", u.Empresa.Hex())
	}
	if r, _ := c.vj.Reputacao(nil, m1); r.MediaX100.Int64() != 500 {
		t.Fatalf("a reputação deveria acompanhar o motorista: %+v", r)
	}

	t.Log("10. Resgate (repasse ao motorista) registrado e sem replay")
	sigResg := amb.assinar(kM1, blockchain.ConteudoResgatar(big.NewInt(1000), big.NewInt(7)))
	amb.deveFalhar(b, "usuario nao pertence a esta empresa", func(o *bind.TransactOpts) (*types.Transaction, error) {
		return b.vj.Resgatar(o, m1, big.NewInt(1000), big.NewInt(7), sigResg)
	})
	amb.executar(a, func(o *bind.TransactOpts) (*types.Transaction, error) {
		return a.vj.Resgatar(o, m1, big.NewInt(1000), big.NewInt(7), sigResg)
	})
	amb.deveFalhar(a, "autorizacao ja utilizada", func(o *bind.TransactOpts) (*types.Transaction, error) {
		return a.vj.Resgatar(o, m1, big.NewInt(1000), big.NewInt(7), sigResg)
	})

	t.Log("11. Auditoria pelos eventos, lida num nó diferente de quem escreveu")
	var emitido, resgatado int64
	it, err := c.vj.FilterCredito(&bind.FilterOpts{Start: 0}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for it.Next() {
		emitido += it.Event.Valor.Int64()
	}
	itR, _ := c.vj.FilterResgate(&bind.FilterOpts{Start: 0}, nil, nil)
	for itR.Next() {
		resgatado += itR.Event.Valor.Int64()
	}
	soma := amb.saldo(c, p1) + amb.saldo(c, m1) + amb.saldo(c, m2)
	cust, _ := c.vj.TotalEmCustodia(nil)
	t.Logf("  emitido=%d resgatado=%d saldos=%d custodia=%d", emitido, resgatado, soma, cust)
	if soma+cust.Int64() != emitido-resgatado || soma != 19000 {
		t.Fatalf("o dinheiro não fecha: saldos %d + custódia %d != emitido %d - resgatado %d", soma, cust, emitido, resgatado)
	}
}
