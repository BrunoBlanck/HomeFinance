package report_test

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/brunorblanck/homefinance/backend/internal/account"
	"github.com/brunorblanck/homefinance/backend/internal/category"
	"github.com/brunorblanck/homefinance/backend/internal/civil"
	"github.com/brunorblanck/homefinance/backend/internal/classify"
	"github.com/brunorblanck/homefinance/backend/internal/dashboard"
	"github.com/brunorblanck/homefinance/backend/internal/platform/logging"
	"github.com/brunorblanck/homefinance/backend/internal/platform/storage"
	"github.com/brunorblanck/homefinance/backend/internal/platform/storage/gormstore"
	"github.com/brunorblanck/homefinance/backend/internal/report"
	"github.com/brunorblanck/homefinance/backend/internal/textnorm"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Testes CRUZADOS do isolamento (spec 0011) contra SQLite de verdade: os lados
// são separados pelo SQL, e os números do relatório têm de bater com os do
// painel e os de GET /transactions, que nascem de consultas diferentes sobre as
// mesmas linhas. Dublês provariam só que os dublês concordam.
//
// A pilha é montada com as MESMAS ligações de `cmd/api/main.go`.

const (
	casaIsolada = "00000000-0000-7000-9000-0000000000c1"
	donoIsolado = "00000000-0000-7000-8000-0000000000c1"
	casaVizinha = "00000000-0000-7000-9000-0000000000c2"
	donoVizinho = "00000000-0000-7000-8000-0000000000c2"
	mesIsolado  = "2026-09"
)

// pilhaIsolada é a fatia da aplicação que responde às perguntas que têm de
// concordar sobre o mês.
type pilhaIsolada struct {
	relatorios  *report.Service
	painel      *dashboard.Service
	lancamentos *transaction.Service

	contas     *gormstore.AccountRepository
	categorias *gormstore.CategoryRepository

	momento time.Time
	seq     int
}

func novaPilhaIsolada(t *testing.T) *pilhaIsolada {
	t.Helper()

	ctx := t.Context()
	db, err := storage.Open(ctx, storage.Options{
		Driver: storage.DriverSQLite,
		// Arquivo, e uma conexão só: SQLite em memória por conexão daria um
		// banco diferente a cada handle, e mais de uma conexão traz
		// "database is locked" nas transações do UnitOfWork.
		DSN:          filepath.Join(t.TempDir(), "isolamento-cruzado.db"),
		MaxOpenConns: 1,
		MaxIdleConns: 1,
	}, logging.Discard())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, storage.Migrate(ctx, db, nil, gormstore.Models()...))

	repoTx := gormstore.NewTransactionRepository(db)
	repoConta := gormstore.NewAccountRepository(db)
	repoCategoria := gormstore.NewCategoryRepository(db)
	repoFatura := gormstore.NewCardStatementRepository(db)
	uow := gormstore.NewUnitOfWork(db)
	momento := time.Date(2026, 9, 16, 12, 0, 0, 0, time.UTC)

	return &pilhaIsolada{
		contas:     repoConta,
		categorias: repoCategoria,
		momento:    momento,
		lancamentos: transaction.NewService(repoTx, repoConta, repoCategoria, repoFatura, uow,
			classify.NewLoader(repoCategoria, repoConta),
			transaction.WithClock(func() time.Time { return momento }),
		),
		// Os dois serviços recebem EXATAMENTE os mesmos repositórios que o
		// main.go entrega a eles.
		relatorios: report.NewService(repoTx, repoCategoria, logging.Discard()),
		painel:     dashboard.NewService(repoTx, repoCategoria, logging.Discard()),
	}
}

func (p *pilhaIsolada) proximo(prefixo string) string {
	p.seq++
	return fmt.Sprintf("00000000-0000-7000-%s000-%012d", prefixo, p.seq)
}

func (p *pilhaIsolada) conta(t *testing.T, casa, nome, kind string, arquivada bool) string {
	t.Helper()
	nomeOK, norm, err := account.NormalizeName(nome)
	require.NoError(t, err)
	a := &account.Account{
		ID: p.proximo("b"), HouseholdID: casa,
		Name: nomeOK, NameNorm: norm, Kind: kind,
		Institution:         account.InstitutionOther,
		OpeningBalanceCents: 0, OpeningDate: civil.MustNew(2026, 1, 1),
		CreatedAt: p.momento, UpdatedAt: p.momento,
	}
	if arquivada {
		at := p.momento
		a.ArchivedAt = &at
	}
	require.NoError(t, p.contas.Create(t.Context(), a))
	return a.ID
}

