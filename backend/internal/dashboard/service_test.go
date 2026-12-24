package dashboard_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/brunorblanck/homefinance/backend/internal/category"
	"github.com/brunorblanck/homefinance/backend/internal/dashboard"
	"github.com/brunorblanck/homefinance/backend/internal/platform/logging"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Os testes de serviço provam a DOBRA: os três números do mês saem das linhas
// agregadas sem que nenhuma subtração aconteça em cima de uma desigualdade não
// verificada, e sem que nenhum deles seja calculado duas vezes.
//
// Cenários 1, 2 e 3 da spec 0008 §8 estão aqui, com dublês. Os cruzados
// (critérios 4 a 7, 15 e 17), o abuso de handler (13, 14, 16) e o volume ficam
// com o `qa-testes`.

const (
	minhaCasa = "casa-1"
	outraCasa = "casa-2"
	usuario   = "11111111-1111-7111-8111-111111111111"
	mes       = "2026-09"
)

var arquivadaEm = time.Date(2026, 8, 1, 10, 30, 0, 0, time.UTC)

func ator(casa string) dashboard.Actor {
	return dashboard.Actor{HouseholdID: casa, UserID: usuario}
}

// --- dublês ---------------------------------------------------------------

type chamadaLedger struct {
	casa, mes string
	marcadas  []string
}

// ledgerFake devolve as linhas programadas e registra COM QUE ARGUMENTOS foi
// chamado — é assim que o teste prova que a casa é a do token e que o conjunto
// de categorias que vira `IN (?)` saiu da lista da própria casa.
type ledgerFake struct {
	rows     []dashboard.FlowTotals
	err      error
	chamadas []chamadaLedger
}

func (l *ledgerFake) SumMonthByFlow(_ context.Context, householdID, competenceMonth string,
	markedCategoryIDs []string,
) ([]dashboard.FlowTotals, error) {
	l.chamadas = append(l.chamadas, chamadaLedger{householdID, competenceMonth, markedCategoryIDs})
	if l.err != nil {
		return nil, l.err
	}
	return l.rows, nil
}

type chamadaLista struct {
	casa            string
	includeArchived bool
}

// categoriasFake filtra por casa como o repositório real: categoria de outra
// casa NÃO é devolvida.
type categoriasFake struct {
	cats     []category.Category
	err      error
	chamadas []chamadaLista
}

func (c *categoriasFake) List(_ context.Context, householdID string, includeArchived bool) ([]category.Category, error) {
	c.chamadas = append(c.chamadas, chamadaLista{householdID, includeArchived})
	if c.err != nil {
		return nil, c.err
	}
	var out []category.Category
	for _, cat := range c.cats {
		if cat.HouseholdID != householdID {
			continue
		}
		if !includeArchived && cat.ArchivedAt != nil {
			continue
		}
		out = append(out, cat)
	}
	return out, nil
}

type ambiente struct {
	ledger *ledgerFake
	cats   *categoriasFake
	logs   *bytes.Buffer
	svc    *dashboard.Service
}

func novoAmbiente(t *testing.T) *ambiente {
	t.Helper()
	logs := &bytes.Buffer{}
	lg := logging.New(logs, logging.Options{Level: "debug", Format: "json"})
	a := &ambiente{
		ledger: &ledgerFake{},
		cats:   &categoriasFake{},
		logs:   logs,
	}
	a.svc = dashboard.NewService(a.ledger, a.cats, lg)
	return a
}

func (a *ambiente) categoria(casa, id, kind string, arquivada bool) {
	c := category.Category{ID: id, HouseholdID: casa, Name: id, Kind: kind}
	if arquivada {
		at := arquivadaEm
		c.ArchivedAt = &at
	}
	a.cats.cats = append(a.cats.cats, c)
}

// casaComum monta a casa do cenário 1: as duas categorias que marcam
// investimento.
func (a *ambiente) casaComum() {
	a.categoria(minhaCasa, "cat-aporte", category.KindInvestment, false)
	a.categoria(minhaCasa, "cat-resgate", category.KindRedemption, false)
}

// --- cenários da spec §8 ---------------------------------------------------

