// Auditor do consórcio VaiJunto: lê o histórico DIRETO de um nó da blockchain, sem passar
// pelo servidor de nenhuma empresa. Qualquer participante pode rodá-lo contra qualquer nó.
//
// Uso (na raiz do projeto):
//
//	go run ./cmd/auditor [-rpc URL] itinerario <itin_...|0x<bytes32>>   histórico completo de um itinerário
//	go run ./cmd/auditor [-rpc URL] saldo      <conta 0x...|id>          extrato reconstruído e conferido
//	go run ./cmd/auditor [-rpc URL] usuario    <conta 0x...|id>          identidade, empresas e reputação
//	go run ./cmd/auditor [-rpc URL] cadeia                               verifica a integridade da cadeia do nó
//	go run ./cmd/auditor comparar                                        os nós concordam sobre o histórico?
//
// O endereço do contrato vem de blockchain/contrato/endereco.txt (informação pública do consórcio).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"VaiJunto/internal/blockchain"
	"VaiJunto/internal/blockchain/contrato"

	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/consensus/clique"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/ethereum/go-ethereum/trie"
)

var (
	dirRede  = flag.String("rede", "blockchain", "pasta da rede (nos/ e contrato/endereco.txt)")
	rpcURL   = flag.String("rpc", "http://localhost:8545", "nó consultado (qualquer um do consórcio)")
	nos      = flag.String("nos", "empresa_a=http://localhost:8545,empresa_b=http://localhost:8546,empresa_c=http://localhost:8547", "nós para o comando comparar")
	ctx      = context.Background()
	cli      *ethclient.Client
	vj       *contrato.VaiJunto
	chainID  *big.Int
	empresas = map[common.Address]string{} // endereço -> nome (empresa_a...)
	horas    = map[uint64]string{}         // cache: bloco -> data/hora
)

func main() {
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "uso: auditor [-rpc URL] itinerario|saldo|usuario <argumento> | cadeia | comparar")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() < 1 {
		flag.Usage()
		os.Exit(2)
	}
	carregarNomesEmpresas()

	comando, arg := flag.Arg(0), flag.Arg(1)
	if comando == "comparar" {
		comparar()
		return
	}
	conectar(*rpcURL)
	switch comando {
	case "itinerario":
		exigir(arg)
		auditarItinerario(arg)
	case "saldo":
		exigir(arg)
		auditarSaldo(resolverConta(arg))
	case "usuario":
		exigir(arg)
		auditarUsuario(resolverConta(arg))
	case "cadeia":
		verificarCadeia()
	default:
		flag.Usage()
		os.Exit(2)
	}
}

func exigir(arg string) {
	if arg == "" {
		flag.Usage()
		os.Exit(2)
	}
}

func erro(formato string, args ...any) {
	fmt.Fprintf(os.Stderr, "ERRO: "+formato+"\n", args...)
	os.Exit(1)
}

func conectar(url string) {
	var err error
	if cli, err = ethclient.Dial(url); err != nil {
		erro("nó %s: %v", url, err)
	}
	if chainID, err = cli.ChainID(ctx); err != nil {
		erro("nó %s não responde: %v", url, err)
	}
	b, err := os.ReadFile(filepath.Join(*dirRede, "contrato", "endereco.txt"))
	if err != nil {
		erro("endereço do contrato: %v", err)
	}
	vj, _ = contrato.NewVaiJunto(common.HexToAddress(strings.TrimSpace(string(b))), cli)
	altura, _ := cli.BlockNumber(ctx)
	fmt.Printf("Auditando pelo nó %s (bloco atual %d) | contrato %s\n\n", url, altura, strings.TrimSpace(string(b)))
}

func carregarNomesEmpresas() {
	dirs, _ := filepath.Glob(filepath.Join(*dirRede, "nos", "*"))
	for _, d := range dirs {
		if b, err := os.ReadFile(filepath.Join(d, "endereco.txt")); err == nil {
			empresas[common.HexToAddress(strings.TrimSpace(string(b)))] = filepath.Base(d)
		}
	}
}

func nomeEmpresa(a common.Address) string {
	if n, ok := empresas[a]; ok {
		return n
	}
	return a.Hex()
}

func reais(v *big.Int) string { return fmt.Sprintf("R$ %.2f", blockchain.Reais(v)) }