// arquivar arquiva a conta DEPOIS de ela já ter lançamentos — que é a ordem
// da vida real e a única que o domínio aceita (lançar em conta arquivada é
// recusado pelo serviço).
func (p *pilhaIsolada) arquivar(t *testing.T, casa, contaID string) {
	t.Helper()
	a, err := p.contas.ByID(t.Context(), casa, contaID)
	require.NoError(t, err)
	at := p.momento
	a.ArchivedAt = &at
	a.UpdatedAt = at
	require.NoError(t, p.contas.Update(t.Context(), a))
}

func (p *pilhaIsolada) categoria(t *testing.T, casa, nome, kind string, parentID *string) string {
	t.Helper()
	c := category.Category{
		ID: p.proximo("c"), HouseholdID: casa, ParentID: parentID,
		Name: nome, NameNorm: textnorm.Normalize(nome), Kind: kind,
		CreatedAt: p.momento, UpdatedAt: p.momento,
	}
	require.NoError(t, p.categorias.Create(t.Context(), &c))
	return c.ID
}

// lancar grava UM lançamento pela porta da frente — o serviço, dentro da
// mesma transação de produção.
func (p *pilhaIsolada) lancar(t *testing.T, casa, dono, kind, contaID string, categoriaID *string,
	cents int64, descricao string, dia int,
) {
	t.Helper()
	p.seq++
	_, err := p.lancamentos.CreateBatch(t.Context(),
		transaction.Actor{HouseholdID: casa, UserID: dono, IP: "203.0.113.7"},
		transaction.CreateBatchInput{
			Source: transaction.SourceManual,
			Rows: []transaction.NewTransaction{{
				Kind: kind, AccountID: contaID, CategoryID: categoriaID,
				AmountCents: cents, Description: descricao, OccurredOn: civil.MustNew(2026, 9, dia),
				DedupKey: chaveDedup(fmt.Sprintf("%s|%s|%d|%d", casa, descricao, cents, p.seq)),
			}},
		})
	require.NoError(t, err)
}

// transferir grava as DUAS pernas no mesmo lote e na mesma transação — a
// única forma que o domínio aceita (ADR-016).
func (p *pilhaIsolada) transferir(t *testing.T, casa, dono, de, para string, cents int64, descricao string, dia int) {
	t.Helper()
	p.seq++
	grupo := fmt.Sprintf("grupo-%d", p.seq)
	_, err := p.lancamentos.CreateBatch(t.Context(),
		transaction.Actor{HouseholdID: casa, UserID: dono, IP: "203.0.113.7"},
		transaction.CreateBatchInput{
			Source: transaction.SourceManual,
			Rows: []transaction.NewTransaction{
				{
					Kind: transaction.KindTransferOut, AccountID: de, AmountCents: cents,
					Description: descricao, OccurredOn: civil.MustNew(2026, 9, dia), TransferGroupID: &grupo,
					DedupKey: chaveDedup(fmt.Sprintf("%s|out|%s|%d", casa, descricao, p.seq)),
				},
				{
					Kind: transaction.KindTransferIn, AccountID: para, AmountCents: cents,
					Description: descricao, OccurredOn: civil.MustNew(2026, 9, dia), TransferGroupID: &grupo,
					DedupKey: chaveDedup(fmt.Sprintf("%s|in|%s|%d", casa, descricao, p.seq)),
				},
			},
		})
	require.NoError(t, err)
}

func (p *pilhaIsolada) relatorio(t *testing.T, casa, dono, kind string) report.CategoryReportView {
	t.Helper()
	v, err := p.relatorios.ByCategory(t.Context(),
		report.Actor{HouseholdID: casa, UserID: dono},
		report.ByCategoryInput{Month: mesIsolado, Kind: kind})
	require.NoError(t, err)
	conferirInvariantes(t, v)
	return v
}

