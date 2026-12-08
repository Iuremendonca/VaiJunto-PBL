// Teste de ponta a ponta do VaiJunto com blockchain: fala com os SERVIDORES REAIS pelo mesmo
// protocolo TCP dos clientes, com carteiras (chaves) reais, sobre a rede blockchain real.
//
// Cenário entre empresas: passageiro cadastrado na empresa A, motorista na empresa B.
//
// Pré-requisito: rede + contrato + servidores no ar (ver README, seção 14).
// Uso:  go run ./cmd/teste_blockchain [-a localhost:8081] [-b localhost:9081]
package main

import (
	"VaiJunto/internal/blockchain"
	"VaiJunto/internal/carteira"
	"VaiJunto/internal/modelos"
	"VaiJunto/internal/protocolo"
	"bufio"
	"encoding/hex"
	"flag"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

// Cliente TCP logado em um servidor, com a carteira do usuário
type cliente struct {
	nome   string
	conn   net.Conn
	leitor *bufio.Reader
	cart   *carteira.Carteira
}

var falhas int

func ok(cond bool, formato string, args ...any) {
	if cond {
		fmt.Printf("  [OK]    "+formato+"\n", args...)
		return
	}
	falhas++
	fmt.Printf("  [FALHA] "+formato+"\n", args...)
}

func fatal(formato string, args ...any) {
	fmt.Printf("  [ERRO]  "+formato+"\n", args...)
	os.Exit(1)
}

func conectar(nome, endereco string) *cliente {
	conn, err := net.DialTimeout("tcp", endereco, 5*time.Second)
	if err != nil {
		fatal("servidor %s (%s) fora do ar: %v", nome, endereco, err)
	}
	return &cliente{nome: nome, conn: conn, leitor: bufio.NewReader(conn)}
}

func (c *cliente) req(acao string, payload any) protocolo.MensagemResposta {
	resp, err := protocolo.Requisitar(c.conn, c.leitor, acao, payload, 60*time.Second)
	if err != nil {
		fatal("%s: %s: %v", c.nome, acao, err)
	}
	return resp
}

// Cadastra (gerando a carteira) e faz login
func (c *cliente) entrar(id, tipo, documento string) {
	senha := "senha123"
	cart, err := carteira.Criar(id, senha)
	if err != nil {
		fatal("carteira: %v", err)
	}
	u := modelos.Usuario{ID: id, Nome: strings.ToUpper(id[:1]) + id[1:], Senha: senha, Tipo: tipo,
		Conta: cart.Endereco, Documento: documento}
	resp := c.req("CADASTRAR", u)
	if resp.Status != protocolo.StatusCriado {
		fatal("cadastro de %s: %s", id, resp.Mensagem)
	}
	resp = c.req("LOGIN", modelos.Usuario{ID: id, Senha: senha, Tipo: tipo})
	if resp.Status != protocolo.StatusOK {
		fatal("login de %s: %s", id, resp.Mensagem)
	}
	var info modelos.InfoBlockchain
	if r := c.req("INFO_BLOCKCHAIN", nil); r.Status != 200 || r.Decodificar(&info) != nil {
		fatal("o servidor %s está sem blockchain: %s", c.nome, r.Mensagem)
	}
	cart.Configurar(info.ChainID, info.Contrato)
	c.cart = cart
}

func (c *cliente) carteira() modelos.Carteira {
	var cart modelos.Carteira
	c.req("CONSULTAR_CARTEIRA", nil).Decodificar(&cart)
	return cart
}

// Busca a carona do motorista e reserva o trecho no carrinho; devolve os trechos do carrinho
func (p *cliente) montarCarrinho(motoristaID, data string) []modelos.Trecho {
	resp := p.req("BUSCAR_ITINERARIOS", modelos.FiltroBusca{Origem: "fsa", Destino: "ssa", Data: data})
	var itinerarios [][]modelos.Trecho
	resp.Decodificar(&itinerarios)
	for _, it := range itinerarios {
		if len(it) == 1 && it[0].MotoristaID == motoristaID {
			if r := p.req("ADICIONAR_CARRINHO", modelos.CarrinhoPayload{Trechos: it}); r.Status != 200 {
				fatal("carrinho: %s", r.Mensagem)
			}
			var carrinho []modelos.Trecho
			p.req("VER_CARRINHO", nil).Decodificar(&carrinho)
			return carrinho
		}
	}
	fatal("a carona de %s não apareceu na busca da empresa A (%s)", motoristaID, resp.Mensagem)
	return nil
}

// Monta o carrinho e confirma a compra com a assinatura de `assinante`
func (p *cliente) comprar(motoristaID, data string, assinante *carteira.Carteira) (string, protocolo.MensagemResposta) {
	carrinho := p.montarCarrinho(motoristaID, data)
	id := fmt.Sprintf("itin_%d", time.Now().UnixNano())
	sig, err := assinante.AssinarReserva(id, carrinho)
	if err != nil {
		fatal("assinatura: %v", err)
	}
	return id, p.req("EFETIVAR_ITINERARIO", modelos.EfetivarPayload{ItinerarioID: id, Assinatura: sig})
}

// Situação, na lista de avaliações do usuário, do trecho do itinerário `itin` ("" = não aparece)
func (c *cliente) situacao(itin [32]byte) (string, uint8) {
	var itens []modelos.ItemAvaliacao
	c.req("LISTAR_AVALIAVEIS", nil).Decodificar(&itens)
	for _, it := range itens {
		if it.Itinerario == hex.EncodeToString(itin[:]) {
			return it.Situacao, it.Nota
		}
	}
	return "", 0
}

func (c *cliente) central() modelos.CentralAvaliacoes {
	var central modelos.CentralAvaliacoes
	c.req("CENTRAL_AVALIACOES", nil).Decodificar(&central)
	return central
}

// Espera chegar à central de notificações uma mensagem com `trecho` (até 20 s)
func (c *cliente) esperarNotificacao(trecho string) string {
	for i := 0; i < 20; i++ {
		var lista []modelos.Notificacao
		c.req("ABRIR_NOTIFICACOES", nil).Decodificar(&lista)
		for _, n := range lista {
			if strings.Contains(n.Mensagem, trecho) {
				return n.Mensagem
			}
		}
		time.Sleep(time.Second)
	}
	return ""
}

func main() {
	endA := flag.String("a", "localhost:8081", "servidor TCP da empresa A (passageiro)")
	endB := flag.String("b", "localhost:9081", "servidor TCP da empresa B (motorista)")
	endC := flag.String("c", "localhost:10081", "servidor TCP da empresa C (para onde o motorista migra)")
	flag.Parse()

	dir, _ := os.MkdirTemp("", "carteiras")
	os.Setenv("VAIJUNTO_CARTEIRAS", dir)
	defer os.RemoveAll(dir)

	sufixo := fmt.Sprint(time.Now().Unix() % 1000000)
	motID, pasID := "mot"+sufixo, "pas"+sufixo

	fmt.Println("== 1. Cadastro com carteira gerada no cliente (passageiro na A, motorista na B)")
	pas := conectar("A", *endA)
	mot := conectar("B", *endB)
	pas.entrar(pasID, modelos.TipoPassageiro, "doc-p-"+sufixo)
	mot.entrar(motID, modelos.TipoMotorista, "doc-m-"+sufixo)
	ok(true, "%s (A) e %s (B) cadastrados; contas %s / %s", pasID, motID, pas.cart.Endereco[:10], mot.cart.Endereco[:10])

	fmt.Println("== 2. Motorista da B publica carona; passageiro da A compra créditos")
	saida := time.Now().In(blockchain.FusoConsorcio).Add(50 * time.Hour) // > 24h: cancelamento sem multa
	data := saida.Format(modelos.FormatoData)
	carona := modelos.Carona{Origem: "fsa", Destino: "ssa", Assentos: 3, Trechos: []modelos.Trecho{{
		Origem: "fsa", Destino: "ssa", Valor: 40,
		HorarioSaida: saida.Format(modelos.FormatoDataHora), HorarioChegada: saida.Add(2 * time.Hour).Format(modelos.FormatoDataHora)}}}
	r := mot.req("PUBLICAR_CARONA", carona)
	ok(r.Status == 201, "carona publicada na B: %s", r.Mensagem)
	var publicada modelos.Carona
	r.Decodificar(&publicada)
	r = pas.req("COMPRAR_CREDITOS", modelos.CreditoPayload{Valor: 100})
	ok(r.Status == 200 && pas.carteira().Saldo == 100, "créditos na blockchain: saldo R$ %.2f", pas.carteira().Saldo)

	fmt.Println("== 3. Fraude: confirmar a compra com assinatura de OUTRA pessoa")
	_, r = pas.comprar(motID, data, mot.cart) // o motorista assinando pelo passageiro
	ok(r.Status != 200 && strings.Contains(r.Mensagem, "assinatura invalida"), "recusada: %s", r.Mensagem)
	ok(pas.carteira().Saldo == 100, "saldo intacto (R$ %.2f)", pas.carteira().Saldo)
	var caronasMot []modelos.Carona
	mot.req("CONSULTAR_VIAGENS_MOTORISTA", nil).Decodificar(&caronasMot)
	livres := -1
	for _, c := range caronasMot {
		if c.ID == publicada.ID {
			livres = c.Trechos[0].VagasLivres
		}
	}
	ok(livres == 3, "a vaga voltou UMA vez no servidor do motorista: %d de 3 vagas livres", livres)

	fmt.Println("== 4. Compra entre empresas: créditos em custódia no contrato (2PC + blockchain)")
	itin1, r := pas.comprar(motID, data, pas.cart)
	ok(r.Status == 200, "compra confirmada: %s", r.Mensagem)
	ok(pas.carteira().Saldo == 60, "saldo do passageiro: R$ %.2f (40 em custódia)", pas.carteira().Saldo)
	var viagens []modelos.Itinerario
	pas.req("CONSULTAR_VIAGENS_PASSAGEIRO", nil).Decodificar(&viagens)
	estado := ""
	for _, v := range viagens {
		if v.ID == itin1 {
			estado = v.EstadoBlockchain
		}
	}
	ok(strings.HasPrefix(estado, "reservado"), "estado na blockchain: %s", estado)

	fmt.Println("== 5. Cancelamento pelo passageiro (> 24h): o contrato devolve 100%")
	sig, _ := pas.cart.AssinarCancelamento(itin1)
	r = pas.req("CANCELAR_ITINERARIO", modelos.CancelamentoPayload{ViagemID: itin1, Assinatura: sig})
	ok(r.Status == 200 && pas.carteira().Saldo == 100, "cancelada: saldo R$ %.2f", pas.carteira().Saldo)

	fmt.Println("== 6. Viagem confirmada pelo passageiro: o motorista (outra empresa) recebe")
	itin2, r := pas.comprar(motID, data, pas.cart)
	ok(r.Status == 200, "nova compra: %s", r.Mensagem)
	sig, _ = pas.cart.AssinarConclusao(itin2)
	r = pas.req("CONFIRMAR_VIAGEM", modelos.CancelamentoPayload{ViagemID: itin2, Assinatura: sig})
	ok(r.Status == 200, "%s", r.Mensagem)
	ok(mot.carteira().Saldo == 40, "saldo do motorista lido pelo servidor B (nó B): R$ %.2f", mot.carteira().Saldo)
	sig, _ = pas.cart.AssinarCancelamento(itin2)
	r = pas.req("CANCELAR_ITINERARIO", modelos.CancelamentoPayload{ViagemID: itin2, Assinatura: sig})
	ok(r.Status != 200, "viagem paga não pode ser cancelada: %s", r.Mensagem)

	fmt.Println("== 7. Reputação: passageiro avalia o motorista; o motorista avalia o passageiro")
	idItin2 := blockchain.IDItinerario(itin2)
	sit, _ := pas.situacao(idItin2)
	ok(sit == modelos.SituacaoPodeAvaliar, "lista do passageiro: viagem concluída em \"pode avaliar\" (%s)", sit)
	sit, _ = mot.situacao(idItin2)
	ok(sit == modelos.SituacaoPodeAvaliar, "lista do motorista: passageiro da outra empresa em \"pode avaliar\" (%s)", sit)
	sig, _ = pas.cart.AssinarAvaliacao(idItin2, 0, 5, "otima viagem")
	r = pas.req("AVALIAR", modelos.ReputacaoPayload{ViagemID: itin2, Indice: 0, Nota: 5, Texto: "otima viagem", Assinatura: sig})
	ok(r.Status == 200, "avaliação do passageiro: %s", r.Mensagem)
	r = pas.req("AVALIAR", modelos.ReputacaoPayload{ViagemID: itin2, Indice: 0, Nota: 1, Texto: "x", Assinatura: sig})
	ok(r.Status != 200, "segunda avaliação do mesmo trecho recusada: %s", r.Mensagem)
	ok(mot.carteira().Media == 5, "nota do motorista na blockchain: %.2f", mot.carteira().Media)
	sit, nota := pas.situacao(idItin2)
	ok(sit == modelos.SituacaoAvaliada && nota == 5, "lista do passageiro: viagem passou para \"já avaliadas\" (nota %d)", nota)
	aviso := mot.esperarNotificacao("avaliado por")
	ok(strings.Contains(aviso, "nota 5") && strings.Contains(aviso, "otima viagem"),
		"motorista (empresa B) notificado da avaliação feita na A: %q", aviso)

	r = mot.req("LOCALIZAR_VIAGEM_PASSAGEIRO", modelos.LocalizarPayload{CaronaID: publicada.ID, PassageiroID: pasID})
	var loc modelos.LocalizacaoViagem
	r.Decodificar(&loc)
	ok(r.Status == 200, "motorista localizou na blockchain a viagem do passageiro da outra empresa")
	b, _ := hex.DecodeString(loc.Itinerario)
	var id [32]byte
	copy(id[:], b)
	sig, _ = mot.cart.AssinarAvaliacao(id, loc.Indice, 4, "pontual")
	r = mot.req("AVALIAR", modelos.ReputacaoPayload{Itinerario: loc.Itinerario, Indice: loc.Indice, Nota: 4, Texto: "pontual", Assinatura: sig})
	ok(r.Status == 200 && pas.carteira().Media == 4, "avaliação do motorista: nota do passageiro %.2f", pas.carteira().Media)
	aviso = pas.esperarNotificacao("avaliado por")
	ok(strings.Contains(aviso, "nota 4"), "passageiro notificado da avaliação do motorista: %q", aviso)

	cm := mot.central()
	ok(len(cm.Recebidas) == 1 && cm.Recebidas[0].Nota == 5 && cm.Recebidas[0].Comentario == "otima viagem" &&
		cm.Recebidas[0].De == pasID && strings.Contains(cm.Recebidas[0].Viagem, "fsa"),
		"central do motorista: recebeu nota 5 de %s na viagem %q", pasID, func() string {
			if len(cm.Recebidas) > 0 {
				return cm.Recebidas[0].Viagem
			}
			return ""
		}())
	cp := pas.central()
	ok(len(cp.Feitas) == 1 && cp.Feitas[0].Para == motID && len(cp.Recebidas) == 1 && cp.Recebidas[0].Nota == 4,
		"central do passageiro: 1 avaliação feita (para %s) e 1 recebida (nota 4)", motID)

	fmt.Println("== 8. Carona realizada não pode ser cancelada; caronas finalizadas ficam separadas")
	sig, _ = mot.cart.AssinarCancelamentoCarona(publicada.ID)
	r = mot.req("CANCELAR_CARONA", modelos.CancelamentoPayload{ViagemID: publicada.ID, Assinatura: sig})
	ok(r.Status != 200 && strings.Contains(r.Mensagem, "realizada"), "cancelamento recusado: %s", r.Mensagem)
	var minhas []modelos.Carona
	mot.req("CONSULTAR_VIAGENS_MOTORISTA", nil).Decodificar(&minhas)
	finalizada := false
	for _, c := range minhas {
		finalizada = finalizada || (c.ID == publicada.ID && c.Finalizada)
	}
	ok(finalizada, "a carona aparece como finalizada para o motorista")
	pas.req("CONSULTAR_VIAGENS_PASSAGEIRO", nil).Decodificar(&viagens)
	finalizada = false
	for _, v := range viagens {
		finalizada = finalizada || (v.ID == itin2 && v.Finalizada)
	}
	ok(finalizada, "a viagem paga aparece como finalizada para o passageiro")

	fmt.Println("== 9. Motorista cancela outra carona (não realizada): o contrato reembolsa o passageiro da outra empresa")
	saida2 := saida.Add(24 * time.Hour)
	carona.Trechos[0].HorarioSaida = saida2.Format(modelos.FormatoDataHora)
	carona.Trechos[0].HorarioChegada = saida2.Add(2 * time.Hour).Format(modelos.FormatoDataHora)
	var segunda modelos.Carona
	mot.req("PUBLICAR_CARONA", carona).Decodificar(&segunda)
	_, r = pas.comprar(motID, saida2.Format(modelos.FormatoData), pas.cart)
	ok(r.Status == 200 && pas.carteira().Saldo == 20, "terceira compra: saldo R$ %.2f", pas.carteira().Saldo)
	sig, _ = mot.cart.AssinarCancelamentoCarona(segunda.ID)
	r = mot.req("CANCELAR_CARONA", modelos.CancelamentoPayload{ViagemID: segunda.ID, Assinatura: sig})
	ok(r.Status == 200, "%s", r.Mensagem)
	ok(pas.carteira().Saldo == 60, "passageiro reembolsado pela rede: saldo R$ %.2f", pas.carteira().Saldo)

	fmt.Println("== 10. Motorista muda da empresa B para a C: o histórico vai junto")
	antes := mot.carteira()
	novo := conectar("C", *endC)
	cart, err := carteira.Abrir(motID, "senha123") // a MESMA carteira (chave) do motorista
	if err != nil {
		fatal("carteira: %v", err)
	}
	var infoC modelos.InfoBlockchain
	novo.req("INFO_BLOCKCHAIN", nil).Decodificar(&infoC)
	cart.Configurar(infoC.ChainID, infoC.Contrato)
	sal := time.Now().UnixNano()
	autorizacao, _ := cart.AssinarMigracao(infoC.Empresa, sal)
	r = novo.req("CADASTRAR", modelos.Usuario{ID: motID, Nome: "Mot", Senha: "senha123", Tipo: modelos.TipoMotorista,
		Conta: cart.Endereco, Migracao: autorizacao, MigracaoSal: sal})
	ok(r.Status == 201, "cadastro na C com a mesma carteira: %s", r.Mensagem)
	novo.req("LOGIN", modelos.Usuario{ID: motID, Senha: "senha123", Tipo: modelos.TipoMotorista})
	depois := novo.carteira()
	ok(depois.Media == antes.Media && depois.Saldo == antes.Saldo && depois.Avaliacoes == antes.Avaliacoes,
		"lido pela empresa C: nota %.2f, %d avaliação(ões), saldo R$ %.2f (iguais aos da B)", depois.Media, depois.Avaliacoes, depois.Saldo)

	fmt.Println()
	if falhas > 0 {
		fmt.Printf("RESULTADO: %d verificação(ões) falharam\n", falhas)
		os.Exit(1)
	}
	fmt.Println("RESULTADO: todas as verificações passaram")
}
