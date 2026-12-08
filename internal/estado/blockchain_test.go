package estado

// Testes da integração do estado com a blockchain (Problema 3), usando um livro-razão FALSO
// em memória: verificam a ORDEM das operações e os rollbacks (atomicidade) sem precisar da rede.
// O contrato em si é testado na rede real em internal/blockchain.

import (
	"VaiJunto/internal/modelos"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type ledgerFalso struct {
	mu               sync.Mutex
	registrados      map[string]string // conta -> id
	documentos       map[string]bool
	estados          map[string]uint8 // itinerário -> estado no "contrato"
	trechos          map[string][]modelos.Trecho
	assinaturas      map[string][]byte
	caronas          []string
	falha            error // se != nil, a próxima operação de escrita falha com ele
	creditos         float64
	concluidosSemSig []string
	migrados         []string
}

func novoLedgerFalso() *ledgerFalso {
	return &ledgerFalso{registrados: map[string]string{}, documentos: map[string]bool{}, estados: map[string]uint8{},
		trechos: map[string][]modelos.Trecho{}, assinaturas: map[string][]byte{}}
}

func (l *ledgerFalso) erro() error {
	err := l.falha
	l.falha = nil
	return err
}

func (l *ledgerFalso) RegistrarUsuario(conta, id, tipo, documento string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.erro(); err != nil {
		return err
	}
	if l.documentos[documento] {
		return errors.New("a blockchain recusou a operação: documento ja registrado no consorcio")
	}
	l.documentos[documento] = true
	l.registrados[conta] = id
	return nil
}
func (l *ledgerFalso) EmitirCredito(conta string, reais float64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.creditos += reais
	return l.erro()
}
func (l *ledgerFalso) Reservar(id, passageiro string, trechos []modelos.Trecho, sig []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.erro(); err != nil {
		return err
	}
	l.estados[id] = chainReservado
	l.trechos[id] = trechos
	l.assinaturas[id] = sig
	return nil
}
func (l *ledgerFalso) Concluir(id string, sig []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.erro(); err != nil {
		return err
	}
	if l.estados[id] != chainReservado {
		return errors.New("itinerario nao esta reservado")
	}
	l.estados[id] = chainConcluido
	if sig == nil {
		l.concluidosSemSig = append(l.concluidosSemSig, id)
	}
	return nil
}
func (l *ledgerFalso) CancelarPorPassageiro(id string, sig []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.erro(); err != nil {
		return err
	}
	l.estados[id] = chainCancelado
	return nil
}
func (l *ledgerFalso) CancelarCarona(caronaID, conta string, sig []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.erro(); err != nil {
		return err
	}
	l.caronas = append(l.caronas, caronaID)
	return nil
}
func (l *ledgerFalso) CaronaRealizada(caronaID string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for id, ts := range l.trechos {
		for _, t := range ts {
			if t.CaronaID == caronaID && l.estados[id] == chainConcluido {
				return true, nil
			}
		}
	}
	return false, nil
}

func (l *ledgerFalso) MigrarSeRegistrada(conta, tipo string, sal int64, sig []byte) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.registrados[conta]; ok {
		l.migrados = append(l.migrados, conta)
		return true, nil
	}
	return false, nil
}
func (l *ledgerFalso) EstadoItinerario(id string) (uint8, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.estados[id], nil
}

const (
	contaMot  = "0x626642e5d23457cfd319842959125c2aa80db441"
	contaPass = "0x14de944510cd8908eca5dd30d67dd31c4fddbc19"
)

var sig65 = make([]byte, 65)

// Liga o ledger falso e cadastra um motorista e um passageiro com conta na blockchain
func prepararBlockchainFalsa(t *testing.T) *ledgerFalso {
	t.Helper()
	limpar()
	l := novoLedgerFalso()
	Blockchain = l
	t.Cleanup(func() { Blockchain = nil; limpar() })
	Usuarios.Store("mot", modelos.Usuario{ID: "mot", Nome: "Mot", Tipo: modelos.TipoMotorista, Conta: contaMot})
	Usuarios.Store("pass", modelos.Usuario{ID: "pass", Nome: "Pass", Tipo: modelos.TipoPassageiro, Conta: contaPass})
	return l
}