func dataBloco(n uint64) string {
	if h, ok := horas[n]; ok {
		return h
	}
	h := "?"
	if cab, err := cli.HeaderByNumber(ctx, new(big.Int).SetUint64(n)); err == nil {
		h = time.Unix(int64(cab.Time), 0).In(blockchain.FusoConsorcio).Format("2006-01-02 15:04:05")
	}
	horas[n] = h
	return h
}

// Quem ASSINOU a transação que gerou o evento (a empresa que a retransmitiu)
func remetente(log types.Log) string {
	tx, _, err := cli.TransactionByHash(ctx, log.TxHash)
	if err != nil {
		return "?"
	}
	de, err := types.Sender(types.LatestSignerForChainID(chainID), tx)
	if err != nil {
		return "?"
	}
	return nomeEmpresa(de)
}

func nomeUsuario(conta common.Address) string {
	if u, err := vj.Usuarios(nil, conta); err == nil && u.Id != "" {
		return u.Id
	}
	return conta.Hex()[:10] + "…"
}

// Um evento do histórico, para ordenar por (bloco, posição no bloco)
type registro struct {
	log   types.Log
	texto string
	delta *big.Int // para o extrato de saldo
}

func ordenar(rs []registro) {
	sort.Slice(rs, func(i, j int) bool {
		if rs[i].log.BlockNumber != rs[j].log.BlockNumber {
			return rs[i].log.BlockNumber < rs[j].log.BlockNumber
		}
		return rs[i].log.Index < rs[j].log.Index
	})
}

func imprimir(rs []registro) {
	ordenar(rs)
	for _, r := range rs {
		fmt.Printf("  bloco %-6d %s | %s\n", r.log.BlockNumber, dataBloco(r.log.BlockNumber), r.texto)
		fmt.Printf("               tx %s (enviada por %s)\n", r.log.TxHash.Hex(), remetente(r.log))
	}
}

var desde = &bind.FilterOpts{Start: 0, Context: ctx}

var nomesEstado = []string{"inexistente", "reservado (créditos em custódia)", "concluído (pago aos motoristas)", "cancelado"}
var nomesOcorrencia = []string{"ausência no embarque", "cancelamento tardio", "denúncia"}

