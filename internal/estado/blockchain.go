package estado

import (
	"VaiJunto/internal/modelos"
	"VaiJunto/internal/protocolo"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// LivroRazao é o que o estado precisa da blockchain do consórcio (Problema 3).
// A implementação real é *blockchain.Ledger (internal/blockchain), ligada no main do
// servidor. Segue a mesma ideia dos hooks do consórcio (EfetivarReservaRemotaFunc etc.):
// o estado não conhece go-ethereum, e os testes antigos rodam sem rede (Blockchain == nil).
//
// Cada método só retorna depois que a transação entrou em um bloco: erro != nil
// significa que NADA foi gravado na cadeia.
type LivroRazao interface {
	// Vincula a conta (endereço) do usuário a esta empresa; só o hash do documento vai para a rede.
	RegistrarUsuario(conta, id, tipo, documento string) error
	// Créditos comprados pelo usuário nesta empresa.
	EmitirCredito(conta string, reais float64) error
	// Compromete os créditos do passageiro (custódia) com os trechos exatos do itinerário.
	Reservar(itinerarioID, passageiroConta string, trechos []modelos.Trecho, assinatura []byte) error
	// Libera o pagamento a todos os motoristas (assinatura do passageiro, ou nil após o prazo).
	Concluir(itinerarioID string, assinatura []byte) error
	// Cancelamento do passageiro: o contrato aplica devolução/retenção.
	CancelarPorPassageiro(itinerarioID string, assinatura []byte) error
	// Cancelamento da carona pelo motorista: reembolsa todos os itinerários que a usam.
	CancelarCarona(caronaID, motoristaConta string, assinatura []byte) error
	// Estado do itinerário no contrato (0 inexistente, 1 reservado, 2 concluído, 3 cancelado).
	EstadoItinerario(itinerarioID string) (uint8, error)
	// Conta já registrada (usuário vindo de outra empresa): migra com a assinatura dele e
	// devolve true. Conta nova: devolve false.
	MigrarSeRegistrada(conta, tipo string, sal int64, assinatura []byte) (bool, error)
	// Algum passageiro (de qualquer empresa) já concluiu a viagem nesta carona.
	CaronaRealizada(caronaID string) (bool, error)
}

// Blockchain é o livro-razão em uso. nil = desligado (testes e execução sem rede blockchain).
var Blockchain LivroRazao

// ObterTrechoRemotoFunc busca os dados OFICIAIS de um trecho na empresa dona dele.
// Ligado em consorcio.IniciarAPI. nil = confia nos dados recebidos (comportamento antigo).
var ObterTrechoRemotoFunc func(urlEmpresa, caronaID, trechoID string) (modelos.Trecho, error)

// Estados do itinerário no contrato (mesma ordem do enum Estado do VaiJunto.sol)
const (
	chainInexistente uint8 = iota
	chainReservado
	chainConcluido
	chainCancelado
)

var nomesEstadoChain = map[uint8]string{
	chainInexistente: "fora da blockchain", chainReservado: "reservado (créditos em custódia)",
	chainConcluido: "concluído (pago aos motoristas)", chainCancelado: "cancelado",
}

// PrazoLiberacao: depois da última chegada + este prazo, o contrato aceita liberar o pagamento
// sem a assinatura do passageiro (mesmo valor de PRAZO_LIBERACAO no contrato).
var PrazoLiberacao = time.Hour

// contaDoUsuario devolve o endereço blockchain cadastrado para o usuário ("" se não tiver).
func contaDoUsuario(id string) string {
	if valor, ok := Usuarios.Load(id); ok {
		return valor.(modelos.Usuario).Conta
	}
	return ""
}

// contaValida: "0x" + 40 dígitos hexadecimais (sem importar go-ethereum aqui).
func contaValida(conta string) bool {
	if len(conta) != 42 || !strings.HasPrefix(conta, "0x") {
		return false
	}
	_, err := hex.DecodeString(conta[2:])
	return err == nil && conta != "0x0000000000000000000000000000000000000000"
}

// O passageiro escolhe o id do itinerário (precisa dele para assinar antes da compra existir).
func validarIDItinerario(id string) error {
	if !strings.HasPrefix(id, "itin_") || len(id) > 64 || strings.ContainsAny(id, " \t\r\n") {
		return falha(protocolo.StatusRequisicaoInvalida, "id de itinerário inválido (use itin_<número>)")
	}
	if _, existe := Itinerarios.Load(id); existe {
		return falha(protocolo.StatusConflito, "já existe um itinerário com este id")
	}
	return nil
}

// cancelarNaBlockchain cancela o itinerário no contrato, se ele estiver em custódia.
// Itinerário anterior à blockchain (inexistente na rede) segue só o cancelamento local.
func cancelarNaBlockchain(itinerarioID string, assinatura []byte) error {
	if Blockchain == nil {
		return nil
	}
	estadoChain, err := Blockchain.EstadoItinerario(itinerarioID)
	if err != nil {
		return falha(protocolo.StatusErroInterno, "blockchain indisponível: %v", err)
	}
	switch estadoChain {
	case chainConcluido:
		return falha(protocolo.StatusConflito, "esta viagem já foi concluída e paga aos motoristas; não pode ser cancelada")
	case chainReservado:
		if err := Blockchain.CancelarPorPassageiro(itinerarioID, assinatura); err != nil {
			return falha(protocolo.StatusConflito, "%v", err)
		}
		fmt.Printf("[BLOCKCHAIN] Itinerário %s cancelado na rede (devolução/retenção aplicadas pelo contrato)\n", itinerarioID)
	}
	return nil
}

// ComprarCreditos: o usuário comprou créditos na empresa (o pagamento real é simulado).
func ComprarCreditos(usuarioID string, valor float64) error {
	if Blockchain == nil {
		return falha(protocolo.StatusErroInterno, "blockchain desligada neste servidor")
	}
	if valor <= 0 || valor > 10000 {
		return falha(protocolo.StatusRequisicaoInvalida, "valor deve ser entre R$ 0,01 e R$ 10.000,00")
	}
	conta := contaDoUsuario(usuarioID)
	if !contaValida(conta) {
		return falha(protocolo.StatusProibido, "seu cadastro não tem conta na blockchain")
	}
	if err := Blockchain.EmitirCredito(conta, valor); err != nil {
		return falha(protocolo.StatusConflito, "%v", err)
	}
	return nil
}

// ConfirmarViagem: o passageiro confirma que a viagem aconteceu e o contrato paga, numa
// única transação, todos os motoristas (de todas as empresas) dos trechos do itinerário.
func ConfirmarViagem(passageiroID, itinerarioID string, assinatura []byte) error {
	if Blockchain == nil {
		return falha(protocolo.StatusErroInterno, "blockchain desligada neste servidor")
	}
	valor, existe := Itinerarios.Load(itinerarioID)
	if !existe {
		return falha(protocolo.StatusNaoEncontrado, "viagem não encontrada")
	}
	itinerario := valor.(modelos.Itinerario)
	if itinerario.PassageiroID != passageiroID {
		return falha(protocolo.StatusProibido, "esta viagem não pertence a você")
	}
	if err := Blockchain.Concluir(itinerarioID, assinatura); err != nil {
		return falha(protocolo.StatusConflito, "%v", err)
	}
	avisarPagamentoLiberado(itinerario)
	return nil
}

// Avisa os motoristas locais que o pagamento do trecho foi liberado
func avisarPagamentoLiberado(itinerario modelos.Itinerario) {
	for _, pedaco := range pedacosPorCarona(itinerario.Trechos) {
		if pedaco[0].URL_Empresa != "" && pedaco[0].URL_Empresa != MinhaURL {
			continue // motorista de outra empresa: o saldo dele está na blockchain
		}
		notificar(pedaco[0].MotoristaID, "Pagamento liberado pela blockchain: R$ %.2f pela viagem de %s (%s).",
			modelos.ValorTotal(pedaco), nomeUsuario(itinerario.PassageiroID), descreverTrechos(pedaco))
	}
	salvarNotificacoes()
}

// ListarItinerariosComEstado devolve as viagens do passageiro com o estado lido do contrato.
func ListarItinerariosComEstado(passageiroID string) []modelos.Itinerario {
	lista := ListarItinerariosPassageiro(passageiroID)
	if Blockchain == nil {
		for i := range lista { // sem blockchain: finalizada = a chegada já passou
			n := len(lista[i].Trechos)
			lista[i].Finalizada = lista[i].Trechos[n-1].HorarioChegada <= agora()
		}
		return lista
	}
	for i := range lista {
		if e, err := Blockchain.EstadoItinerario(lista[i].ID); err == nil {
			lista[i].EstadoBlockchain = nomesEstadoChain[e]
			lista[i].Finalizada = e == chainConcluido
		} else {
			lista[i].EstadoBlockchain = "blockchain indisponível"
		}
	}
	return lista
}

// IniciarLiberacaoAutomatica: periodicamente, libera o pagamento das viagens desta empresa que
// já terminaram há mais de PrazoLiberacao e que o passageiro não confirmou. Assim o motorista
// recebe mesmo que o passageiro "esqueça". Cada empresa cuida das suas viagens: não há
// processo central (e qualquer participante poderia fazer o mesmo, o contrato permite).
func IniciarLiberacaoAutomatica(intervalo time.Duration) {
	for range time.Tick(intervalo) {
		LiberarViagensEncerradas()
	}
}

// LiberarViagensEncerradas faz uma rodada da liberação automática. Devolve quantas liberou.
func LiberarViagensEncerradas() int {
	if Blockchain == nil {
		return 0
	}
	// 1 min de folga: o relógio do bloco pode estar um pouco atrás do servidor
	limite := time.Now().Add(-PrazoLiberacao - time.Minute).Format(modelos.FormatoDataHora)

	var encerradas []modelos.Itinerario
	Itinerarios.Range(func(_, valor any) bool {
		it := valor.(modelos.Itinerario)
		if n := len(it.Trechos); n > 0 && it.Trechos[n-1].HorarioChegada <= limite {
			encerradas = append(encerradas, it)
		}
		return true
	})

	liberadas := 0
	for _, it := range encerradas {
		if e, err := Blockchain.EstadoItinerario(it.ID); err != nil || e != chainReservado {
			continue
		}
		if err := Blockchain.Concluir(it.ID, nil); err != nil {
			fmt.Printf("[BLOCKCHAIN] Liberação automática de %s falhou: %v\n", it.ID, err)
			continue
		}
		liberadas++
		fmt.Printf("[BLOCKCHAIN] Pagamento do itinerário %s liberado automaticamente (viagem encerrada)\n", it.ID)
		notificar(it.PassageiroID, "Sua viagem %s terminou e o pagamento foi liberado aos motoristas.", descreverTrechos(it.Trechos))
		avisarPagamentoLiberado(it)
	}
	return liberadas
}

// TrechoOficialLocal devolve os dados oficiais de um trecho desta empresa (para os parceiros).
func TrechoOficialLocal(caronaID, trechoID string) (modelos.Trecho, bool) {
	valor, existe := Caronas.Load(caronaID)
	if !existe {
		return modelos.Trecho{}, false
	}
	reg := valor.(*RegistroCarona)
	reg.Lock()
	defer reg.Unlock()
	if reg.Cancelada {
		return modelos.Trecho{}, false
	}
	for _, t := range reg.Dados.Trechos {
		if t.ID == trechoID {
			t.Passageiros = nil
			t.URL_Empresa = MinhaURL
			return t, true
		}
	}
	return modelos.Trecho{}, false
}

// hexParaBytes converte uma assinatura em hex (nil se inválida).
func hexParaBytes(h string) []byte {
	b, err := hex.DecodeString(strings.TrimPrefix(h, "0x"))
	if err != nil {
		return nil
	}
	return b
}

// viagemJaPaga: o itinerário já foi concluído (pago aos motoristas) na blockchain.
// O cancelamento em cascata de uma carona não pode apagar essas viagens do histórico local.
func viagemJaPaga(itinerarioID string) bool {
	if Blockchain == nil {
		return false
	}
	e, err := Blockchain.EstadoItinerario(itinerarioID)
	return err == nil && e == chainConcluido
}

// caronaFinalizada: a carona já aconteceu. A chegada do último trecho já passou, ou algum
// passageiro (de qualquer empresa) já confirmou a viagem e o pagamento foi liberado na rede.
func caronaFinalizada(c modelos.Carona) bool {
	if n := len(c.Trechos); n > 0 && c.Trechos[n-1].HorarioChegada <= agora() {
		return true
	}
	if Blockchain == nil {
		return false
	}
	realizada, err := Blockchain.CaronaRealizada(c.ID)
	return err == nil && realizada
}

// UsuarioDaConta encontra o usuário desta empresa dono do endereço blockchain.
func UsuarioDaConta(conta string) (modelos.Usuario, bool) {
	var achado modelos.Usuario
	Usuarios.Range(func(_, valor any) bool {
		u := valor.(modelos.Usuario)
		if u.Conta != "" && strings.EqualFold(u.Conta, conta) {
			achado = u
			return false
		}
		return true
	})
	return achado, achado.ID != ""
}

// NotificarAvaliacao avisa, na central de notificações, o usuário desta empresa que acabou
// de ser avaliado (a avaliação foi lida da blockchain). Devolve false se a conta não é daqui.
func NotificarAvaliacao(contaAvaliado, avaliador string, nota uint8, comentario, viagem string) bool {
	u, ok := UsuarioDaConta(contaAvaliado)
	if !ok {
		return false
	}
	texto := fmt.Sprintf("Você foi avaliado por %s: nota %d de 5", nomeUsuario(avaliador), nota)
	if comentario != "" {
		texto += fmt.Sprintf(" (\"%s\")", comentario)
	}
	if viagem != "" {
		texto += " na viagem " + viagem
	}
	notificar(u.ID, "%s. Veja na central de avaliações.", texto)
	salvarNotificacoes()
	return true
}