func (p *pilhaIsolada) relatorioDoCartao(t *testing.T, casa, dono string) report.CardCategoryReportView {
	t.Helper()
	v, err := p.relatorios.CardByCategory(t.Context(),
		report.Actor{HouseholdID: casa, UserID: dono},
		report.CardByCategoryInput{Month: mesIsolado})
	require.NoError(t, err)
	conferirInvariantesCartao(t, v)
	return v
}

func (p *pilhaIsolada) resumo(t *testing.T, casa, dono string) dashboard.SummaryView {
	t.Helper()
	v, err := p.painel.Summary(t.Context(),
		dashboard.Actor{HouseholdID: casa, UserID: dono},
		dashboard.SummaryInput{Month: mesIsolado})
	require.NoError(t, err)
	return v
}

func (p *pilhaIsolada) lista(t *testing.T, casa, dono, kindGroup string) transaction.SummaryView {
	t.Helper()
	v, err := p.lancamentos.List(t.Context(),
		transaction.Actor{HouseholdID: casa, UserID: dono, IP: "203.0.113.7"},
		transaction.ListInput{Month: mesIsolado, KindGroup: kindGroup})
	require.NoError(t, err)
	return v.Summary
}

// conferirConcordancia é o critério 3 (e o 4) da spec 0011: painel, relatório e
// lista contam a MESMA despesa e a MESMA receita, em centavos e em linhas.
func (p *pilhaIsolada) conferirConcordancia(t *testing.T, casa, dono string) {
	t.Helper()
	painel := p.resumo(t, casa, dono)
	despesas := p.relatorio(t, casa, dono, transaction.KindExpense)
	receitas := p.relatorio(t, casa, dono, transaction.KindIncome)
	listaDespesas := p.lista(t, casa, dono, transaction.KindGroupExpense)
	listaReceitas := p.lista(t, casa, dono, transaction.KindGroupIncome)

	assert.Equal(t, painel.ExpenseCents, despesas.TotalCents, "painel e relatório: despesa")
	assert.Equal(t, painel.ExpenseCount, despesas.Count)
	assert.Equal(t, painel.ExpenseCents, listaDespesas.ExpenseCents, "painel e lista: despesa")
	assert.Equal(t, painel.ExpenseCount, listaDespesas.Count)
	assert.Equal(t, painel.IncomeCents, receitas.TotalCents, "painel e relatório: receita")
	assert.Equal(t, painel.IncomeCount, receitas.Count)
	assert.Equal(t, painel.IncomeCents, listaReceitas.IncomeCents, "painel e lista: receita")
	assert.Equal(t, painel.IncomeCount, listaReceitas.Count)

	pagamentos := p.lista(t, casa, dono, transaction.KindGroupCardPayment)
	var cents, count int64
	if it := porBucket(despesas.Items, report.BucketCardPayment); it != nil {
		cents, count = it.TotalCents, it.Count
	}
	assert.Equal(t, pagamentos.ExpenseCents, cents, "item card_payment e kindGroup=card_payment")
	assert.Equal(t, pagamentos.Count, count)
	assert.Nil(t, porBucket(receitas.Items, report.BucketCardPayment))
}