// =========================================================================
// itinerario
// =========================================================================
func auditarItinerario(arg string) {
	var id [32]byte
	if strings.HasPrefix(arg, "0x") && len(arg) == 66 {
		copy(id[:], common.FromHex(arg))
	} else {
		id = blockchain.IDItinerario(arg)
	}
	it, err := vj.Itinerarios(nil, id)
	if err != nil {
		erro("%v", err)
	}
	if it.Estado == 0 {
		erro("itinerário %s não existe nesta blockchain", arg)
	}
	fmt.Printf("ITINERÁRIO %s\n  id na rede: 0x%x\n", arg, id)
	fmt.Printf("  passageiro: %s (%s) | pago à empresa %s\n", nomeUsuario(it.Passageiro), it.Passageiro.Hex(), nomeEmpresa(it.Empresa))
	fmt.Printf("  total: %s | estado: %s\n", reais(it.Total), nomesEstado[it.Estado])

	trechos, _ := vj.TrechosDe(nil, id)
	fmt.Println("\nTRECHOS (assinados pelo passageiro na reserva)")
	for i, t := range trechos {
		u, _ := vj.Usuarios(nil, t.Motorista)
		fmt.Printf("  %d. motorista %s (hoje na %s) | %s | saída %s | chegada %s\n", i, u.Id, nomeEmpresa(u.Empresa), reais(t.Valor),
			time.Unix(int64(t.Saida), 0).In(blockchain.FusoConsorcio).Format("2006-01-02 15:04"),
			time.Unix(int64(t.Chegada), 0).In(blockchain.FusoConsorcio).Format("2006-01-02 15:04"))
	}

	f := [][32]byte{id}
	var rs []registro
	if e, err := vj.FilterReservado(desde, f, nil, nil); err == nil {
		for e.Next() {
			rs = append(rs, registro{log: e.Event.Raw, texto: fmt.Sprintf("RESERVADO: %s de %s em custódia", reais(e.Event.Total), nomeUsuario(e.Event.Passageiro))})
		}
	}
	if e, err := vj.FilterPagamento(desde, f, nil, nil); err == nil {
		for e.Next() {
			rs = append(rs, registro{log: e.Event.Raw, texto: fmt.Sprintf("PAGAMENTO: %s ao motorista %s (empresa %s; passageiro da %s)",
				reais(e.Event.Valor), nomeUsuario(e.Event.Motorista), nomeEmpresa(e.Event.EmpresaMotorista), nomeEmpresa(e.Event.EmpresaPassageiro))})
		}
	}
	if e, err := vj.FilterDevolucao(desde, f, nil); err == nil {
		for e.Next() {
			rs = append(rs, registro{log: e.Event.Raw, texto: fmt.Sprintf("DEVOLUÇÃO: %s ao passageiro", reais(e.Event.Valor))})
		}
	}
	if e, err := vj.FilterConcluido(desde, f); err == nil {
		for e.Next() {
			rs = append(rs, registro{log: e.Event.Raw, texto: "CONCLUÍDO: pagamento liberado a todos os motoristas"})
		}
	}
	if e, err := vj.FilterCancelado(desde, f, nil); err == nil {
		for e.Next() {
			rs = append(rs, registro{log: e.Event.Raw, texto: fmt.Sprintf("CANCELADO por %s (retenção de %s%%)", nomeUsuario(e.Event.Solicitante), e.Event.PercentualRetido)})
		}
	}
	if e, err := vj.FilterAvaliado(desde, f, nil, nil); err == nil {
		for e.Next() {
			rs = append(rs, registro{log: e.Event.Raw, texto: fmt.Sprintf("AVALIAÇÃO: %s deu nota %d a %s: %q",
				nomeUsuario(e.Event.Avaliador), e.Event.Nota, nomeUsuario(e.Event.Avaliado), e.Event.Comentario)})
		}
	}
	if e, err := vj.FilterOcorrenciaRegistrada(desde, f, nil, nil); err == nil {
		for e.Next() {
			rs = append(rs, registro{log: e.Event.Raw, texto: fmt.Sprintf("OCORRÊNCIA (%s) contra %s: %q",
				nomesOcorrencia[e.Event.Tipo], nomeUsuario(e.Event.Alvo), e.Event.Descricao)})
		}
	}
	fmt.Println("\nHISTÓRICO")
	imprimir(rs)
}

// =========================================================================
// saldo: extrato reconstruído a partir dos eventos e conferido com o contrato
// =========================================================================
func auditarSaldo(conta common.Address) {
	fmt.Printf("EXTRATO DE %s (%s)\n", nomeUsuario(conta), conta.Hex())
	c := []common.Address{conta}
	var rs []registro
	if e, err := vj.FilterCredito(desde, c, nil); err == nil {
		for e.Next() {
			rs = append(rs, registro{e.Event.Raw, "crédito emitido pela " + nomeEmpresa(e.Event.Empresa), e.Event.Valor})
		}
	}
	if e, err := vj.FilterResgate(desde, c, nil); err == nil {
		for e.Next() {
			rs = append(rs, registro{e.Event.Raw, "resgate (repasse em dinheiro) pela " + nomeEmpresa(e.Event.Empresa), new(big.Int).Neg(e.Event.Valor)})
		}
	}
	if e, err := vj.FilterReservado(desde, nil, c, nil); err == nil {
		for e.Next() {
			rs = append(rs, registro{e.Event.Raw, fmt.Sprintf("reserva do itinerário 0x%x (custódia)", e.Event.Itinerario), new(big.Int).Neg(e.Event.Total)})
		}
	}
	if e, err := vj.FilterDevolucao(desde, nil, c); err == nil {
		for e.Next() {
			rs = append(rs, registro{e.Event.Raw, fmt.Sprintf("devolução do itinerário 0x%x", e.Event.Itinerario), e.Event.Valor})
		}
	}
	if e, err := vj.FilterPagamento(desde, nil, c, nil); err == nil {
		for e.Next() {
			rs = append(rs, registro{e.Event.Raw, fmt.Sprintf("pagamento recebido pelo itinerário 0x%x", e.Event.Itinerario), e.Event.Valor})
		}
	}
	ordenar(rs)
	acumulado := new(big.Int)
	for _, r := range rs {
		acumulado.Add(acumulado, r.delta)
		sinal := "+"
		if r.delta.Sign() < 0 {
			sinal = ""
		}
		fmt.Printf("  bloco %-6d %s | %s%-10s | saldo %-11s | %s (enviada por %s)\n", r.log.BlockNumber, dataBloco(r.log.BlockNumber),
			sinal, strings.TrimPrefix(reais(r.delta), "R$ "), reais(acumulado), r.texto, remetente(r.log))
	}
	atual, _ := vj.SaldoDe(nil, conta)
	fmt.Printf("\nSaldo reconstruído pelos eventos: %s | saldo no contrato: %s\n", reais(acumulado), reais(atual))
	if acumulado.Cmp(atual) == 0 {
		fmt.Println("CONSISTENTE: cada centavo do saldo tem origem registrada na blockchain.")
	} else {
		fmt.Println("INCONSISTENTE: o saldo não bate com o histórico!")
		os.Exit(1)
	}
}

