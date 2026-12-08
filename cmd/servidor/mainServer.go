package main

import (
	"VaiJunto/internal/blockchain"
	"VaiJunto/internal/consorcio"
	"VaiJunto/internal/estado"
	"VaiJunto/internal/modelos"
	"VaiJunto/internal/protocolo"
	"bufio"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
	_ "time/tzdata" // fuso horário embutido
)

const (
	// Conexão sem nenhuma mensagem por esse tempo é encerrada (libera a goroutine)
	tempoOcioso = 30 * time.Minute
	// Prazo para entregar uma resposta (cliente que parou de ler não prende o servidor)
	prazoEscrita = 10 * time.Second
)

// Estado de cada conexão: quem fez login nela. Cada conexão tem a sua goroutine,
// então a sessão não é compartilhada e não precisa de trava.
type sessao struct {
	usuario *modelos.Usuario
}

func (s *sessao) descricao() string {
	if s.usuario == nil {
		return "sem login"
	}
	return s.usuario.Tipo + " " + s.usuario.ID
}

// Perfil exigido por ação: "" = pública, "logado" = qualquer usuário logado.
// Ações fora deste mapa não existem no protocolo.
var perfilExigido = map[string]string{
	"CADASTRAR": "",
	"LOGIN":     "",
	"LOGOUT":    "logado",

	"PUBLICAR_CARONA":             modelos.TipoMotorista,
	"CONSULTAR_VIAGENS_MOTORISTA": modelos.TipoMotorista,
	"CANCELAR_CARONA":             modelos.TipoMotorista,

	"BUSCAR_ITINERARIOS":           modelos.TipoPassageiro,
	"ADICIONAR_CARRINHO":           modelos.TipoPassageiro,
	"VER_CARRINHO":                 modelos.TipoPassageiro,
	"EFETIVAR_ITINERARIO":          modelos.TipoPassageiro,
	"CONSULTAR_VIAGENS_PASSAGEIRO": modelos.TipoPassageiro,
	"CANCELAR_ITINERARIO":          modelos.TipoPassageiro,

	"CONTAR_NOTIFICACOES": "logado",
	"ABRIR_NOTIFICACOES":  "logado",

	// Blockchain (Problema 3)
	"INFO_BLOCKCHAIN":             "",
	"CONSULTAR_CARTEIRA":          "logado",
	"CONSULTAR_REPUTACAO":         "logado",
	"COMPRAR_CREDITOS":            modelos.TipoPassageiro,
	"CONFIRMAR_VIAGEM":            modelos.TipoPassageiro,
	"AVALIAR":                     "logado",
	"REGISTRAR_OCORRENCIA":        "logado",
	"LOCALIZAR_VIAGEM_PASSAGEIRO": modelos.TipoMotorista,
	"LISTAR_AVALIAVEIS":           "logado",
	"CENTRAL_AVALIACOES":          "logado",
}

func main() {
	if pasta := os.Getenv("VAIJUNTO_DADOS"); pasta != "" {
		_ = os.MkdirAll(pasta, 0755)
	}

	errCaronas := estado.CarregarSyncMap(&estado.Caronas, estado.ArquivoCaronas, func(c modelos.Carona) any {
		return &estado.RegistroCarona{Dados: c}
	})
	errUsuarios := estado.CarregarSyncMap(&estado.Usuarios, estado.ArquivoUsuarios, func(u modelos.Usuario) any {
		return u
	})
	errItin := estado.CarregarSyncMap(&estado.Itinerarios, estado.ArquivoItinerarios, func(i modelos.Itinerario) any {
		return i
	})
	errNotif := estado.CarregarSyncMap(&estado.Notificacoes, estado.ArquivoNotificacoes, func(l []modelos.Notificacao) any {
		return &estado.RegistroNotificacoes{Lista: l}
	})
	// Subir com dados pela metade e depois salvar por cima apagaria o que não foi lido
	for _, err := range []error{errCaronas, errUsuarios, errItin, errNotif} {
		if err != nil {
			fmt.Printf(" ERRO AO CARREGAR OS DADOS: %v\n", err)
			os.Exit(1)
		}
	}

	// Deixa vagas e listas de embarque coerentes antes de aceitar conexões
	estado.ReconciliarEstado()

	// Livro-razão do consórcio (Problema 3): conecta ao nó blockchain DESTA empresa
	ledger = conectarBlockchain()

	// Tempo que as vagas ficam presas no carrinho (ex.: VAIJUNTO_TEMPO_RESERVA=30s)
	if valor := os.Getenv("VAIJUNTO_TEMPO_RESERVA"); valor != "" {
		if duracao, err := time.ParseDuration(valor); err == nil && duracao > 0 {
			estado.TempoReservaCarrinho = duracao
		} else {
			fmt.Printf("[AVISO] VAIJUNTO_TEMPO_RESERVA inválido (%q), usando %v\n", valor, estado.TempoReservaCarrinho)
		}
	}
	fmt.Printf("[SISTEMA] Tempo de reserva do carrinho: %v\n", estado.TempoReservaCarrinho)

	//NOVA PORTA PARA A API
	portaREST := os.Getenv("PORTA_REST")
	if portaREST == "" {
		portaREST = "8082"
	}
	go consorcio.IniciarAPI(portaREST)

	porta := os.Getenv("PORTA")
	if porta == "" {
		porta = "8081"
	}

	listener, err := net.Listen("tcp", ":"+porta)
	if err != nil {
		fmt.Println("Erro ao iniciar servidor:", err)
		return
	}
	fmt.Printf("Servidor rodando na porta %s...\n", porta)

	for {
		conn, err := listener.Accept()
		if err != nil {
			fmt.Println("[CONEXÃO] Erro ao aceitar conexão:", err)
			continue
		}
		go tratarConexao(conn) // uma goroutine por cliente
	}
}