// O cenário completo, com os dois lados povoados nas MESMAS categorias: cartão
// vivo e arquivado, aporte dos dois lados, estorno, pagamento de fatura, saque
// no cartão e transferência comum.
func TestCruzadoIsolamentoEntreMovimentacaoECartao(t *testing.T) {
	t.Parallel()
	p := novaPilhaIsolada(t)

	cartao := p.conta(t, casaIsolada, "Cartao Roxo", account.KindCreditCard, false)
	cartaoArq := p.conta(t, casaIsolada, "Cartao Antigo", account.KindCreditCard, false)
	corrente := p.conta(t, casaIsolada, "Conta Corrente", account.KindChecking, false)
	dinheiro := p.conta(t, casaIsolada, "Dinheiro", account.KindCash, false)

	mercado := p.categoria(t, casaIsolada, "Mercado", category.KindExpense, nil)
	padaria := p.categoria(t, casaIsolada, "Padaria", category.KindExpense, &mercado)
	salario := p.categoria(t, casaIsolada, "Salario", category.KindIncome, nil)
	cdb := p.categoria(t, casaIsolada, "CDB", category.KindInvestment, nil)

	lancar := func(kind, conta string, cat *string, cents int64, desc string) {
		t.Helper()
		p.lancar(t, casaIsolada, donoIsolado, kind, conta, cat, cents, desc, 8)
	}
	// Cartão.
	lancar(transaction.KindExpense, cartao, &padaria, 50_000, "Padaria no cartao")
	lancar(transaction.KindExpense, cartao, nil, 30_000, "Farmacia no cartao")
	lancar(transaction.KindExpense, cartaoArq, &padaria, 12_000, "Feira antiga")
	lancar(transaction.KindExpense, cartao, &cdb, 200_000, "CDB no cartao")
	lancar(transaction.KindIncome, cartao, nil, 7_000, "Estorno")
	// Movimentação.
	lancar(transaction.KindExpense, corrente, &padaria, 90_000, "Atacado")
	lancar(transaction.KindExpense, dinheiro, nil, 2_500, "Pao")
	lancar(transaction.KindExpense, corrente, &cdb, 40_000, "CDB na conta")
	lancar(transaction.KindIncome, corrente, &salario, 500_000, "Salario")
	// Transferências: pagamento, saque no cartão e uma comum.
	p.transferir(t, casaIsolada, donoIsolado, corrente, cartao, 92_000, "Pagamento de fatura", 20)
	p.transferir(t, casaIsolada, donoIsolado, cartao, corrente, 11_000, "Saque no cartao", 21)
	p.transferir(t, casaIsolada, donoIsolado, corrente, dinheiro, 13_000, "Saque comum", 22)
	p.arquivar(t, casaIsolada, cartaoArq)

	p.conferirConcordancia(t, casaIsolada, donoIsolado)

	// --- movimentação: nada do cartão, e o pagamento como UM item ---
	v := p.relatorio(t, casaIsolada, donoIsolado, transaction.KindExpense)
	assert.Equal(t, int64(90_000+2_500+92_000), v.TotalCents)
	assert.Equal(t, int64(3), v.Count)
	pago := porBucket(v.Items, report.BucketCardPayment)
	require.NotNil(t, pago)
	assert.Equal(t, int64(92_000), pago.TotalCents)
	assert.Equal(t, int64(1), pago.Count)
	semCategoria := porBucket(v.Items, report.BucketUncategorized)
	require.NotNil(t, semCategoria)
	assert.Equal(t, int64(2_500), semCategoria.TotalCents, "nem o pagamento nem a farmácia do cartão")
	assert.Equal(t, int64(90_000), porBucket(v.Items, report.BucketCategory).TotalCents)
	assert.Equal(t, int64(500_000), p.relatorio(t, casaIsolada, donoIsolado, transaction.KindIncome).TotalCents,
		"nem o estorno nem a entrada do saque são receita")
	assert.Equal(t, int64(40_000), p.resumo(t, casaIsolada, donoIsolado).InvestmentNetCents, "só o aporte da conta")

	// --- cartão: gasto bruto, arquivado incluído, aporte mantido ---
	c := p.relatorioDoCartao(t, casaIsolada, donoIsolado)
	assert.Equal(t, int64(50_000+30_000+12_000+200_000), c.TotalCents, "o estorno não abate")
	assert.Equal(t, int64(4), c.Count)
	assert.Equal(t, report.CardTotalsView{TotalCents: 7_000, Count: 1}, c.Credits,
		"a perna do pagamento pareado não é crédito")
	require.Len(t, c.Items, 3)
	assert.Equal(t, cdb, *c.Items[0].CategoryID)
	assert.Equal(t, mercado, *c.Items[1].CategoryID)
	assert.Equal(t, int64(62_000), c.Items[1].TotalCents, "cartão vivo 50.000 + arquivado 12.000")
	assert.Equal(t, int64(30_000), porBucket(c.Items, report.BucketUncategorized).TotalCents)
}