// =========================================================================
// usuario
// =========================================================================
func auditarUsuario(conta common.Address) {
	u, err := vj.Usuarios(nil, conta)
	if err != nil || u.Tipo == 0 {
		erro("conta %s não registrada nesta blockchain", conta.Hex())
	}
	tipo := map[uint8]string{1: "passageiro", 2: "motorista"}[u.Tipo]
	fmt.Printf("USUÁRIO %s (%s) | conta %s\n", u.Id, tipo, conta.Hex())
	fmt.Printf("  empresa atual: %s | hash do documento: 0x%x…\n", nomeEmpresa(u.Empresa), u.Documento[:6])

	fmt.Println("\nVÍNCULOS COM EMPRESAS (o histórico acompanha a conta, não a empresa)")
	var rs []registro
	if e, err := vj.FilterUsuarioRegistrado(desde, []common.Address{conta}, nil); err == nil {
		for e.Next() {
			rs = append(rs, registro{log: e.Event.Raw, texto: "registrado pela " + nomeEmpresa(e.Event.Empresa)})
		}
	}
	if e, err := vj.FilterUsuarioMigrado(desde, []common.Address{conta}, nil, nil); err == nil {
		for e.Next() {
			rs = append(rs, registro{log: e.Event.Raw, texto: fmt.Sprintf("migrou de %s para %s (com a assinatura do usuário)",
				nomeEmpresa(e.Event.DeEmpresa), nomeEmpresa(e.Event.ParaEmpresa))})
		}
	}
	imprimir(rs)

	rep, _ := vj.Reputacao(nil, conta)
	fmt.Printf("\nREPUTAÇÃO: nota média %.2f em %s avaliação(ões), %s ocorrência(s)\n",
		float64(rep.MediaX100.Int64())/100, rep.Avaliacoes, rep.Ocorrencias)
	avs, _ := vj.AvaliacoesDe(nil, conta)
	for _, a := range avs {
		fmt.Printf("  nota %d de %s em %s: %q\n", a.Nota, nomeUsuario(a.Avaliador),
			time.Unix(int64(a.Quando), 0).In(blockchain.FusoConsorcio).Format("2006-01-02 15:04"), a.Comentario)
	}
	ocs, _ := vj.OcorrenciasDe(nil, conta)
	for _, o := range ocs {
		autor := nomeUsuario(o.Autor)
		if o.Autor == (common.Address{}) || strings.HasPrefix(autor, "0x") {
			autor = "o próprio contrato"
		}
		fmt.Printf("  %s registrada por %s em %s: %q\n", nomesOcorrencia[o.Tipo], autor,
			time.Unix(int64(o.Quando), 0).In(blockchain.FusoConsorcio).Format("2006-01-02 15:04"), o.Descricao)
	}
	saldo, _ := vj.SaldoDe(nil, conta)
	fmt.Printf("\nSALDO: %s (extrato completo: auditor saldo %s)\n", reais(saldo), conta.Hex())
}