func tratarConexao(conn net.Conn) {
	defer conn.Close()

	endereco := conn.RemoteAddr().String()
	fmt.Printf("[CONEXÃO] Cliente conectado: %s\n", endereco)

	var s sessao
	leitor := bufio.NewReader(conn)

	for {
		conn.SetReadDeadline(time.Now().Add(tempoOcioso))
		dados, err := protocolo.LerMensagem(leitor) //le o que veio da requisicao do cliente

		if err != nil {
			var erroRede net.Error
			switch {
			case errors.Is(err, protocolo.ErrMensagemGrande):
				// Não dá para achar o início da próxima mensagem: responde e encerra
				protocolo.EnviarMensagem(conn, erroResposta(protocolo.StatusMensagemGrande, err.Error()), prazoEscrita)
				fmt.Printf("[CONEXÃO] %s enviou uma mensagem grande demais\n", endereco)
			case errors.As(err, &erroRede) && erroRede.Timeout():
				fmt.Printf("[CONEXÃO] %s encerrado por inatividade\n", endereco)
			}
			// EOF ou conexão resetada: o cliente saiu (normal ou abruptamente).
			// Um carrinho pendente dele expira sozinho pelo cronômetro.
			fmt.Printf("[CONEXÃO] Cliente desconectado: %s (%s)\n", endereco, s.descricao())
			return
		}

		if len(dados) <= 1 { // linha vazia
			continue
		}

		resposta := processarRequisicao(&s, dados)

		if err := protocolo.EnviarMensagem(conn, resposta, prazoEscrita); err != nil {
			fmt.Printf("[CONEXÃO] Falha ao responder %s: %v\n", endereco, err)
			return
		}
	}
}

func erroResposta(status int, mensagem string) protocolo.MensagemResposta {
	return protocolo.MensagemResposta{Status: status, Mensagem: mensagem}
}

// Resposta de erro com o status que a regra de negócio indicou
func respostaDoErro(err error, padrao int) protocolo.MensagemResposta {
	return erroResposta(estado.StatusDoErro(err, padrao), err.Error())
}

// Converte o payload cru na struct esperada pela ação
func decodificar(payload json.RawMessage, destino any) error {
	if len(payload) == 0 || string(payload) == "null" {
		return errors.New("payload ausente")
	}
	if err := json.Unmarshal(payload, destino); err != nil {
		return errors.New("payload com formato inválido para esta ação")
	}
	return nil
}

