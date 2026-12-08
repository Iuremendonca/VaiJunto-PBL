package blockchain_test

// Teste de ADULTERAÇÃO DE HISTÓRICO na rede real (3 nós geth em Docker).
//
//  1. Um crédito é gravado na blockchain (bloco R).
//  2. O nó da empresa C sai da rede e reescreve a própria história, apagando o bloco R
//     (blockchain/adulterar_no.sh): na versão de C, o crédito deixa de existir.
//  3. A e B continuam produzindo blocos e mantêm o crédito.
//  4. C volta para a rede e, sozinho, descarta a versão adulterada: o crédito reaparece e
//     o bloco R volta a ser o original.
//
// Rodar: go test ./internal/blockchain/ -run TestAdulteracaoDeHistorico -v -count=1
// Pulado sem Docker ou sem os nós no ar.

import (
	"context"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"VaiJunto/internal/blockchain"
	"VaiJunto/internal/blockchain/contrato"
	"VaiJunto/internal/modelos"

	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"
)

func scriptAdulteracao(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.Command("sh", append([]string{"blockchain/adulterar_no.sh"}, args...)...)
	cmd.Dir = "../.."
	saida, err := cmd.CombinedOutput()
	t.Logf("$ adulterar_no.sh %v\n%s", args, saida)
	if err != nil {
		t.Fatalf("script falhou: %v", err)
	}
}

func esperarAte(t *testing.T, segundos int, descricao string, cond func() bool) {
	t.Helper()
	for i := 0; i < segundos; i++ {
		if cond() {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("tempo esgotado esperando: %s", descricao)
}

func TestAdulteracaoDeHistorico(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker indisponível")
	}
	a := conectar(t, "empresa_a", "http://localhost:8545")
	conectar(t, "empresa_c", "http://localhost:8547")

	// Contrato novo + um crédito registrado (o "registro" que C vai tentar apagar)
	empresas, _ := blockchain.EnderecosEmpresas(dirRede, "empresa_a", "empresa_b", "empresa_c")
	end, tx, vjA, err := contrato.DeployVaiJunto(a.opts, a.cli, empresas)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := blockchain.AguardarTransacao(a.cli, tx); err != nil {
		t.Fatal(err)
	}
	chave, _ := blockchain.CarregarContaEmpresa(dirRede, "empresa_a")
	la, err := blockchain.ConectarEm("http://localhost:8545", chave, end)
	if err != nil {
		t.Fatal(err)
	}
	_, p := novaChave(t)
	if err := la.RegistrarUsuario(p.Hex(), "vitima", modelos.TipoPassageiro, "doc-adulteracao-"+p.Hex()); err != nil {
		t.Fatal(err)
	}
	if err := la.EmitirCredito(p.Hex(), 100); err != nil {
		t.Fatal(err)
	}
	it, err := vjA.FilterCredito(&bind.FilterOpts{Start: 0}, []common.Address{p}, nil)
	if err != nil || !it.Next() {
		t.Fatal("evento de crédito não encontrado")
	}
	blocoR := it.Event.Raw.BlockNumber
	hashOriginal := hashEm(t, a.cli, blocoR)
	t.Logf("crédito de R$ 100 registrado no bloco %d (%s)", blocoR, hashOriginal.Hex()[:18])

	saldoEm := func(rpc string) (int64, bool) {
		cli, err := ethclient.Dial(rpc)
		if err != nil {
			return 0, false
		}
		vj, _ := contrato.NewVaiJunto(end, cli)
		s, err := vj.SaldoDe(nil, p)
		if err != nil {
			return 0, false
		}
		return s.Int64(), true
	}
	esperarAte(t, 30, "o nó C receber o crédito", func() bool { s, _ := saldoEm("http://localhost:8547"); return s == 10000 })

	// Garante que o nó C volta para a rede mesmo se o teste falhar no meio
	t.Cleanup(func() {
		if _, err := os.Stat(filepath.Join("..", "..", "blockchain", ".adulteracao_empresa_c")); err == nil {
			exec.Command("sh", "blockchain/adulterar_no.sh", "religar", "empresa_c").Run()
		}
	})

	t.Log("1. O nó C apaga da própria história o bloco do crédito")
	cli8547, _ := ethclient.Dial("http://localhost:8547")
	alturaC, _ := cli8547.BlockNumber(context.Background())
	scriptAdulteracao(t, "adulterar", "empresa_c", big.NewInt(int64(alturaC-blocoR+1)).String())

	// Agora a porta 8547 atende a cópia ISOLADA e adulterada do nó C
	esperarAte(t, 20, "a cópia adulterada responder", func() bool { _, ok := saldoEm("http://localhost:8547"); return ok })
	if s, _ := saldoEm("http://localhost:8547"); s != 0 {
		t.Fatalf("na versão adulterada de C o crédito deveria ter sumido, saldo = %d", s)
	}
	iso, _ := ethclient.Dial("http://localhost:8547")
	if h := hashEm(t, iso, blocoR); h == hashOriginal {
		t.Fatal("o bloco R deveria ter sido apagado/reescrito na versão de C")
	}
	t.Log("   na versão de C o crédito sumiu (saldo 0) e o bloco R foi reescrito")

	t.Log("2. A rede continua com A e B, e o crédito continua lá")
	h1, _ := a.cli.BlockNumber(context.Background())
	time.Sleep(7 * time.Second)
	h2, _ := a.cli.BlockNumber(context.Background())
	if h2 <= h1 {
		t.Fatalf("A e B deveriam continuar produzindo blocos (%d -> %d)", h1, h2)
	}
	if s, _ := saldoEm("http://localhost:8545"); s != 10000 {
		t.Fatalf("o crédito deveria continuar na cadeia da maioria, saldo = %d", s)
	}
	t.Logf("   A avançou de %d para %d sem o nó C; saldo na cadeia da maioria = R$ 100", h1, h2)

	t.Log("3. C volta para a rede e descarta sozinho a versão adulterada")
	scriptAdulteracao(t, "religar", "empresa_c")
	esperarAte(t, 60, "C voltar a ter o crédito", func() bool { s, _ := saldoEm("http://localhost:8547"); return s == 10000 })
	c2, _ := ethclient.Dial("http://localhost:8547")
	if h := hashEm(t, c2, blocoR); h != hashOriginal {
		t.Fatalf("o bloco R em C deveria ser o original: %s", h.Hex())
	}
	t.Log("   C recuperou o crédito e o bloco R original: a adulteração foi rejeitada")
}

func hashEm(t *testing.T, cli *ethclient.Client, n uint64) common.Hash {
	t.Helper()
	cab, err := cli.HeaderByNumber(context.Background(), new(big.Int).SetUint64(n))
	if err != nil {
		return common.Hash{}
	}
	return cab.Hash()
}