// Cenário 1: 3 receitas (R$ 5.000), 2 despesas comuns (R$ 800), 1 aporte de
// R$ 2.000 e 1 resgate de R$ 350.
//
// O resgate chega ao serviço DENTRO da linha de receita (é um `income`
// marcado), e é a subtração no servidor que o tira da receita: o mesmo
// dinheiro não pode aparecer duas vezes na mesma faixa.
func TestCenario1NumerosDoMes(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	a.casaComum()
	a.ledger.rows = []dashboard.FlowTotals{
		// 3 receitas de 500000 no total + 1 resgate de 35000.
		{Flow: transaction.KindIncome, Count: 4, TotalCents: 535_000,
			MarkedCount: 1, MarkedTotalCents: 35_000},
		// 2 despesas comuns de 80000 no total + 1 aporte de 200000.
		{Flow: transaction.KindExpense, Count: 3, TotalCents: 280_000,
			MarkedCount: 1, MarkedTotalCents: 200_000},
	}

	view, err := a.svc.Summary(context.Background(), ator(minhaCasa), dashboard.SummaryInput{Month: mes})
	require.NoError(t, err)

	assert.Equal(t, mes, view.Month)
	assert.Equal(t, int64(500_000), view.IncomeCents, "receita sem os resgates")
	assert.Equal(t, int64(3), view.IncomeCount)
	assert.Equal(t, int64(165_000), view.InvestmentNetCents, "200000 de aporte menos 35000 de resgate")
	assert.Equal(t, int64(2), view.InvestmentCount, "aportes + resgates, nunca a diferença")
	assert.Equal(t, int64(80_000), view.ExpenseCents, "despesa sem os aportes")
	assert.Equal(t, int64(2), view.ExpenseCount)
	assert.Equal(t, int64(2), view.InvestmentCategoryCount)

	// O conjunto que virou `IN (?)` é o da PRÓPRIA casa, com as arquivadas
	// incluídas, e a consulta foi UMA só.
	require.Len(t, a.ledger.chamadas, 1)
	assert.Equal(t, minhaCasa, a.ledger.chamadas[0].casa)
	assert.Equal(t, mes, a.ledger.chamadas[0].mes)
	assert.Equal(t, []string{"cat-aporte", "cat-resgate"}, a.ledger.chamadas[0].marcadas)
	require.Len(t, a.cats.chamadas, 1)
	assert.True(t, a.cats.chamadas[0].includeArchived, "arquivar não desfaz a marcação do passado")
}

// Cenário 2: o resgate supera o aporte — o líquido é NEGATIVO, e isso é
// resposta, não erro. É a única subtração do painel que pode dar negativo.
func TestCenario2LiquidoNegativo(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	a.casaComum()
	a.ledger.rows = []dashboard.FlowTotals{
		{Flow: transaction.KindIncome, Count: 1, TotalCents: 90_000,
			MarkedCount: 1, MarkedTotalCents: 90_000},
		{Flow: transaction.KindExpense, Count: 1, TotalCents: 50_000,
			MarkedCount: 1, MarkedTotalCents: 50_000},
	}

	view, err := a.svc.Summary(context.Background(), ator(minhaCasa), dashboard.SummaryInput{Month: mes})
	require.NoError(t, err)

	assert.Equal(t, int64(-40_000), view.InvestmentNetCents, "aporte 50000 − resgate 90000")
	assert.Equal(t, int64(2), view.InvestmentCount)
	// A receita do mês era SÓ o resgate: tirá-lo zera a faixa "Entrou", e o
	// zero aqui é a resposta certa — não pode virar negativo.
	assert.Zero(t, view.IncomeCents)
	assert.Zero(t, view.IncomeCount)
	// E a despesa era só o aporte.
	assert.Zero(t, view.ExpenseCents)
	assert.Zero(t, view.ExpenseCount)
}