func processarRequisicao(s *sessao, dados []byte) (resposta protocolo.MensagemResposta) {
	// Última linha de defesa: um erro inesperado derruba só esta requisição, nunca o servidor
	defer func() {
		if r := recover(); r != nil {
			fmt.Printf("[ERRO] Pânico ao processar requisição: %v\n", r)
			resposta = erroResposta(protocolo.StatusErroInterno, "erro interno ao processar a requisição")
		}
	}()

	var req protocolo.RequisicaoRecebida //converte o json para a struct do protocolo
	if err := json.Unmarshal(dados, &req); err != nil {
		return erroResposta(protocolo.StatusRequisicaoInvalida, "mensagem malformada: JSON inválido")
	}

	perfil, existe := perfilExigido[req.Acao]
	if !existe {
		return erroResposta(protocolo.StatusRequisicaoInvalida, "Ação desconhecida: "+req.Acao)
	}
	if perfil != "" {
		if s.usuario == nil {
			return erroResposta(protocolo.StatusNaoAutenticado, "faça login para usar esta ação")
		}
		if perfil != "logado" && s.usuario.Tipo != perfil {
			return erroResposta(protocolo.StatusProibido, "ação permitida apenas para "+perfil)
		}
	}

	// A partir daqui, o ID de quem pede vem SEMPRE da sessão, nunca do payload
	switch req.Acao {
	case "CADASTRAR":
		var usuarioRecebido modelos.Usuario
		if err := decodificar(req.Payload, &usuarioRecebido); err != nil {
			return erroResposta(protocolo.StatusRequisicaoInvalida, err.Error())
		}
		if err := estado.CadastrarUsuario(usuarioRecebido); err != nil { //passa para a função os dados vindo do json
			return respostaDoErro(err, protocolo.StatusRequisicaoInvalida)
		}
		fmt.Printf("Novo %s cadastrado: %s\n", usuarioRecebido.Tipo, usuarioRecebido.ID)
		return protocolo.MensagemResposta{Status: protocolo.StatusCriado, Mensagem: "Usuário cadastrado com sucesso"}

	case "LOGIN":
		var usuarioRecebido modelos.Usuario
		if err := decodificar(req.Payload, &usuarioRecebido); err != nil {
			return erroResposta(protocolo.StatusRequisicaoInvalida, err.Error())
		}
		usuarioLogado, err := estado.ValidarLogin(usuarioRecebido.ID, usuarioRecebido.Senha, usuarioRecebido.Tipo)
		if err != nil {
			return respostaDoErro(err, protocolo.StatusNaoAutenticado)
		}
		s.usuario = &usuarioLogado // a conexão passa a ser deste usuário
		fmt.Printf("Login bem-sucedido: %s\n", usuarioLogado.ID)
		return protocolo.MensagemResposta{Status: protocolo.StatusOK, Mensagem: "Bem-Vindo " + usuarioLogado.Nome, Payload: usuarioLogado}

	case "LOGOUT":
		s.usuario = nil
		return protocolo.MensagemResposta{Status: protocolo.StatusOK, Mensagem: "Sessão encerrada"}

	case "PUBLICAR_CARONA":
		var caronaRecebida modelos.Carona
		if err := decodificar(req.Payload, &caronaRecebida); err != nil {
			return erroResposta(protocolo.StatusRequisicaoInvalida, err.Error())
		}
		carona, err := estado.PublicarCarona(s.usuario.ID, caronaRecebida)
		if err != nil {
			return respostaDoErro(err, protocolo.StatusRequisicaoInvalida)
		}
		return protocolo.MensagemResposta{Status: protocolo.StatusCriado, Mensagem: "Carona publicada com sucesso!", Payload: carona}

	case "CONSULTAR_VIAGENS_MOTORISTA":
		caronas := estado.ListarCaronasMotorista(s.usuario.ID)
		if len(caronas) == 0 {
			return erroResposta(protocolo.StatusNaoEncontrado, "Você ainda não publicou nenhuma carona.")
		}
		return protocolo.MensagemResposta{Status: protocolo.StatusOK, Mensagem: "Caronas encontradas", Payload: caronas}

	case "CANCELAR_CARONA":
		var pedido modelos.CancelamentoPayload
		if err := decodificar(req.Payload, &pedido); err != nil || pedido.ViagemID == "" {
			return erroResposta(protocolo.StatusRequisicaoInvalida, "informe o viagem_id da carona")
		}
		afetados, err := estado.CancelarCaronaPeloMotoristaAssinado(s.usuario.ID, pedido.ViagemID, hexParaBytes(pedido.Assinatura))
		if err != nil {
			return respostaDoErro(err, protocolo.StatusRequisicaoInvalida)
		}
		fmt.Printf("Motorista %s cancelou a carona %s (%d itinerários afetados)\n", s.usuario.ID, pedido.ViagemID, afetados)
		return protocolo.MensagemResposta{
			Status:   protocolo.StatusOK,
			Mensagem: fmt.Sprintf(" Carona cancelada! %d viagem(ns) de passageiros foram canceladas.", afetados),
			Payload:  map[string]int{"itinerarios_cancelados": afetados},
		}

	//Busca os itinerários possíveis (diretos ou com baldeação)
	case "BUSCAR_ITINERARIOS":
		var filtro modelos.FiltroBusca
		if err := decodificar(req.Payload, &filtro); err != nil {
			return erroResposta(protocolo.StatusRequisicaoInvalida, err.Error())
		}
		itinerarios, err := estado.BuscarItinerarios(filtro)
		if err != nil {
			return respostaDoErro(err, protocolo.StatusRequisicaoInvalida)
		}
		if len(itinerarios) == 0 {
			return erroResposta(protocolo.StatusNaoEncontrado, "Nenhum itinerário com vagas encontrado.")
		}
		return protocolo.MensagemResposta{
			Status:   protocolo.StatusOK,
			Mensagem: fmt.Sprintf("%d itinerário(s) encontrado(s)", len(itinerarios)),
			Payload:  itinerarios,
		}

	case "ADICIONAR_CARRINHO":
		var carrinhoReq modelos.CarrinhoPayload
		if err := decodificar(req.Payload, &carrinhoReq); err != nil {
			return erroResposta(protocolo.StatusRequisicaoInvalida, err.Error())
		}
		err := estado.ReservarVagasTemporariamente(s.usuario.ID, carrinhoReq.Trechos, carrinhoReq.Continuacao)
		if err != nil {
			return respostaDoErro(err, protocolo.StatusConflito)
		}
		return protocolo.MensagemResposta{
			Status: protocolo.StatusOK,
			Mensagem: fmt.Sprintf("Vaga reservada! Você tem %.0f segundos para escolher o próximo trecho ou confirmar a compra.",
				estado.TempoReservaCarrinho.Seconds()),
		}

	case "VER_CARRINHO":
		trechos, err := estado.VerCarrinho(s.usuario.ID)
		if err != nil {
			return respostaDoErro(err, protocolo.StatusNaoEncontrado)
		}
		return protocolo.MensagemResposta{Status: protocolo.StatusOK, Mensagem: "Carrinho recuperado", Payload: trechos}

	case "EFETIVAR_ITINERARIO":
		var pedido modelos.EfetivarPayload
		_ = decodificar(req.Payload, &pedido) // sem blockchain o payload pode vir vazio
		if err := estado.EfetivarItinerarioAssinado(s.usuario.ID, pedido.ItinerarioID, hexParaBytes(pedido.Assinatura)); err != nil {
			return respostaDoErro(err, protocolo.StatusConflito)
		}
		return protocolo.MensagemResposta{Status: protocolo.StatusOK, Mensagem: " Compra confirmada com sucesso! Passagens emitidas."}

	case "CONSULTAR_VIAGENS_PASSAGEIRO":
		itinerarios := estado.ListarItinerariosComEstado(s.usuario.ID)
		if len(itinerarios) == 0 {
			return erroResposta(protocolo.StatusNaoEncontrado, "Você ainda não possui viagens confirmadas.")
		}
		return protocolo.MensagemResposta{Status: protocolo.StatusOK, Mensagem: "Viagens encontradas", Payload: itinerarios}

	case "CONTAR_NOTIFICACOES":
		return protocolo.MensagemResposta{
			Status:   protocolo.StatusOK,
			Mensagem: "Notificações não lidas",
			Payload:  map[string]int{"nao_lidas": estado.ContarNotificacoesNaoLidas(s.usuario.ID)},
		}

	case "ABRIR_NOTIFICACOES":
		notificacoes := estado.AbrirNotificacoes(s.usuario.ID)
		mensagem := fmt.Sprintf("%d notificação(ões)", len(notificacoes))
		return protocolo.MensagemResposta{Status: protocolo.StatusOK, Mensagem: mensagem, Payload: notificacoes}

	case "CANCELAR_ITINERARIO":
		var pedido modelos.CancelamentoPayload
		if err := decodificar(req.Payload, &pedido); err != nil || pedido.ViagemID == "" {
			return erroResposta(protocolo.StatusRequisicaoInvalida, "informe o viagem_id do itinerário")
		}
		if err := estado.CancelarItinerarioPassageiroAssinado(s.usuario.ID, pedido.ViagemID, hexParaBytes(pedido.Assinatura)); err != nil {
			return respostaDoErro(err, protocolo.StatusRequisicaoInvalida)
		}
		fmt.Printf("Passageiro %s cancelou o itinerário %s\n", s.usuario.ID, pedido.ViagemID)
		return protocolo.MensagemResposta{Status: protocolo.StatusOK, Mensagem: "Viagem cancelada! As vagas foram devolvidas aos motoristas."}

	default:
		return processarBlockchain(s, req)
	}
}

