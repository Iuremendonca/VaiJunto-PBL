package modelos

import (
	"fmt"
	"strings"
	"time"
)

// Formato de data/hora usado em todo o sistema (ordena alfabeticamente = ordena no tempo)
const (
	FormatoDataHora = "2006-01-02 15:04"
	FormatoData     = "2006-01-02"
	FormatoHora     = "15:04"
)

// Limites de negócio (validados pelo servidor)
const (
	MaxAssentos             = 8  // capacidade máxima de passageiros de um veículo
	MaxTrechosPorCarona     = 10 // paradas numa mesma rota
	MaxTrechosPorItinerario = 6  // trechos numa mesma viagem de passageiro
	TipoMotorista           = "motorista"
	TipoPassageiro          = "passageiro"
)

// Confere se o texto está EXATAMENTE no formato (ex.: "08:00", e não "8:00").
func FormatoExato(layout, valor string) bool {
	t, err := time.ParseInLocation(layout, valor, time.Local)
	return err == nil && t.Format(layout) == valor
}

// CidadesValidas contém as siglas aceitas para origem, paradas e destino
var CidadesValidas = []string{
	// Bahia
	"ssa", // Salvador
	"fsa", // Feira de Santana
	"sam", // Santo Amaro
	"vdc", // Vitória da Conquista
	"ala", // Alagoinhas
	"esp", // Esplanada

	// Sergipe (5)
	"ara", // Aracaju
	"est", // Estância
	"iba", // Itabaiana
	"lag", // Lagarto
	"prp", // Propriá

	// Minas Gerais (5)
	"bh",  // Belo Horizonte
	"moc", // Montes Claros
	"gva", // Governador Valadares
	"teo", // Teófilo Otoni
	"udi", // Uberlândia
}

// SiglaParaNome mapeia as siglas para os nomes completos das cidades
var SiglaParaNome = map[string]string{
	// Bahia
	"ssa": "Salvador",
	"fsa": "Feira de Santana",
	"sam": "Santo Amaro",
	"vdc": "Vitória da Conquista",
	"ala": "Alagoinhas",
	"esp": "Esplanada",

	// Sergipe
	"ara": "Aracaju",
	"est": "Estância",
	"iba": "Itabaiana",
	"lag": "Lagarto",
	"prp": "Propriá",

	// Minas Gerais
	"bh":  "Belo Horizonte",
	"moc": "Montes Claros",
	"gva": "Governador Valadares",
	"teo": "Teófilo Otoni",
	"udi": "Uberlândia",
}

// TextoCidadesAtendidas formata a lista de cidades com suas siglas para exibição nos clientes
func TextoCidadesAtendidas() string {
	var partes []string
	for _, sigla := range CidadesValidas {
		if nome, ok := SiglaParaNome[sigla]; ok {
			partes = append(partes, fmt.Sprintf("%s (%s)", sigla, nome))
		} else {
			partes = append(partes, sigla)
		}
	}
	return strings.Join(partes, ", ")
}

// NormalizarCidade valida a cidade.
// Aceita tanto a sigla (ex: "fsa", "bh", "esp", "ara") quanto o nome por extenso (para compatibilidade).
func NormalizarCidade(cidade string) (string, bool) {
	cidade = strings.TrimSpace(cidade)
	if cidade == "" {
		return "", false
	}
	cidadeLower := strings.ToLower(cidade)
	// 1. Validação direta por sigla (fsa, ssa, ara, esp, bh...)
	for _, sigla := range CidadesValidas {
		if cidadeLower == sigla {
			return sigla, true
		}
	}
	// 2. Se o usuário ou testes digitarem o nome completo por extenso, aceita também
	for _, nome := range SiglaParaNome {
		if strings.EqualFold(cidade, nome) {
			return nome, true
		}
	}
	// 3. Compatibilidade com nomes legados de testes anteriores
	nomesLegados := []string{"Minas", "Santo Amaro"}
	for _, nome := range nomesLegados {
		if strings.EqualFold(cidade, nome) {
			return nome, true
		}
	}
	return "", false
}