// Cenário 3: mês sem nenhum investimento — zeros, nunca ausentes e nunca
// nulos. E, sem categoria marcada, o conjunto que vai ao repositório é VAZIO
// (o `IN ()` não é emitido lá dentro; aqui se prova que ele chega vazio).
func TestCenario3MesSemInvestimento(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	a.categoria(minhaCasa, "cat-mercado", category.KindExpense, false)
	a.ledger.rows = []dashboard.FlowTotals{
		{Flow: transaction.KindIncome, Count: 1, TotalCents: 300_000},
		{Flow: transaction.KindExpense, Count: 2, TotalCents: 45_000},
	}

	view, err := a.svc.Summary(context.Background(), ator(minhaCasa), dashboard.SummaryInput{Month: mes})
	require.NoError(t, err)

	assert.Zero(t, view.InvestmentNetCents)
	assert.Zero(t, view.InvestmentCount)
	assert.Zero(t, view.InvestmentCategoryCount)
	assert.Equal(t, int64(300_000), view.IncomeCents)
	assert.Equal(t, int64(45_000), view.ExpenseCents)
	assert.Equal(t, int64(2), view.ExpenseCount)

	require.Len(t, a.ledger.chamadas, 1)
	assert.Empty(t, a.ledger.chamadas[0].marcadas, "sem categoria marcada, o conjunto vai VAZIO")

	// Nenhum campo vira `null` ou some: o contrato os declara todos
	// obrigatórios, e um número ausente obrigaria a tela a inventar.
	bruto, err := json.Marshal(view)
	require.NoError(t, err)
	assert.NotContains(t, string(bruto), "null")
}

// --- pagamento de fatura ----------------------------------------------------

// O pagamento de fatura é despesa da movimentação (spec 0011): soma em
// expenseCents e em expenseCount, ao lado da despesa sem os aportes, e não mexe
// na receita nem no líquido.
func TestPagamentoDeFaturaSomaNaDespesa(t *testing.T) {
	t.Parallel()

	comum := []dashboard.FlowTotals{
		{Flow: transaction.KindIncome, Count: 2, TotalCents: 500_000},
		{Flow: transaction.KindExpense, Count: 4, TotalCents: 100_000, MarkedCount: 1, MarkedTotalCents: 70_000},
	}
	pagamento := dashboard.FlowTotals{Flow: transaction.FlowCardPayment, Count: 2, TotalCents: 92_000}

	casos := map[string]struct {
		rows        []dashboard.FlowTotals
		cents, cont int64
		liquido     int64
	}{
		"sem pagamento":     {comum, 30_000, 3, 70_000},
		"com pagamento":     {append(append([]dashboard.FlowTotals(nil), comum...), pagamento), 122_000, 5, 70_000},
		"só pagamento":      {[]dashboard.FlowTotals{pagamento}, 92_000, 2, 0},
		"pagamento de zero": {[]dashboard.FlowTotals{{Flow: transaction.FlowCardPayment, Count: 1}}, 0, 1, 0},
		// Só banco adulterado põe categoria num pagamento. Ele continua sendo
		// pagamento inteiro, e não aporte — como no relatório.
		"pagamento marcado": {[]dashboard.FlowTotals{{Flow: transaction.FlowCardPayment, Count: 1,
			TotalCents: 5_000, MarkedCount: 1, MarkedTotalCents: 5_000}}, 5_000, 1, 0},
	}
	for nome, c := range casos {
		t.Run(nome, func(t *testing.T) {
			t.Parallel()
			a := novoAmbiente(t)
			a.casaComum()
			a.ledger.rows = c.rows

			view, err := a.svc.Summary(context.Background(), ator(minhaCasa), dashboard.SummaryInput{Month: mes})
			require.NoError(t, err)
			assert.Equal(t, c.cents, view.ExpenseCents)
			assert.Equal(t, c.cont, view.ExpenseCount)
			assert.Equal(t, c.liquido, view.InvestmentNetCents)
			assert.NotContains(t, a.logs.String(), "WARN")
		})
	}
}

// --- escopo e guardas ------------------------------------------------------