// Ledger desta empresa (nil = blockchain desligada). Garante em tempo de compilação que
// *blockchain.Ledger cumpre a interface que o estado espera.
var ledger *blockchain.Ledger
var _ estado.LivroRazao = (*blockchain.Ledger)(nil)

// conectarBlockchain liga o servidor ao nó geth da própria empresa.
//
//	BLOCKCHAIN_RPC  nó desta empresa (ex.: http://geth-empresa-a:8545); vazio = desligada
//	BLOCKCHAIN_DIR  pasta da rede (nos/ e contrato/endereco.txt); padrão: blockchain
//	ID_EMPRESA      empresa_a | empresa_b | empresa_c (escolhe a conta que assina)
//
// O nó pode demorar a subir junto com o compose: tenta por até 60 s. Se a blockchain foi
// configurada e não conecta, o servidor NÃO sobe. Rodar sem o livro-razão em silêncio
// deixaria pagamentos e reputação fora da rede.
func conectarBlockchain() *blockchain.Ledger {
	rpc := os.Getenv("BLOCKCHAIN_RPC")
	if rpc == "" {
		fmt.Println("[BLOCKCHAIN] Desligada (BLOCKCHAIN_RPC não definido)")
		return nil
	}
	dir := os.Getenv("BLOCKCHAIN_DIR")
	if dir == "" {
		dir = "blockchain"
	}
	empresa := os.Getenv("ID_EMPRESA")

	var ultimoErro error
	for tentativa := 1; tentativa <= 30; tentativa++ {
		l, err := blockchain.Conectar(rpc, dir, empresa)
		if err == nil {
			estado.Blockchain = l
			go estado.IniciarLiberacaoAutomatica(time.Minute) // paga motoristas de viagens já encerradas
			ledger = l
			go avisarAvaliacoes() // notifica os clientes daqui que forem avaliados
			fmt.Printf("[BLOCKCHAIN] Conectado ao nó %s | contrato %s | conta da empresa %s\n",
				rpc, l.Contrato.Hex(), l.Empresa.Hex())
			return l
		}
		ultimoErro = err
		time.Sleep(2 * time.Second)
	}
	fmt.Printf(" ERRO: não foi possível conectar à blockchain: %v\n", ultimoErro)
	os.Exit(1)
	return nil
}

