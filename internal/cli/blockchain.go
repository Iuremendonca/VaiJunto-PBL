package cli

// Funções dos clientes ligadas à blockchain (Problema 3): carteira (chave do usuário),
// saldo, reputação e o envio de avaliações/ocorrências ASSINADAS no próprio cliente.

import (
	"VaiJunto/internal/blockchain"
	"VaiJunto/internal/carteira"
	"VaiJunto/internal/modelos"
	"bufio"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// InfoBlockchain pergunta ao servidor se a blockchain está ligada e quais são a rede e o contrato.
func InfoBlockchain(conn net.Conn, leitorRede *bufio.Reader) (modelos.InfoBlockchain, bool) {
	resp := Requisitar(conn, leitorRede, "INFO_BLOCKCHAIN", nil)
	var info modelos.InfoBlockchain
	if resp.Status != 200 || resp.Decodificar(&info) != nil {
		return info, false
	}
	return info, true
}

// PrepararCadastro gera a carteira do novo usuário NESTE computador e preenche a conta
// (endereço público) e o documento no pedido de cadastro. Devolve false se a blockchain
// estiver desligada no servidor (cadastro segue como antes).
func PrepararCadastro(conn net.Conn, leitorTeclado, leitorRede *bufio.Reader, u *modelos.Usuario) bool {
	info, ligada := InfoBlockchain(conn, leitorRede)
	if !ligada {
		return false
	}
	c, err := carteira.Criar(u.ID, u.Senha)
	if err != nil {
		// Já existe carteira deste ID aqui: cadastro anterior recusado, ou o usuário está
		// MUDANDO DE EMPRESA com a mesma carteira (o histórico dele vai junto)
		if c, err = carteira.Abrir(u.ID, u.Senha); err != nil {
			fmt.Printf(" Não foi possível criar a carteira: %v\n", err)
			return false
		}
		fmt.Printf(">> Usando a carteira já existente neste computador (%s).\n", c.Endereco)
	}
	// Autoriza a migração caso a conta já exista na blockchain (vinda de outra empresa)
	c.Configurar(info.ChainID, info.Contrato)
	u.MigracaoSal = time.Now().UnixNano()
	if u.Migracao, err = c.AssinarMigracao(info.Empresa, u.MigracaoSal); err != nil {
		fmt.Printf(" Não foi possível assinar: %v\n", err)
		return false
	}
	fmt.Printf("Documento (CPF, só números): ")
	u.Documento = LerLinha(leitorTeclado)
	u.Conta = c.Endereco
	fmt.Printf(">> Carteira criada neste computador (%s), cifrada com a sua senha.\n", carteira.Pasta())
	fmt.Printf(">> Sua conta na blockchain: %s\n", c.Endereco)
	return true
}

// AbrirCarteira abre a carteira do usuário logado e a configura com a rede do servidor.
// Devolve nil (com aviso) se a blockchain estiver desligada ou se a chave não estiver aqui.
func AbrirCarteira(conn net.Conn, leitorRede *bufio.Reader, usuario modelos.Usuario, senha string) *carteira.Carteira {
	info, ligada := InfoBlockchain(conn, leitorRede)
	if !ligada {
		return nil
	}
	c, err := carteira.Abrir(usuario.ID, senha)
	if errors.Is(err, carteira.ErrSemCarteira) {
		fmt.Printf("\n AVISO: a chave de %s não está neste computador (%s).\n", usuario.ID, carteira.Pasta())
		fmt.Println(" Pagamentos, cancelamentos e avaliações exigem a sua assinatura e ficarão indisponíveis.")
		return nil
	}
	if err != nil {
		fmt.Printf("\n AVISO: %v\n", err)
		return nil
	}
	if !strings.EqualFold(c.Endereco, usuario.Conta) {
		fmt.Printf("\n AVISO: a carteira deste computador (%s) não é a conta cadastrada (%s).\n", c.Endereco, usuario.Conta)
		return nil
	}
	c.Configurar(info.ChainID, info.Contrato)
	return c
}

// Assinatura devolve a assinatura (hex) ou "" com a mensagem de erro já exibida.
func Assinatura(c *carteira.Carteira, assinar func(*carteira.Carteira) (string, error)) (string, bool) {
	if c == nil {
		return "", true // blockchain desligada (ou sem carteira): o servidor decide se aceita
	}
	sig, err := assinar(c)
	if err != nil {
		fmt.Printf("\n Não foi possível assinar: %v\n", err)
		return "", false
	}
	return sig, true
}

// TextoReputacao formata a reputação de uma conta lida da blockchain (para escolher a carona).
func TextoReputacao(conn net.Conn, leitorRede *bufio.Reader, conta string, cache map[string]string) string {
	if conta == "" {
		return "sem conta na blockchain"
	}
	if texto, ok := cache[conta]; ok {
		return texto
	}
	resp := Requisitar(conn, leitorRede, "CONSULTAR_REPUTACAO", map[string]string{"conta": conta})
	var c modelos.Carteira
	texto := "reputação indisponível"
	if resp.Status == 200 && resp.Decodificar(&c) == nil {
		if c.Avaliacoes == 0 {
			texto = "sem avaliações"
		} else {
			texto = fmt.Sprintf("nota %.2f (%d avaliações)", c.Media, c.Avaliacoes)
		}
		if c.Ocorrencias > 0 {
			texto += fmt.Sprintf(", %d ocorrência(s)", c.Ocorrencias)
		}
	}
	cache[conta] = texto
	return texto
}

// MostrarCarteira exibe saldo e reputação lidos da blockchain. Devolve o saldo.
func MostrarCarteira(conn net.Conn, leitorRede *bufio.Reader) float64 {
	resp := Requisitar(conn, leitorRede, "CONSULTAR_CARTEIRA", nil)
	if resp.Status != 200 {
		fmt.Printf("\n %s\n", resp.Mensagem)
		return 0
	}
	var c modelos.Carteira
	resp.Decodificar(&c)
	fmt.Println("\n=== MINHA CARTEIRA (lida da blockchain) ===")
	fmt.Printf("Conta:       %s\n", c.Conta)
	fmt.Printf("Saldo:       R$ %.2f\n", c.Saldo)
	if c.Avaliacoes > 0 {
		fmt.Printf("Reputação:   nota %.2f em %d avaliação(ões)\n", c.Media, c.Avaliacoes)
	} else {
		fmt.Println("Reputação:   sem avaliações")
	}
	fmt.Printf("Ocorrências: %d\n", c.Ocorrencias)
	return c.Saldo
}

// AvaliarOuDenunciar lista as viagens do usuário separadas em "pode avaliar", "já avaliadas"
// e "ainda não concluídas" (lidas da blockchain), e registra a avaliação ou ocorrência
// escolhida. `podeAusencia`: o motorista também registra ausência no embarque.
func AvaliarOuDenunciar(conn net.Conn, leitorTeclado, leitorRede *bufio.Reader, c *carteira.Carteira, podeAusencia bool) {
	if c == nil {
		fmt.Println("\n É preciso a sua carteira (chave) neste computador para avaliar.")
		return
	}
	resp := Requisitar(conn, leitorRede, "LISTAR_AVALIAVEIS", nil)
	if resp.Status != 200 {
		fmt.Printf("\n %s\n", resp.Mensagem)
		return
	}
	var itens []modelos.ItemAvaliacao
	resp.Decodificar(&itens)

	// Numeração contínua, na ordem dos grupos
	var ordem []modelos.ItemAvaliacao
	grupo := func(titulo, situacao string) {
		fmt.Printf("\n--- %s ---\n", titulo)
		vazio := true
		for _, it := range itens {
			if it.Situacao != situacao {
				continue
			}
			vazio = false
			ordem = append(ordem, it)
			fmt.Printf("%d. %s | %s", len(ordem), it.Viagem, it.Contraparte)
			if it.Nota > 0 {
				fmt.Printf(" | sua nota: %d", it.Nota)
			}
			fmt.Println()
		}
		if vazio {
			fmt.Println("(nenhuma)")
		}
	}
	fmt.Println("\n=== AVALIAÇÕES ===")
	grupo("PODE AVALIAR (viagem concluída)", modelos.SituacaoPodeAvaliar)
	grupo("JÁ AVALIADAS (só denúncia)", modelos.SituacaoAvaliada)
	grupo("AINDA NÃO CONCLUÍDAS (só denúncia ou ausência; avalia depois de confirmada)", modelos.SituacaoNaoConcluida)

	fmt.Print("\nNúmero da viagem (0 para voltar): ")
	n := LerNumero(leitorTeclado, 0, len(ordem))
	if n == 0 {
		return
	}
	item := ordem[n-1]
	id, ok := HexParaID(item.Itinerario)
	if !ok {
		fmt.Println("\n Resposta inválida do servidor.")
		return
	}
	pedido := modelos.ReputacaoPayload{Itinerario: item.Itinerario, Indice: item.Indice}
	registrarReputacao(conn, leitorTeclado, leitorRede, c, pedido, id, "o "+item.Contraparte,
		item.Situacao == modelos.SituacaoPodeAvaliar, podeAusencia)
}

// registrarReputacao pergunta e envia uma avaliação ou ocorrência sobre o trecho escolhido.
func registrarReputacao(conn net.Conn, leitorTeclado, leitorRede *bufio.Reader, c *carteira.Carteira,
	pedido modelos.ReputacaoPayload, itinerario [32]byte, avaliado string, podeAvaliar, podeAusencia bool) {
	var opcoes []string
	if podeAvaliar {
		opcoes = append(opcoes, "avaliar")
		fmt.Printf("\n%d. Avaliar %s (nota de 1 a 5)\n", len(opcoes), avaliado)
	}
	opcoes = append(opcoes, "denunciar")
	fmt.Printf("%d. Denunciar %s\n", len(opcoes), avaliado)
	if podeAusencia {
		opcoes = append(opcoes, "ausencia")
		fmt.Printf("%d. Registrar ausência de %s no embarque\n", len(opcoes), avaliado)
	}
	fmt.Print("Opção (0 para voltar): ")
	opcao := LerNumero(leitorTeclado, 0, len(opcoes))
	if opcao == 0 {
		return
	}

	var sig string
	var err error
	acao := "REGISTRAR_OCORRENCIA"
	switch opcoes[opcao-1] {
	case "avaliar":
		acao = "AVALIAR"
		fmt.Print("Nota (1 a 5): ")
		pedido.Nota = uint8(LerNumero(leitorTeclado, 1, 5))
		fmt.Print("Comentário: ")
		pedido.Texto = LerLinha(leitorTeclado)
		sig, err = c.AssinarAvaliacao(itinerario, pedido.Indice, pedido.Nota, pedido.Texto)
	case "denunciar", "ausencia":
		pedido.Tipo = blockchain.OcorrenciaDenuncia
		if opcoes[opcao-1] == "ausencia" {
			pedido.Tipo = blockchain.OcorrenciaAusenciaEmbarque
		}
		fmt.Print("Descrição: ")
		pedido.Texto = LerLinha(leitorTeclado)
		sig, err = c.AssinarOcorrencia(itinerario, pedido.Indice, pedido.Tipo, pedido.Texto)
	}
	if err != nil {
		fmt.Printf("\n Não foi possível assinar: %v\n", err)
		return
	}
	pedido.Assinatura = sig
	fmt.Println(">> Enviando à blockchain (aguarde o bloco)...")
	resp := Requisitar(conn, leitorRede, acao, pedido)
	fmt.Printf("\n>> %s\n", resp.Mensagem)
}

// MostrarCentralAvaliacoes exibe a reputação e cada avaliação recebida e feita (da blockchain).
func MostrarCentralAvaliacoes(conn net.Conn, leitorRede *bufio.Reader) {
	resp := Requisitar(conn, leitorRede, "CENTRAL_AVALIACOES", nil)
	if resp.Status != 200 {
		fmt.Printf("\n %s\n", resp.Mensagem)
		return
	}
	var c modelos.CentralAvaliacoes
	resp.Decodificar(&c)
	fmt.Println("\n=== CENTRAL DE AVALIAÇÕES (lidas da blockchain) ===")
	if c.Total > 0 {
		fmt.Printf("Sua reputação: nota %.2f em %d avaliação(ões)\n", c.Media, c.Total)
	} else {
		fmt.Println("Sua reputação: ainda sem avaliações")
	}
	listar := func(titulo string, lista []modelos.AvaliacaoRegistrada, recebidas bool) {
		fmt.Printf("\n--- %s (%d) ---\n", titulo, len(lista))
		if len(lista) == 0 {
			fmt.Println("(nenhuma)")
		}
		for i, a := range lista {
			quem := "de " + a.De
			if !recebidas {
				quem = "para " + a.Para
			}
			fmt.Printf("%d. Nota %d %s | %s | em %s\n", i+1, a.Nota, estrelas(a.Nota), quem, a.Quando)
			fmt.Printf("   Viagem: %s\n", a.Viagem)
			if a.Comentario != "" {
				fmt.Printf("   Comentário: \"%s\"\n", a.Comentario)
			}
		}
	}
	listar("AVALIAÇÕES RECEBIDAS", c.Recebidas, true)
	listar("AVALIAÇÕES QUE VOCÊ FEZ", c.Feitas, false)
}

func estrelas(nota uint8) string {
	return strings.Repeat("★", int(nota)) + strings.Repeat("☆", 5-int(nota))
}

// HexParaID converte o bytes32 em hex (vindo do servidor) no id usado na assinatura.
func HexParaID(h string) ([32]byte, bool) {
	var id [32]byte
	b, err := hex.DecodeString(strings.TrimPrefix(h, "0x"))
	if err != nil || len(b) != 32 {
		return id, false
	}
	copy(id[:], b)
	return id, true
}