func TestCadastroComContaNaBlockchain(t *testing.T) {
	l := prepararBlockchainFalsa(t)
	base := modelos.Usuario{ID: "ana", Nome: "Ana", Senha: "1", Tipo: modelos.TipoPassageiro}

	if err := CadastrarUsuario(base); err == nil || !strings.Contains(err.Error(), "conta blockchain") {
		t.Fatalf("cadastro sem conta deveria ser recusado: %v", err)
	}
	semDoc := base
	semDoc.Conta = contaPass
	if err := CadastrarUsuario(semDoc); err == nil || !strings.Contains(err.Error(), "documento") {
		t.Fatalf("cadastro sem documento deveria ser recusado: %v", err)
	}

	ok := semDoc
	ok.Documento = "12345678900"
	if err := CadastrarUsuario(ok); err != nil {
		t.Fatal(err)
	}
	v, _ := Usuarios.Load("ana")
	if u := v.(modelos.Usuario); u.Conta != contaPass || u.Documento != "" {
		t.Fatalf("deveria guardar a conta e NÃO guardar o documento: %+v", u)
	}
	if l.registrados[contaPass] != "ana" {
		t.Fatal("o usuário não foi registrado na blockchain")
	}

	// O mesmo documento em outra conta (ex.: motorista "migrando" para apagar o passado)
	outro := ok
	outro.ID, outro.Conta = "ana2", contaMot
	if err := CadastrarUsuario(outro); err == nil || !strings.Contains(err.Error(), "documento ja registrado") {
		t.Fatalf("documento repetido deveria ser recusado pela rede: %v", err)
	}
	if _, existe := Usuarios.Load("ana2"); existe {
		t.Fatal("recusado na blockchain não pode ficar cadastrado localmente")
	}

	// A mesma conta (carteira) se cadastrando em outra empresa: migra, sem pedir documento novo
	Usuarios.Delete("ana") // simula o servidor de OUTRA empresa, que não conhece a ana
	migrando := modelos.Usuario{ID: "ana", Nome: "Ana", Senha: "1", Tipo: modelos.TipoPassageiro, Conta: contaPass, Migracao: "ab"}
	if err := CadastrarUsuario(migrando); err != nil {
		t.Fatal(err)
	}
	if len(l.migrados) != 1 || l.migrados[0] != contaPass {
		t.Fatal("a conta existente deveria ser migrada, não registrada de novo")
	}
	v, _ = Usuarios.Load("ana")
	if v.(modelos.Usuario).Migracao != "" {
		t.Fatal("a autorização de migração não deve ser salva")
	}
}