// resolverConta aceita o endereço 0x... ou o id de login (procurado nos eventos de registro)
func resolverConta(arg string) common.Address {
	if common.IsHexAddress(arg) {
		return common.HexToAddress(arg)
	}
	e, err := vj.FilterUsuarioRegistrado(desde, nil, nil)
	if err != nil {
		erro("%v", err)
	}
	var achadas []common.Address
	for e.Next() {
		if e.Event.Id == arg {
			achadas = append(achadas, e.Event.Conta)
		}
	}
	switch len(achadas) {
	case 0:
		erro("nenhum usuário %q registrado nesta blockchain", arg)
	case 1:
		return achadas[0]
	}
	fmt.Printf("Há %d contas com o id %q (ids de login são por empresa). Informe a conta:\n", len(achadas), arg)
	for _, a := range achadas {
		u, _ := vj.Usuarios(nil, a)
		fmt.Printf("  %s (empresa %s)\n", a.Hex(), nomeEmpresa(u.Empresa))
	}
	os.Exit(1)
	return common.Address{}
}

// =========================================================================
// cadeia: verificação criptográfica de cada bloco servido pelo nó
// =========================================================================

// Bloco como o nó o entrega (JSON-RPC), com o hash que ELE afirma ter
type blocoRPC struct {
	Hash         common.Hash          `json:"hash"`
	Transactions []*types.Transaction `json:"transactions"`
}

func buscarBloco(c *rpc.Client, n uint64) (*types.Header, blocoRPC, error) {
	var bruto json.RawMessage
	if err := c.CallContext(ctx, &bruto, "eth_getBlockByNumber", fmt.Sprintf("0x%x", n), true); err != nil {
		return nil, blocoRPC{}, err
	}
	var cab types.Header
	var b blocoRPC
	if err := json.Unmarshal(bruto, &cab); err != nil {
		return nil, b, err
	}
	err := json.Unmarshal(bruto, &b)
	return &cab, b, err
}

// seladores autorizados: lidos do extradata do bloco gênesis (32 bytes + endereços + 65 bytes)
func seladoresDoGenesis(g *types.Header) map[common.Address]bool {
	s := map[common.Address]bool{}
	extra := g.Extra[32 : len(g.Extra)-65]
	for i := 0; i+20 <= len(extra); i += 20 {
		s[common.BytesToAddress(extra[i:i+20])] = true
	}
	return s
}

func quemSelou(cab *types.Header) (common.Address, error) {
	if len(cab.Extra) < 65 {
		return common.Address{}, fmt.Errorf("sem assinatura do selador")
	}
	pub, err := crypto.SigToPub(clique.SealHash(cab).Bytes(), cab.Extra[len(cab.Extra)-65:])
	if err != nil {
		return common.Address{}, err
	}
	return crypto.PubkeyToAddress(*pub), nil
}

func verificarCadeia() {
	c := cli.Client()
	altura, _ := cli.BlockNumber(ctx)
	fmt.Printf("Verificando os blocos 0 a %d do nó %s:\n", altura, *rpcURL)
	fmt.Println("  (1) o hash de cada bloco confere com o conteúdo do cabeçalho")
	fmt.Println("  (2) cada bloco aponta para o hash do anterior (encadeamento)")
	fmt.Println("  (3) a raiz das transações (Merkle-Patricia) confere com as transações servidas")
	fmt.Println("  (4) o bloco foi selado (assinado) por uma empresa autorizada no gênesis")
	fmt.Println("  (5) nenhuma empresa selou dois blocos dentro da janela do Clique (maioria)")

	genesis, _, err := buscarBloco(c, 0)
	if err != nil {
		erro("%v", err)
	}
	seladores := seladoresDoGenesis(genesis)
	janela := len(seladores)/2 + 1
	var recentes []common.Address
	anterior := genesis.Hash()
	problemas, porEmpresa := 0, map[string]int{}
	falhar := func(n uint64, formato string, args ...any) {
		problemas++
		if problemas <= 10 {
			fmt.Printf("  ADULTERAÇÃO DETECTADA no bloco %d: "+formato+"\n", append([]any{n}, args...)...)
		}
	}

	for n := uint64(1); n <= altura; n++ {
		cab, b, err := buscarBloco(c, n)
		if err != nil {
			erro("bloco %d: %v", n, err)
		}
		if cab.Hash() != b.Hash {
			falhar(n, "o cabeçalho não gera o hash %s", b.Hash.Hex())
		}
		if cab.ParentHash != anterior {
			falhar(n, "não aponta para o bloco anterior")
		}
		if raiz := types.DeriveSha(types.Transactions(b.Transactions), trie.NewStackTrie(nil)); raiz != cab.TxHash {
			falhar(n, "as transações servidas não correspondem à raiz assinada no cabeçalho")
		}
		selador, err := quemSelou(cab)
		if err != nil || !seladores[selador] {
			falhar(n, "selado por quem não é empresa do consórcio (%s)", selador.Hex())
		}
		for _, r := range recentes {
			if r == selador {
				falhar(n, "%s selou de novo dentro da janela de %d blocos", nomeEmpresa(selador), janela)
			}
		}
		recentes = append(recentes, selador)
		if len(recentes) >= janela {
			recentes = recentes[1:]
		}
		porEmpresa[nomeEmpresa(selador)]++
		anterior = b.Hash
	}

	fmt.Printf("\nBlocos selados por empresa: %v\n", porEmpresa)
	if problemas > 0 {
		fmt.Printf("RESULTADO: %d problema(s). O histórico servido por este nó foi ADULTERADO.\n", problemas)
		os.Exit(1)
	}
	fmt.Printf("RESULTADO: cadeia íntegra (%d blocos). Hash do topo: %s\n", altura, anterior.Hex())
}

