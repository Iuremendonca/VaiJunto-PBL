package blockchain

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"VaiJunto/internal/blockchain/contrato"
	"VaiJunto/internal/modelos"

	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/accounts/keystore"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
)

// Ledger é a "porta" do servidor de UMA empresa para o livro-razão do consórcio.
//
//   - Fala só com o nó da própria empresa (cada empresa tem o seu; não existe nó central).
//   - Assina as transações com a conta da empresa, que paga o gás e retransmite as
//     autorizações que os usuários assinaram.
//   - Cada operação espera a transação entrar em um bloco: quando o método retorna
//     sem erro, o registro já está na cadeia e foi aceito pela rede.
type Ledger struct {
	cli      *ethclient.Client
	vj       *contrato.VaiJunto
	opts     *bind.TransactOpts
	envio    sync.Mutex // um envio por vez: duas transações simultâneas pegariam o mesmo nonce
	ChainID  *big.Int
	Contrato common.Address
	Empresa  common.Address
}

// Conectar abre o Ledger da empresa: nó em rpcURL, conta em <dirRede>/nos/<empresa> e
// endereço do contrato em <dirRede>/contrato/endereco.txt.
func Conectar(rpcURL, dirRede, empresa string) (*Ledger, error) {
	chave, err := CarregarContaEmpresa(dirRede, empresa)
	if err != nil {
		return nil, fmt.Errorf("conta da %s: %w", empresa, err)
	}
	b, err := os.ReadFile(filepath.Join(dirRede, "contrato", "endereco.txt"))
	if err != nil {
		return nil, fmt.Errorf("contrato não implantado (rode go run ./cmd/implantar_contrato): %w", err)
	}
	return ConectarEm(rpcURL, chave, common.HexToAddress(strings.TrimSpace(string(b))))
}

// ConectarEm é o Conectar com a chave e o endereço do contrato já em mãos (usado nos testes).
func ConectarEm(rpcURL string, chave *keystore.Key, enderecoContrato common.Address) (*Ledger, error) {
	cli, err := ethclient.Dial(rpcURL)
	if err != nil {
		return nil, err
	}
	ctx, cancelar := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelar()

	codigo, err := cli.CodeAt(ctx, enderecoContrato, nil)
	if err != nil {
		return nil, fmt.Errorf("nó %s não responde: %w", rpcURL, err)
	}
	if len(codigo) == 0 {
		return nil, fmt.Errorf("não há contrato em %s nesta rede (cadeia apagada? implante de novo)", enderecoContrato.Hex())
	}
	vj, err := contrato.NewVaiJunto(enderecoContrato, cli)
	if err != nil {
		return nil, err
	}
	opts, err := Transator(cli, chave)
	if err != nil {
		return nil, err
	}
	if ok, err := vj.EhEmpresa(&bind.CallOpts{Context: ctx}, chave.Address); err != nil || !ok {
		return nil, fmt.Errorf("a conta %s não é empresa do consórcio neste contrato", chave.Address.Hex())
	}
	chainID, err := cli.ChainID(ctx)
	if err != nil {
		return nil, err
	}
	return &Ledger{cli: cli, vj: vj, opts: opts, ChainID: chainID, Contrato: enderecoContrato, Empresa: chave.Address}, nil
}

// Contrato devolve o binding para consultas avançadas (auditoria).
func (l *Ledger) Binding() *contrato.VaiJunto { return l.vj }

// motivoRevert extrai o motivo do require() que falhou ("execution reverted: saldo insuficiente").
var motivoRevert = regexp.MustCompile(`execution reverted:?\s*(.*)`)

// ErroRecusado indica que o CONTRATO recusou a operação (regra de negócio), e não uma falha de rede.
type ErroRecusado struct{ Motivo string }

func (e *ErroRecusado) Error() string { return "a blockchain recusou a operação: " + e.Motivo }

func traduzir(err error) error {
	if err == nil {
		return nil
	}
	if m := motivoRevert.FindStringSubmatch(err.Error()); m != nil {
		return &ErroRecusado{Motivo: strings.TrimSpace(m[1])}
	}
	return fmt.Errorf("falha ao falar com o nó blockchain: %w", err)
}

// EhRecusa diz se o erro foi uma recusa do contrato (e não falha de comunicação).
func EhRecusa(err error) bool {
	var r *ErroRecusado
	return errors.As(err, &r)
}