func TestCompraPagaNaBlockchainOuDesfazTudo(t *testing.T) {
	l := prepararBlockchainFalsa(t)
	c := publicar(t, "mot", "fsa", "ssa", 2)
	if trecho(c.ID).MotoristaConta != contaMot {
		t.Fatal("o trecho publicado deve levar a conta do motorista")
	}

	// 1. id inválido: recusado ANTES de mexer no carrinho (as vagas continuam presas)
	if err := ReservarVagasTemporariamente("pass", c.Trechos, false); err != nil {
		t.Fatal(err)
	}
	if err := EfetivarItinerarioAssinado("pass", "xyz", sig65); err == nil {
		t.Fatal("id inválido deveria ser recusado")
	}
	if err := EfetivarItinerarioAssinado("pass", "itin_1", nil); err == nil {
		t.Fatal("sem assinatura deveria ser recusado")
	}
	if _, err := VerCarrinho("pass"); err != nil {
		t.Fatal("o carrinho não pode se perder por um erro de validação")
	}

	// 2. A blockchain recusa o pagamento: nada de itinerário, vaga devolvida (atomicidade)
	l.falha = errors.New("a blockchain recusou a operação: saldo insuficiente")
	err := EfetivarItinerarioAssinado("pass", "itin_1", sig65)
	if err == nil || !strings.Contains(err.Error(), "saldo insuficiente") {
		t.Fatalf("esperava recusa do pagamento: %v", err)
	}
	if n := len(ListarItinerariosPassageiro("pass")); n != 0 {
		t.Fatalf("pagamento recusado não pode gerar itinerário (%d)", n)
	}
	if tr := trecho(c.ID); tr.VagasLivres != 2 || len(tr.Passageiros) != 0 {
		t.Fatalf("a vaga deveria ter voltado: %+v", tr)
	}

	// 3. Pagamento aceito: itinerário com o id escolhido e os trechos oficiais na custódia
	if err := ReservarVagasTemporariamente("pass", c.Trechos, false); err != nil {
		t.Fatal(err)
	}
	if err := EfetivarItinerarioAssinado("pass", "itin_2", sig65); err != nil {
		t.Fatal(err)
	}
	its := ListarItinerariosPassageiro("pass")
	if len(its) != 1 || its[0].ID != "itin_2" {
		t.Fatalf("itinerário deveria ter o id escolhido pelo passageiro: %+v", its)
	}
	if l.estados["itin_2"] != chainReservado || l.trechos["itin_2"][0].MotoristaConta != contaMot {
		t.Fatal("os créditos deveriam estar em custódia com a conta do motorista")
	}
	if err := EfetivarItinerarioAssinado("pass", "itin_2", sig65); err == nil {
		t.Fatal("id de itinerário repetido deveria ser recusado")
	}
}

func TestCancelamentosPassamPelaBlockchain(t *testing.T) {
	l := prepararBlockchainFalsa(t)
	c := publicar(t, "mot", "fsa", "ssa", 2)
	if err := ReservarVagasTemporariamente("pass", c.Trechos, false); err != nil {
		t.Fatal(err)
	}
	if err := EfetivarItinerarioAssinado("pass", "itin_c", sig65); err != nil {
		t.Fatal(err)
	}

	// Rede recusa o cancelamento (ex.: assinatura inválida): a viagem continua valendo
	l.falha = errors.New("a blockchain recusou a operação: assinatura invalida")
	if err := CancelarItinerarioPassageiroAssinado("pass", "itin_c", sig65); err == nil {
		t.Fatal("deveria falhar")
	}
	if len(ListarItinerariosPassageiro("pass")) != 1 || trecho(c.ID).VagasLivres != 1 {
		t.Fatal("cancelamento recusado pela rede não pode devolver a vaga")
	}

	// Viagem já concluída (paga): não se cancela
	l.estados["itin_c"] = chainConcluido
	if err := CancelarItinerarioPassageiroAssinado("pass", "itin_c", sig65); err == nil || !strings.Contains(err.Error(), "concluída") {
		t.Fatalf("viagem paga não pode ser cancelada: %v", err)
	}
	l.estados["itin_c"] = chainReservado

	// Motorista cancela a carona, mas a rede recusa: a carona continua ativa
	l.falha = errors.New("a blockchain recusou a operação: assinatura invalida")
	if _, err := CancelarCaronaPeloMotoristaAssinado("mot", c.ID, sig65); err == nil {
		t.Fatal("deveria falhar")
	}
	if v, ok := Caronas.Load(c.ID); !ok || v.(*RegistroCarona).Cancelada {
		t.Fatal("carona recusada pela rede deveria continuar ativa")
	}

	// Um passageiro já concluiu a viagem nesta carona: ela foi REALIZADA e não pode ser cancelada
	Itinerarios.Store("itin_pago", modelos.Itinerario{ID: "itin_pago", PassageiroID: "pass", Trechos: []modelos.Trecho{trecho(c.ID)}})
	l.estados["itin_pago"] = chainConcluido
	l.trechos["itin_pago"] = []modelos.Trecho{trecho(c.ID)}
	l.falha = nil
	if _, err := CancelarCaronaPeloMotoristaAssinado("mot", c.ID, sig65); err == nil || !strings.Contains(err.Error(), "realizada") {
		t.Fatalf("carona já realizada não pode ser cancelada: %v", err)
	}
	if v, ok := Caronas.Load(c.ID); !ok || v.(*RegistroCarona).Cancelada || len(l.caronas) != 0 {
		t.Fatal("a carona realizada deveria continuar ativa, sem nada enviado à rede")
	}
	if lista := ListarCaronasMotorista("mot"); len(lista) != 1 || !lista[0].Finalizada {
		t.Fatal("a carona realizada deveria aparecer como finalizada para o motorista")
	}

	// Rede de segurança: mesmo que a carona passe (a conclusão ainda não estava na rede
	// quando o cancelamento foi checado), a cascata não apaga a viagem paga do histórico
	delete(l.trechos, "itin_pago")
	defer func() {
		if _, ok := Itinerarios.Load("itin_pago"); !ok {
			t.Error("a cascata apagou uma viagem já concluída e paga")
		}
	}()

	// Agora a rede aceita: reembolso no contrato + cascata local
	afetados, err := CancelarCaronaPeloMotoristaAssinado("mot", c.ID, sig65)
	if err != nil || afetados != 1 || len(l.caronas) != 1 || l.caronas[0] != c.ID {
		t.Fatalf("cancelamento da carona: afetados=%d err=%v caronas=%v", afetados, err, l.caronas)
	}
	if _, ok := Itinerarios.Load("itin_c"); ok {
		t.Fatal("o itinerário deveria ter sido cancelado em cascata")
	}
}