// =========================================================================
// comparar: os nós concordam sobre o histórico?
// =========================================================================
func comparar() {
	type no struct {
		nome   string
		cli    *ethclient.Client
		altura uint64
	}
	var ativos []no
	fmt.Println("Topo da cadeia em cada nó:")
	for _, par := range strings.Split(*nos, ",") {
		nome, url, _ := strings.Cut(par, "=")
		c, err := ethclient.Dial(url)
		var altura uint64
		if err == nil {
			ctxCurto, cancelar := context.WithTimeout(ctx, 2*time.Second)
			altura, err = c.BlockNumber(ctxCurto)
			cancelar()
		}
		if err != nil {
			fmt.Printf("  %-10s FORA DO AR (%s)\n", nome, url)
			continue
		}
		cab, _ := c.HeaderByNumber(ctx, new(big.Int).SetUint64(altura))
		fmt.Printf("  %-10s bloco %-6d hash %s\n", nome, altura, cab.Hash().Hex())
		ativos = append(ativos, no{nome, c, altura})
	}
	if len(ativos) < 2 {
		erro("é preciso pelo menos 2 nós no ar para comparar")
	}

	hash := func(n no, h uint64) common.Hash {
		cab, err := n.cli.HeaderByNumber(ctx, new(big.Int).SetUint64(h))
		if err != nil {
			return common.Hash{}
		}
		return cab.Hash()
	}
	ref := ativos[0]
	for _, n := range ativos {
		if n.altura > ref.altura {
			ref = n // referência: o nó mais adiantado
		}
	}
	fmt.Printf("\nComparando cada nó com %s, bloco a bloco:\n", ref.nome)
	divergiu := false
	for _, n := range ativos {
		if n.nome == ref.nome {
			continue
		}
		// Os 2 blocos do topo ainda podem estar em disputa normal entre seladores (resolvida em
		// segundos): compara até 2 blocos abaixo do topo do nó, já confirmados pela maioria
		topo := n.altura
		if topo > 2 {
			topo -= 2
		}
		if hash(n, topo) == hash(ref, topo) {
			fmt.Printf("  %-10s idêntico a %s em todos os blocos até o %d (o topo ainda em confirmação)\n", n.nome, ref.nome, topo)
			continue
		}
		// busca binária do primeiro bloco diferente
		lo, hi := uint64(0), topo
		for lo < hi {
			m := (lo + hi) / 2
			if hash(n, m) == hash(ref, m) {
				lo = m + 1
			} else {
				hi = m
			}
		}
		divergiu = true
		fmt.Printf("  %-10s DIVERGE a partir do bloco %d: histórico diferente do de %s\n", n.nome, lo, ref.nome)
	}
	if divergiu {
		fmt.Println("\nRESULTADO: há nó com histórico divergente. Pela regra do Clique, vale a cadeia da maioria;")
		fmt.Println("o nó divergente descarta a sua versão ao se reconectar (ver blockchain/adulterar_no.sh).")
		os.Exit(1)
	}
	fmt.Println("\nRESULTADO: todos os nós no ar concordam sobre o mesmo histórico.")
}