// executar envia a transação e espera ela entrar em bloco com sucesso.
// Antes de enviar, o geth SIMULA a execução (estimativa de gás): se o contrato for
// recusar, o erro volta aqui com o motivo e nada é gravado na cadeia.
func (l *Ledger) executar(f func(*bind.TransactOpts) (*types.Transaction, error)) error {
	l.envio.Lock()
	tx, err := f(l.opts)
	l.envio.Unlock()
	if err != nil {
		return traduzir(err)
	}
	_, err = AguardarTransacao(l.cli, tx)
	return traduzir(err)
}

func conta(endereco string) (common.Address, error) {
	if !ContaValida(endereco) {
		return common.Address{}, fmt.Errorf("conta blockchain inválida: %q", endereco)
	}
	return common.HexToAddress(endereco), nil
}

// =========================================================================
// Operações da empresa (sem assinatura de usuário)
// =========================================================================

// RegistrarUsuario vincula a conta do usuário a esta empresa. Na rede vai só o hash do documento.
func (l *Ledger) RegistrarUsuario(endereco, id, tipo, documento string) error {
	c, err := conta(endereco)
	if err != nil {
		return err
	}
	t := TipoPassageiro
	if tipo == modelos.TipoMotorista {
		t = TipoMotorista
	}
	return l.executar(func(o *bind.TransactOpts) (*types.Transaction, error) {
		return l.vj.RegistrarUsuario(o, c, id, t, HashDocumento(documento))
	})
}

// MigrarSeRegistrada trata o cadastro de uma conta que JÁ existe na blockchain (o usuário vem
// de outra empresa com a mesma carteira). Devolve false se a conta é nova (o chamador registra).
// Se é de outra empresa, migra com a assinatura do usuário: saldo, avaliações e ocorrências
// continuam na mesma conta; nada é apagado.
func (l *Ledger) MigrarSeRegistrada(endereco, tipo string, sal int64, assinatura []byte) (bool, error) {
	c, err := conta(endereco)
	if err != nil {
		return false, err
	}
	u, err := l.vj.Usuarios(nil, c)
	if err != nil {
		return false, traduzir(err)
	}
	if u.Tipo == 0 {
		return false, nil // conta nova
	}
	esperado := TipoPassageiro
	if tipo == modelos.TipoMotorista {
		esperado = TipoMotorista
	}
	if u.Tipo != esperado {
		return true, &ErroRecusado{Motivo: "esta conta está registrada na blockchain com outro tipo de usuário"}
	}
	if u.Empresa == l.Empresa {
		return true, nil // já é desta empresa (ex.: recadastro local); nada a fazer na rede
	}
	return true, l.executar(func(o *bind.TransactOpts) (*types.Transaction, error) {
		return l.vj.MigrarUsuario(o, c, big.NewInt(sal), assinatura)
	})
}

// EmitirCredito: o usuário comprou créditos (em reais) na empresa.
func (l *Ledger) EmitirCredito(endereco string, reais float64) error {
	c, err := conta(endereco)
	if err != nil {
		return err
	}
	return l.executar(func(o *bind.TransactOpts) (*types.Transaction, error) {
		return l.vj.EmitirCredito(o, c, Centavos(reais))
	})
}

// =========================================================================
// Operações autorizadas pelo usuário (a assinatura vem do cliente dele)
// =========================================================================

// Reservar compromete os créditos do passageiro com os trechos do itinerário.
func (l *Ledger) Reservar(itinerarioID, passageiroConta string, trechos []modelos.Trecho, assinatura []byte) error {
	p, err := conta(passageiroConta)
	if err != nil {
		return err
	}
	ts, err := TrechosParaContrato(trechos)
	if err != nil {
		return err
	}
	return l.executar(func(o *bind.TransactOpts) (*types.Transaction, error) {
		return l.vj.Reservar(o, IDItinerario(itinerarioID), p, ts, assinatura)
	})
}

// Concluir libera o pagamento aos motoristas. Sem assinatura, só vale após 1h da última chegada.
func (l *Ledger) Concluir(itinerarioID string, assinatura []byte) error {
	return l.executar(func(o *bind.TransactOpts) (*types.Transaction, error) {
		return l.vj.Concluir(o, IDItinerario(itinerarioID), assinatura)
	})
}

// CancelarPorPassageiro aplica as regras de devolução/retenção do consórcio.
func (l *Ledger) CancelarPorPassageiro(itinerarioID string, assinatura []byte) error {
	return l.executar(func(o *bind.TransactOpts) (*types.Transaction, error) {
		return l.vj.CancelarPorPassageiro(o, IDItinerario(itinerarioID), assinatura)
	})
}