// A concordância vale também nas bordas em que um cenário só passaria por
// acaso.
func TestCruzadoConcordanciaNasBordas(t *testing.T) {
	t.Parallel()

	casos := map[string]func(t *testing.T, p *pilhaIsolada, cartao, corrente, mercado, cdb string) int64{
		"mês vazio": func(*testing.T, *pilhaIsolada, string, string, string, string) int64 { return 0 },
		"só pagamento": func(t *testing.T, p *pilhaIsolada, cartao, corrente, _, _ string) int64 {
			p.transferir(t, casaIsolada, donoIsolado, corrente, cartao, 80_000, "Fatura", 20)
			return 80_000
		},
		"só compra no cartão": func(t *testing.T, p *pilhaIsolada, cartao, _, mercado, _ string) int64 {
			p.lancar(t, casaIsolada, donoIsolado, transaction.KindExpense, cartao, &mercado, 10_000, "Mercado", 8)
			return 0
		},
		"só aporte": func(t *testing.T, p *pilhaIsolada, _, corrente, _, cdb string) int64 {
			p.lancar(t, casaIsolada, donoIsolado, transaction.KindExpense, corrente, &cdb, 10_000, "CDB", 8)
			return 0
		},
		"só saque no cartão": func(t *testing.T, p *pilhaIsolada, cartao, corrente, _, _ string) int64 {
			p.transferir(t, casaIsolada, donoIsolado, cartao, corrente, 10_000, "Saque", 8)
			return 0
		},
	}
	for nome, montar := range casos {
		t.Run(nome, func(t *testing.T) {
			t.Parallel()
			p := novaPilhaIsolada(t)
			cartao := p.conta(t, casaIsolada, "Cartao Roxo", account.KindCreditCard, false)
			corrente := p.conta(t, casaIsolada, "Conta Corrente", account.KindChecking, false)
			mercado := p.categoria(t, casaIsolada, "Mercado", category.KindExpense, nil)
			cdb := p.categoria(t, casaIsolada, "CDB", category.KindInvestment, nil)

			esperado := montar(t, p, cartao, corrente, mercado, cdb)
			p.conferirConcordancia(t, casaIsolada, donoIsolado)
			assert.Equal(t, esperado, p.resumo(t, casaIsolada, donoIsolado).ExpenseCents)
		})
	}
}

// BOLA: duas casas com cartões, contas e categorias de MESMO nome. Nenhuma vê
// nada da outra, em nenhum dos dois relatórios.
func TestCruzadoIsolamentoNaoVazaEntreCasas(t *testing.T) {
	t.Parallel()
	p := novaPilhaIsolada(t)

	montar := func(casa, dono string, fator int64) {
		cartao := p.conta(t, casa, "Cartao Roxo", account.KindCreditCard, false)
		corrente := p.conta(t, casa, "Conta Corrente", account.KindChecking, false)
		mercado := p.categoria(t, casa, "Mercado", category.KindExpense, nil)
		p.lancar(t, casa, dono, transaction.KindExpense, cartao, &mercado, 1_000*fator, "Mercado", 8)
		p.lancar(t, casa, dono, transaction.KindIncome, cartao, nil, 100*fator, "Estorno", 9)
		p.lancar(t, casa, dono, transaction.KindExpense, corrente, &mercado, 2_000*fator, "Mercado", 8)
		p.transferir(t, casa, dono, corrente, cartao, 3_000*fator, "Fatura", 20)
	}
	montar(casaIsolada, donoIsolado, 1)

	// A vizinha ainda vazia recebe zeros bem formados.
	assert.Equal(t, report.CardCategoryReportView{Month: mesIsolado, Items: []report.CategoryReportGroupView{}},
		p.relatorioDoCartao(t, casaVizinha, donoVizinho))
	assert.Empty(t, p.relatorio(t, casaVizinha, donoVizinho, transaction.KindExpense).Items)

	montar(casaVizinha, donoVizinho, 7)
	for _, c := range []struct {
		casa, dono string
		fator      int64
	}{{casaIsolada, donoIsolado, 1}, {casaVizinha, donoVizinho, 7}} {
		cartao := p.relatorioDoCartao(t, c.casa, c.dono)
		assert.Equal(t, 1_000*c.fator, cartao.TotalCents)
		assert.Equal(t, 100*c.fator, cartao.Credits.TotalCents)
		mov := p.relatorio(t, c.casa, c.dono, transaction.KindExpense)
		assert.Equal(t, 5_000*c.fator, mov.TotalCents)
		assert.Equal(t, 3_000*c.fator, porBucket(mov.Items, report.BucketCardPayment).TotalCents)
		p.conferirConcordancia(t, c.casa, c.dono)
	}
}