type Usuario struct {
	ID    string `json:"id"`
	Nome  string `json:"nome"`
	Tipo  string `json:"tipo"`
	Senha string `json:"senha,omitempty"` // omitida nas respostas do servidor

	// Blockchain (Problema 3)
	Conta     string `json:"conta,omitempty"`     // endereço público (0x...) da chave do usuário, gerada no cliente
	Documento string `json:"documento,omitempty"` // CPF: só chega no cadastro; vai para a rede apenas o hash e NÃO é salvo

	// Autorização de migração (só no cadastro, não é salva): se a conta já existe na blockchain,
	// vinda de outra empresa, esta assinatura do usuário autoriza a nova empresa a assumi-la.
	Migracao    string `json:"migracao,omitempty"`
	MigracaoSal int64  `json:"migracao_sal,omitempty"`
}

type CarrinhoPayload struct {
	// Só o id e o carona_id de cada trecho são usados; o resto vem dos dados oficiais do servidor
	Trechos     []Trecho `json:"trechos"`
	Continuacao bool     `json:"continuacao"`
}

type FiltroBusca struct {
	Origem        string `json:"origem"`
	Destino       string `json:"destino"`
	Data          string `json:"data,omitempty"`           // YYYY-MM-DD: o primeiro trecho sai neste dia
	HorarioMinimo string `json:"horario_minimo,omitempty"` // YYYY-MM-DD HH:MM: o primeiro trecho sai a partir daqui
}

type Trecho struct {
	ID             string   `json:"id"`
	CaronaID       string   `json:"carona_id"`
	MotoristaID    string   `json:"motorista_id"`
	Origem         string   `json:"origem"`
	Destino        string   `json:"destino"`
	Valor          float64  `json:"valor"`
	VagasTotais    int      `json:"vagas_totais"` // vagas oferecidas neste trecho
	VagasLivres    int      `json:"vagas_livres"`
	Passageiros    []string `json:"passageiros"`
	HorarioSaida   string   `json:"horario_saida"` // YYYY-MM-DD HH:MM
	HorarioChegada string   `json:"horario_chegada"`
	URL_Empresa    string   `json:"url_empresa"`
	MotoristaConta string   `json:"motorista_conta,omitempty"` // endereço do motorista na blockchain (quem recebe o pagamento)
}

// A viagem gerida pelo motorista
type Carona struct {
	ID          string   `json:"id"`
	MotoristaID string   `json:"motorista_id"`
	Origem      string   `json:"origem"`
	Destino     string   `json:"destino"`
	DataHora    string   `json:"data_hora"` // saída do primeiro trecho
	Assentos    int      `json:"assentos"`  // capacidade do veículo: limite (e valor padrão) das vagas de cada trecho
	Trechos     []Trecho `json:"trechos"`

	// Só nas respostas ao cliente: a carona já aconteceu (algum passageiro confirmou a
	// viagem na blockchain, ou a chegada já passou). Carona finalizada não pode ser cancelada.
	Finalizada bool `json:"finalizada,omitempty"`
}

// A viagem para o passageiro
type Itinerario struct {
	ID           string   `json:"id"`
	PassageiroID string   `json:"passageiro_id"`
	Origem       string   `json:"origem"`
	Destino      string   `json:"destino"`
	ValorTotal   float64  `json:"valor_total"`
	Trechos      []Trecho `json:"trechos"` // A lista exata de carros que ele vai pegar

	// Só nas respostas ao cliente: estado do itinerário no contrato
	// (reservado, concluido, cancelado). A verdade sobre o dinheiro está na blockchain.
	EstadoBlockchain string `json:"estado_blockchain,omitempty"`
	// Só nas respostas ao cliente: viagem concluída (paga aos motoristas). Não se cancela mais.
	Finalizada bool `json:"finalizada,omitempty"`
}

// Pedido de cancelamento: qual viagem (ID do itinerário ou da carona).
// Quem pede é o usuário logado na conexão.
type CancelamentoPayload struct {
	ViagemID   string `json:"viagem_id"`
	Assinatura string `json:"assinatura,omitempty"` // autorização do usuário (hex), exigida com blockchain
}

// =========================================================================
// Payloads da blockchain (Problema 3)
// =========================================================================

// Confirmação da compra: o passageiro escolhe o id do itinerário e assina o pagamento
// dos trechos do carrinho com a chave dele.
type EfetivarPayload struct {
	ItinerarioID string `json:"itinerario_id"`
	Assinatura   string `json:"assinatura"`
}