func TestLiberacaoAutomaticaDoPagamento(t *testing.T) {
	l := prepararBlockchainFalsa(t)
	passado := func(horas int) string {
		return time.Now().Add(time.Duration(-horas) * time.Hour).Format(modelos.FormatoDataHora)
	}
	encerrada := modelos.Itinerario{ID: "itin_velho", PassageiroID: "pass",
		Trechos: []modelos.Trecho{{MotoristaID: "mot", HorarioSaida: passado(5), HorarioChegada: passado(3)}}}
	recente := modelos.Itinerario{ID: "itin_recente", PassageiroID: "pass",
		Trechos: []modelos.Trecho{{MotoristaID: "mot", HorarioSaida: passado(1), HorarioChegada: time.Now().Format(modelos.FormatoDataHora)}}}
	Itinerarios.Store(encerrada.ID, encerrada)
	Itinerarios.Store(recente.ID, recente)
	l.estados[encerrada.ID] = chainReservado
	l.estados[recente.ID] = chainReservado

	if n := LiberarViagensEncerradas(); n != 1 {
		t.Fatalf("deveria liberar só a viagem encerrada há mais de 1h, liberou %d", n)
	}
	if l.estados["itin_velho"] != chainConcluido || l.estados["itin_recente"] != chainReservado {
		t.Fatalf("estados: %+v", l.estados)
	}
	if len(l.concluidosSemSig) != 1 {
		t.Fatal("a liberação automática não usa assinatura do passageiro")
	}
	if n := LiberarViagensEncerradas(); n != 0 {
		t.Fatal("não pode liberar duas vezes")
	}
}

func TestTrechoRemotoUsaDadosOficiais(t *testing.T) {
	prepararBlockchainFalsa(t)
	antigoMinha, antigoPrep, antigoOficial := MinhaURL, PrepararReservaRemotaFunc, ObterTrechoRemotoFunc
	t.Cleanup(func() {
		MinhaURL, PrepararReservaRemotaFunc, ObterTrechoRemotoFunc = antigoMinha, antigoPrep, antigoOficial
	})
	MinhaURL = "http://a"
	PrepararReservaRemotaFunc = func(string, string, string, uint64, string) bool { return true }
	ObterTrechoRemotoFunc = func(url, carona, trecho string) (modelos.Trecho, error) {
		return modelos.Trecho{ID: trecho, CaronaID: carona, Valor: 50, MotoristaConta: contaMot,
			Origem: "fsa", Destino: "ssa", HorarioSaida: h(0, "08:00"), HorarioChegada: h(0, "09:00")}, nil
	}

	// O cliente tenta pagar R$ 1 num trecho que custa R$ 50 na empresa dona
	adulterado := modelos.Trecho{ID: "tre_x", CaronaID: "carona_x", Valor: 1, URL_Empresa: "http://b", Origem: "fsa", Destino: "ssa"}
	if err := ReservarVagasTemporariamente("pass", []modelos.Trecho{adulterado}, false); err != nil {
		t.Fatal(err)
	}
	carrinho, _ := VerCarrinho("pass")
	if carrinho[0].Valor != 50 || carrinho[0].MotoristaConta != contaMot || carrinho[0].URL_Empresa != "http://b" {
		t.Fatalf("o carrinho deveria ter os dados oficiais da empresa dona: %+v", carrinho[0])
	}
}