// hexParaBytes converte a assinatura enviada pelo cliente (hex) em bytes (nil se inválida).
func hexParaBytes(h string) []byte {
	b, err := hex.DecodeString(strings.TrimPrefix(h, "0x"))
	if err != nil {
		return nil
	}
	return b
}

// processarBlockchain trata as ações do Problema 3 que não passam pelo estado do servidor
// (saldo, reputação, avaliações): vão direto ao Ledger, isto é, ao nó desta empresa.
func processarBlockchain(s *sessao, req protocolo.RequisicaoRecebida) protocolo.MensagemResposta {
	if ledger == nil {
		return erroResposta(protocolo.StatusErroInterno, "blockchain desligada neste servidor")
	}
	ok := func(mensagem string, payload any) protocolo.MensagemResposta {
		return protocolo.MensagemResposta{Status: protocolo.StatusOK, Mensagem: mensagem, Payload: payload}
	}
	recusa := func(err error) protocolo.MensagemResposta {
		return erroResposta(protocolo.StatusConflito, err.Error())
	}

	switch req.Acao {
	case "INFO_BLOCKCHAIN":
		return ok("Dados da rede", modelos.InfoBlockchain{
			ChainID: ledger.ChainID.Int64(), Contrato: ledger.Contrato.Hex(), Empresa: ledger.Empresa.Hex()})

	case "CONSULTAR_CARTEIRA", "CONSULTAR_REPUTACAO":
		conta := s.usuario.Conta
		if req.Acao == "CONSULTAR_REPUTACAO" { // reputação de outra conta (ex.: motorista de um trecho)
			var pedido struct {
				Conta string `json:"conta"`
			}
			_ = decodificar(req.Payload, &pedido)
			conta = pedido.Conta
		}
		if !blockchain.ContaValida(conta) {
			return erroResposta(protocolo.StatusRequisicaoInvalida, "conta sem registro na blockchain")
		}
		saldo, err := ledger.Saldo(conta)
		if err != nil {
			return recusa(err)
		}
		rep, err := ledger.Reputacao(conta)
		if err != nil {
			return recusa(err)
		}
		return ok("Dados lidos da blockchain", modelos.Carteira{Conta: conta, Saldo: saldo,
			Media: rep.Media, Avaliacoes: rep.Avaliacoes, Ocorrencias: rep.Ocorrencias})

	case "COMPRAR_CREDITOS":
		var pedido modelos.CreditoPayload
		if err := decodificar(req.Payload, &pedido); err != nil {
			return erroResposta(protocolo.StatusRequisicaoInvalida, err.Error())
		}
		if err := estado.ComprarCreditos(s.usuario.ID, pedido.Valor); err != nil {
			return respostaDoErro(err, protocolo.StatusConflito)
		}
		return ok(fmt.Sprintf("R$ %.2f em créditos registrados na blockchain", pedido.Valor), nil)

	case "CONFIRMAR_VIAGEM":
		var pedido modelos.CancelamentoPayload // mesmo formato: viagem_id + assinatura
		if err := decodificar(req.Payload, &pedido); err != nil || pedido.ViagemID == "" {
			return erroResposta(protocolo.StatusRequisicaoInvalida, "informe o viagem_id")
		}
		if err := estado.ConfirmarViagem(s.usuario.ID, pedido.ViagemID, hexParaBytes(pedido.Assinatura)); err != nil {
			return respostaDoErro(err, protocolo.StatusConflito)
		}
		return ok("Viagem confirmada! O pagamento foi liberado a todos os motoristas pela blockchain.", nil)

	case "LOCALIZAR_VIAGEM_PASSAGEIRO":
		var pedido modelos.LocalizarPayload
		if err := decodificar(req.Payload, &pedido); err != nil {
			return erroResposta(protocolo.StatusRequisicaoInvalida, err.Error())
		}
		id, indice, err := ledger.LocalizarViagem(pedido.CaronaID, pedido.PassageiroID)
		if err != nil {
			return erroResposta(protocolo.StatusNaoEncontrado, err.Error())
		}
		return ok("Viagem localizada na blockchain", modelos.LocalizacaoViagem{Itinerario: hex.EncodeToString(id[:]), Indice: indice})

	case "LISTAR_AVALIAVEIS":
		itens, err := listarAvaliaveis(s.usuario)
		if err != nil {
			return recusa(err)
		}
		if len(itens) == 0 {
			return erroResposta(protocolo.StatusNaoEncontrado, "Você ainda não tem viagens para avaliar.")
		}
		return ok("Viagens lidas da blockchain", itens)

	case "CENTRAL_AVALIACOES":
		central, err := centralAvaliacoes(s.usuario)
		if err != nil {
			return recusa(err)
		}
		return ok("Avaliações lidas da blockchain", central)

	case "AVALIAR", "REGISTRAR_OCORRENCIA":
		var pedido modelos.ReputacaoPayload
		if err := decodificar(req.Payload, &pedido); err != nil {
			return erroResposta(protocolo.StatusRequisicaoInvalida, err.Error())
		}
		var id [32]byte
		if pedido.ViagemID != "" {
			id = blockchain.IDItinerario(pedido.ViagemID)
		} else if b := hexParaBytes(pedido.Itinerario); len(b) == 32 {
			copy(id[:], b)
		} else {
			return erroResposta(protocolo.StatusRequisicaoInvalida, "informe viagem_id ou itinerario")
		}
		// A conta é SEMPRE a do usuário logado; o contrato confere que ele assinou e que viajou
		var err error
		if req.Acao == "AVALIAR" {
			err = ledger.Avaliar(id, pedido.Indice, s.usuario.Conta, pedido.Nota, pedido.Texto, hexParaBytes(pedido.Assinatura))
		} else {
			err = ledger.RegistrarOcorrencia(id, pedido.Indice, s.usuario.Conta, pedido.Tipo, pedido.Texto, hexParaBytes(pedido.Assinatura))
		}
		if err != nil {
			return recusa(err)
		}
		return ok("Registro gravado de forma permanente na blockchain", nil)
	}
	return erroResposta(protocolo.StatusRequisicaoInvalida, "Ação desconhecida: "+req.Acao)
}