// CancelarCarona reembolsa todos os itinerários (de qualquer empresa) que usam a carona.
func (l *Ledger) CancelarCarona(caronaID, motoristaConta string, assinatura []byte) error {
	m, err := conta(motoristaConta)
	if err != nil {
		return err
	}
	return l.executar(func(o *bind.TransactOpts) (*types.Transaction, error) {
		return l.vj.CancelarCarona(o, IDCarona(caronaID), m, assinatura)
	})
}

// Avaliar registra a nota (1 a 5) de quem viajou no trecho `indice` do itinerário.
// O id vai em bytes32: o motorista não conhece o id textual do itinerário de um passageiro
// de outra empresa (obtém o bytes32 com LocalizarViagem).
func (l *Ledger) Avaliar(itinerario [32]byte, indice int, avaliadorConta string, nota uint8, comentario string, assinatura []byte) error {
	a, err := conta(avaliadorConta)
	if err != nil {
		return err
	}
	return l.executar(func(o *bind.TransactOpts) (*types.Transaction, error) {
		return l.vj.Avaliar(o, itinerario, big.NewInt(int64(indice)), a, nota, comentario, assinatura)
	})
}

// RegistrarOcorrencia registra ausência no embarque ou denúncia sobre um trecho.
func (l *Ledger) RegistrarOcorrencia(itinerario [32]byte, indice int, autorConta string, tipo uint8, descricao string, assinatura []byte) error {
	a, err := conta(autorConta)
	if err != nil {
		return err
	}
	return l.executar(func(o *bind.TransactOpts) (*types.Transaction, error) {
		return l.vj.RegistrarOcorrencia(o, itinerario, big.NewInt(int64(indice)), a, tipo, descricao, assinatura)
	})
}

// LocalizarViagem acha, NA BLOCKCHAIN, o itinerário em que o passageiro (pelo id de login)
// usa a carona, e o índice do trecho dessa carona. Serve para o motorista avaliar o passageiro
// ou registrar ausência, mesmo que o passageiro seja de outra empresa: os dados vêm da rede,
// não do servidor da empresa do passageiro.
func (l *Ledger) LocalizarViagem(caronaID, passageiroID string) ([32]byte, int, error) {
	carona := IDCarona(caronaID)
	ids, err := l.vj.ItinerariosDaCarona(nil, carona)
	if err != nil {
		return [32]byte{}, 0, traduzir(err)
	}
	for _, id := range ids {
		it, err := l.vj.Itinerarios(nil, id)
		if err != nil || it.Estado == EstadoCancelado {
			continue
		}
		u, err := l.vj.Usuarios(nil, it.Passageiro)
		if err != nil || u.Id != passageiroID {
			continue
		}
		trechos, err := l.vj.TrechosDe(nil, id)
		if err != nil {
			continue
		}
		for i, t := range trechos {
			if t.Carona == carona {
				return id, i, nil
			}
		}
	}
	return [32]byte{}, 0, fmt.Errorf("nenhuma viagem de %s nesta carona foi encontrada na blockchain", passageiroID)
}

// =========================================================================
// Consultas (leitura direta do nó; não gastam gás)
// =========================================================================

// Saldo em reais.
func (l *Ledger) Saldo(endereco string) (float64, error) {
	c, err := conta(endereco)
	if err != nil {
		return 0, err
	}
	s, err := l.vj.SaldoDe(nil, c)
	return Reais(s), traduzir(err)
}

// Reputacao: nota média (0 a 5), quantidade de avaliações e de ocorrências.
type Reputacao struct {
	Media       float64 `json:"media"`
	Avaliacoes  int64   `json:"avaliacoes"`
	Ocorrencias int64   `json:"ocorrencias"`
}

func (l *Ledger) Reputacao(endereco string) (Reputacao, error) {
	c, err := conta(endereco)
	if err != nil {
		return Reputacao{}, err
	}
	r, err := l.vj.Reputacao(nil, c)
	if err != nil {
		return Reputacao{}, traduzir(err)
	}
	return Reputacao{
		Media:       float64(r.MediaX100.Int64()) / 100,
		Avaliacoes:  r.Avaliacoes.Int64(),
		Ocorrencias: r.Ocorrencias.Int64(),
	}, nil
}

// Estados do itinerário no contrato
const (
	EstadoInexistente uint8 = iota
	EstadoReservado
	EstadoConcluido
	EstadoCancelado
)

// EstadoItinerario devolve o estado do itinerário no contrato (EstadoReservado etc.).
func (l *Ledger) EstadoItinerario(itinerarioID string) (uint8, error) {
	it, err := l.vj.Itinerarios(nil, IDItinerario(itinerarioID))
	if err != nil {
		return 0, traduzir(err)
	}
	return it.Estado, nil
}