// Bug encontrado no uso manual: o passageiro sem registro/saldo compra um trecho de OUTRA
// empresa, a blockchain recusa o pagamento e o rollback devolvia a vaga DUAS vezes no
// parceiro (o trecho ficava com mais vagas livres do que o carro tem).
func TestRollbackNaoDuplicaVagaRemota(t *testing.T) {
	l := prepararBlockchainFalsa(t)

	// A "empresa parceira" é simulada no mesmo processo: a carona está nos mapas daqui, mas o
	// trecho chega ao passageiro como de outra empresa (URL e id "remotos", para o comprador
	// não travar a carona como se fosse dele), e os hooks do consórcio chamam direto as
	// funções do lado do parceiro (as mesmas que a API REST chama), com o id real
	c := publicar(t, "mot", "fsa", "ssa", 1)
	remoto := trecho(c.ID)
	remoto.URL_Empresa = "http://parceiro"
	remoto.CaronaID = "remota:" + c.ID
	real := func(id string) string { return strings.TrimPrefix(id, "remota:") }
	cancelamentos := 0
	antesEf, antesCa := EfetivarReservaRemotaFunc, CancelarReservaRemotaFunc
	t.Cleanup(func() { EfetivarReservaRemotaFunc, CancelarReservaRemotaFunc = antesEf, antesCa })
	EfetivarReservaRemotaFunc = func(_, caronaID, trechoID, passageiroID string, extras ...string) bool {
		return EfetivarVaga(real(caronaID), trechoID, passageiroID, extras...)
	}
	CancelarReservaRemotaFunc = func(_, caronaID, trechoID string, extras ...string) bool {
		cancelamentos++
		return CancelarVaga(real(caronaID), trechoID, extras...)
	}

	// Fase 1 do 2PC no parceiro + carrinho do passageiro
	if !PrepararVaga(c.ID, remoto.ID, 1, "http://eu") {
		t.Fatal("o parceiro deveria reservar a vaga")
	}
	abrirCarrinhoNovo("pass", []modelos.Trecho{remoto})

	// Fase 2 acontece, mas a blockchain recusa o pagamento: rollback
	l.falha = errors.New("a blockchain recusou a operação: passageiro nao registrado")
	if err := EfetivarItinerarioAssinado("pass", "itin_r", sig65); err == nil {
		t.Fatal("a compra deveria ter sido recusada")
	}
	tr := trecho(c.ID)
	if tr.VagasLivres != 1 || len(tr.Passageiros) != 0 {
		t.Fatalf("o trecho de 1 vaga deveria voltar a ter 1 vaga livre e nenhum passageiro: livres=%d passageiros=%v",
			tr.VagasLivres, tr.Passageiros)
	}
	if cancelamentos != 1 {
		t.Fatalf("o parceiro deveria receber 1 cancelamento, recebeu %d", cancelamentos)
	}

	// Defesa: um cancelamento repetido/atrasado não passa da capacidade do trecho
	CancelarVaga(c.ID, remoto.ID)
	if v := trecho(c.ID).VagasLivres; v != 1 {
		t.Fatalf("cancelamento repetido criou vaga: livres=%d (capacidade 1)", v)
	}
}