// A casa vem do TOKEN: categoria de OUTRA casa não entra em conjunto
// nenhum. Aqui a casa B tem nomes idênticos aos da casa A, e mesmo assim não
// vê nada dela.
func TestCasaDoTokenNaoEnxergaConfiguracaoDaOutra(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	a.casaComum()
	a.categoria(outraCasa, "cat-aporte-b", category.KindInvestment, false)

	_, err := a.svc.Summary(context.Background(), ator(minhaCasa), dashboard.SummaryInput{Month: mes})
	require.NoError(t, err)

	require.Len(t, a.ledger.chamadas, 1)
	assert.Equal(t, []string{"cat-aporte", "cat-resgate"}, a.ledger.chamadas[0].marcadas,
		"nenhum id da outra casa pode chegar ao IN (?)")
}

// Casa vazia é ErrUnauthenticated ANTES de qualquer consulta — defesa em
// profundidade, mesmo com o handler já barrando.
func TestSemCasaNaoConsultaNada(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)

	_, err := a.svc.Summary(context.Background(), ator(""), dashboard.SummaryInput{Month: mes})
	require.ErrorIs(t, err, dashboard.ErrUnauthenticated)
	assert.Empty(t, a.ledger.chamadas)
	assert.Empty(t, a.cats.chamadas)
}

// Mês malformado é recusado ANTES do banco, e nada é normalizado.
func TestMesInvalidoNaoConsultaNada(t *testing.T) {
	t.Parallel()

	for nome, valor := range map[string]string{
		"ausente":         "",
		"mês 13":          "2026-13",
		"sem zero":        "2026-9",
		"espaço à frente": " 2026-09",
		"com dia":         "2026-09-01",
	} {
		t.Run(nome, func(t *testing.T) {
			t.Parallel()
			a := novoAmbiente(t)
			a.casaComum()

			_, err := a.svc.Summary(context.Background(), ator(minhaCasa), dashboard.SummaryInput{Month: valor})
			require.ErrorIs(t, err, transaction.ErrInvalidMonth)
			assert.Empty(t, a.ledger.chamadas)
			assert.Empty(t, a.cats.chamadas)
		})
	}
}

// --- invariantes -----------------------------------------------------------

// Desigualdade violada (`marcado > total`, em centavos ou em contagem) é falha
// FECHADA: erro, view ZERADA, nenhum número inventado e nenhum clamp
// silencioso.
func TestMarcadoMaiorQueTotalFalhaFechado(t *testing.T) {
	t.Parallel()

	casos := map[string]dashboard.FlowTotals{
		"centavos marcados acima do total": {
			Flow:  transaction.KindIncome,
			Count: 2, TotalCents: 10_000, MarkedCount: 1, MarkedTotalCents: 90_000,
		},
		"contagem marcada acima da total": {
			Flow:  transaction.KindExpense,
			Count: 1, TotalCents: 10_000, MarkedCount: 7, MarkedTotalCents: 1_000,
		},
		"total negativo": {
			Flow:  transaction.KindIncome,
			Count: 1, TotalCents: -1,
		},
		"marcado negativo": {
			Flow:  transaction.KindExpense,
			Count: 1, TotalCents: 10_000, MarkedTotalCents: -1,
		},
		"pagamento negativo": {
			Flow: transaction.FlowCardPayment, Count: 1, TotalCents: -1,
		},
	}
	for nome, linha := range casos {
		t.Run(nome, func(t *testing.T) {
			t.Parallel()
			a := novoAmbiente(t)
			a.casaComum()
			a.ledger.rows = []dashboard.FlowTotals{linha}

			view, err := a.svc.Summary(context.Background(), ator(minhaCasa), dashboard.SummaryInput{Month: mes})
			require.Error(t, err)
			assert.Equal(t, dashboard.SummaryView{}, view, "nenhum número inventado")
			// Não é 4xx: não é entrada do usuário, é banco em estado que a
			// aplicação não produz.
			assert.NotErrorIs(t, err, transaction.ErrInvalidMonth)
			assert.NotErrorIs(t, err, dashboard.ErrUnauthenticated)
		})
	}
}