// Compra de créditos na empresa (o pagamento em dinheiro real é simulado)
type CreditoPayload struct {
	Valor float64 `json:"valor"`
}

// Avaliação (nota) ou ocorrência (tipo) sobre um trecho de um itinerário.
// O passageiro informa ViagemID; o motorista informa Itinerario (bytes32 em hex,
// obtido com LOCALIZAR_VIAGEM_PASSAGEIRO).
type ReputacaoPayload struct {
	ViagemID   string `json:"viagem_id,omitempty"`
	Itinerario string `json:"itinerario,omitempty"`
	Indice     int    `json:"indice"`
	Nota       uint8  `json:"nota,omitempty"`
	Tipo       uint8  `json:"tipo,omitempty"` // 0 = ausência no embarque, 2 = denúncia
	Texto      string `json:"texto"`
	Assinatura string `json:"assinatura"`
}

// O motorista pede o itinerário (na blockchain) em que um passageiro usa a carona dele
type LocalizarPayload struct {
	CaronaID     string `json:"carona_id"`
	PassageiroID string `json:"passageiro_id"`
}

type LocalizacaoViagem struct {
	Itinerario string `json:"itinerario"` // bytes32 em hex
	Indice     int    `json:"indice"`
}

// Dados da rede que o cliente precisa para assinar (a assinatura só vale nesta rede/contrato)
type InfoBlockchain struct {
	ChainID  int64  `json:"chain_id"`
	Contrato string `json:"contrato"`
	Empresa  string `json:"empresa"`
}

// Saldo e reputação lidos da blockchain
type Carteira struct {
	Conta       string  `json:"conta"`
	Saldo       float64 `json:"saldo"`
	Media       float64 `json:"media"`
	Avaliacoes  int64   `json:"avaliacoes"`
	Ocorrencias int64   `json:"ocorrencias"`
}

// Aviso guardado na central de notificações do usuário
type Notificacao struct {
	ID       string `json:"id"`
	Data     string `json:"data"` // YYYY-MM-DD HH:MM
	Mensagem string `json:"mensagem"`
	Lida     bool   `json:"lida"` // false = chegou depois da última abertura da central
}

// Quantas vezes o passageiro troca de carro ao longo dos trechos
func Baldeacoes(trechos []Trecho) int {
	trocas := 0
	for i := 1; i < len(trechos); i++ {
		if trechos[i].CaronaID != trechos[i-1].CaronaID {
			trocas++
		}
	}
	return trocas
}

func ValorTotal(trechos []Trecho) float64 {
	var total float64
	for _, t := range trechos {
		total += t.Valor
	}
	return total
}

// =========================================================================
// Avaliações (central de avaliações e lista do que o usuário pode avaliar)
// =========================================================================

// Situação de uma viagem para quem quer avaliar
const (
	SituacaoPodeAvaliar  = "pode_avaliar"  // concluída e ainda não avaliada
	SituacaoAvaliada     = "avaliada"      // já avaliada (o contrato aceita uma só)
	SituacaoNaoConcluida = "nao_concluida" // ainda não concluída: só denúncia/ausência
)

// ItemAvaliacao é um trecho de viagem que o usuário pode avaliar (ou já avaliou).
type ItemAvaliacao struct {
	Itinerario  string `json:"itinerario"` // id do itinerário na rede (hex)
	Indice      int    `json:"indice"`     // trecho dentro do itinerário
	Viagem      string `json:"viagem"`     // descrição legível
	Contraparte string `json:"contraparte"`
	Situacao    string `json:"situacao"`
	Nota        uint8  `json:"nota,omitempty"` // nota já dada (situação "avaliada")
}

// AvaliacaoRegistrada é uma avaliação lida da blockchain.
type AvaliacaoRegistrada struct {
	Viagem     string `json:"viagem"`
	De         string `json:"de"`
	Para       string `json:"para"`
	Nota       uint8  `json:"nota"`
	Comentario string `json:"comentario"`
	Quando     string `json:"quando"`
}

// CentralAvaliacoes: reputação e avaliações recebidas e feitas pelo usuário.
type CentralAvaliacoes struct {
	Media     float64               `json:"media"`
	Total     int64                 `json:"total"`
	Recebidas []AvaliacaoRegistrada `json:"recebidas"`
	Feitas    []AvaliacaoRegistrada `json:"feitas"`
}