// Soma que não cabe em int64 também falha FECHADO — inclusive a da despesa com o
// pagamento, que só acontece ao publicar.
func TestSomaEstouradaFalhaFechado(t *testing.T) {
	t.Parallel()

	for nome, rows := range map[string][]dashboard.FlowTotals{
		"centavos": {
			{Flow: transaction.KindExpense, Count: 1, TotalCents: math.MaxInt64},
			{Flow: transaction.FlowCardPayment, Count: 1, TotalCents: 1},
		},
		"contagem": {
			{Flow: transaction.KindExpense, Count: math.MaxInt64, TotalCents: 1},
			{Flow: transaction.FlowCardPayment, Count: 1, TotalCents: 1},
		},
		"mesmo fluxo repetido": {
			{Flow: transaction.KindIncome, Count: 1, TotalCents: math.MaxInt64},
			{Flow: transaction.KindIncome, Count: 1, TotalCents: 1},
		},
	} {
		t.Run(nome, func(t *testing.T) {
			t.Parallel()
			a := novoAmbiente(t)
			a.ledger.rows = rows
			view, err := a.svc.Summary(context.Background(), ator(minhaCasa), dashboard.SummaryInput{Month: mes})
			require.Error(t, err)
			assert.Equal(t, dashboard.SummaryView{}, view)
		})
	}
}

// Linhas demais também falha FECHADO: a agregação tem três fluxos, e a quarta
// linha é estado que a consulta não produz.
func TestLinhasDemaisFalhaFechado(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	a.casaComum()
	for range 4 {
		a.ledger.rows = append(a.ledger.rows, dashboard.FlowTotals{
			Flow: transaction.KindIncome, Count: 1, TotalCents: 1,
		})
	}

	view, err := a.svc.Summary(context.Background(), ator(minhaCasa), dashboard.SummaryInput{Month: mes})
	require.ErrorContains(t, err, "4 linhas")
	assert.Equal(t, dashboard.SummaryView{}, view)
}

// O erro de teto de categorias sobe EMBRULHADO do repositório — quem o
// traduzir tem de usar errors.Is, nunca `==`. O serviço não pode engoli-lo nem
// transformá-lo em zeros.
func TestErroDoRepositorioSobeEmbrulhado(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	a.casaComum()
	// Exatamente como o gormstore o devolve: EMBRULHADO.
	a.ledger.err = fmt.Errorf("resumindo o mês do painel: %w", transaction.ErrTooManyCategories)

	_, err := a.svc.Summary(context.Background(), ator(minhaCasa), dashboard.SummaryInput{Month: mes})
	require.ErrorIs(t, err, transaction.ErrTooManyCategories)
}

// --- anomalia de dado ------------------------------------------------------

// Fluxo fora de receita, despesa e pagamento não entra em número nenhum: se uma
// perna de transferência vazasse da consulta, somá-la inventaria dinheiro. O
// aviso é UM por requisição, sem centavos.
func TestFluxoInesperadoNaoEntraEmNumeroNenhum(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	a.casaComum()
	a.ledger.rows = []dashboard.FlowTotals{
		{Flow: transaction.KindTransferIn, Count: 1, TotalCents: 123_456},
		{Flow: transaction.KindTransferOut, Count: 1, TotalCents: 123_456},
		{Flow: transaction.KindIncome, Count: 1, TotalCents: 30_000},
	}

	view, err := a.svc.Summary(context.Background(), ator(minhaCasa), dashboard.SummaryInput{Month: mes})
	require.NoError(t, err)

	assert.Equal(t, int64(30_000), view.IncomeCents)
	assert.Zero(t, view.ExpenseCents)
	logs := a.logs.String()
	assert.Equal(t, 1, strings.Count(logs, "\"level\":\"WARN\""), "UM aviso por requisição")
	assert.Contains(t, logs, "\"fluxo_inesperado\":2")
	assert.NotContains(t, logs, "123456", "centavos nunca vão para o log")
}

// Falha ao carregar a taxonomia NÃO vira mês zerado: o painel prefere 500 a
// dizer "você não gastou nada".
func TestFalhaAoCarregarCategoriasNaoViraMesZerado(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	a.casaComum()
	a.cats.err = errors.New("banco fora")

	_, err := a.svc.Summary(context.Background(), ator(minhaCasa), dashboard.SummaryInput{Month: mes})
	require.Error(t, err)
	assert.Empty(t, a.ledger.chamadas, "nada é consultado sem a taxonomia")
}
