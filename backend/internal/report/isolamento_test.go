package report_test

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/brunorblanck/homefinance/backend/internal/category"
	"github.com/brunorblanck/homefinance/backend/internal/report"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// O isolamento entre movimentação e cartão (spec 0011), visto do serviço: o
// pagamento de fatura como item próprio, e o relatório do cartão com o gasto
// bruto e os créditos à parte. O corte dos lados é do SQL e está em
// isolamento_cruzado_test.go.

// porBucket devolve o item daquele balde, ou nil.
func porBucket(itens []report.CategoryReportGroupView, bucket string) *report.CategoryReportGroupView {
	for i := range itens {
		if itens[i].Bucket == bucket {
			return &itens[i]
		}
	}
	return nil
}

func (a *ambiente) cartao(t *testing.T) report.CardCategoryReportView {
	t.Helper()
	v, err := a.svc.CardByCategory(t.Context(), ator(minhaCasa), report.CardByCategoryInput{Month: "2026-09"})
	require.NoError(t, err)
	conferirInvariantesCartao(t, v)
	return v
}

// --- pagamento de fatura ----------------------------------------------------

// O pagamento e a despesa sem categoria têm ambos category_id nulo e NÃO podem
// virar o mesmo item. O pagamento entra no total, na ordenação e no rateio.
func TestByCategoryPagamentoDeFaturaEhItemProprio(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	g := a.categoria(minhaCasa, "g", "Casa", category.KindExpense, nil, false)
	a.ledger.rows = []report.CategoryTotal{
		linha(nil, 10_000, 4),
		linha(ptr(g.ID), 30_000, 2),
		pagamento(60_000, 3),
	}

	v, err := a.svc.ByCategory(t.Context(), ator(minhaCasa), report.ByCategoryInput{Month: "2026-09"})
	require.NoError(t, err)
	conferirInvariantes(t, v)

	assert.Equal(t, int64(100_000), v.TotalCents)
	assert.Equal(t, int64(9), v.Count)
	require.Len(t, v.Items, 3)
	assert.Equal(t, []string{report.BucketCardPayment, report.BucketCategory, report.BucketUncategorized},
		[]string{v.Items[0].Bucket, v.Items[1].Bucket, v.Items[2].Bucket}, "ordenado por valor como qualquer item")

	assert.Equal(t, report.CategoryReportGroupView{
		Bucket: report.BucketCardPayment, TotalCents: 60_000, Count: 3, ShareBp: 6_000,
		DirectCents: 60_000, DirectCount: 3, DirectShareBp: 6_000,
		Children: []report.CategoryReportChildView{},
	}, v.Items[0])
	assert.Equal(t, int64(10_000), v.Items[2].TotalCents, "o balde não absorve o pagamento")
	assert.NotContains(t, a.logs.String(), `"level":"WARN"`)
}

// O FLUXO é olhado antes da categoria: um pagamento que apareça com categoria
// (só em banco adulterado) continua sendo pagamento, e nem a categoria de
// investimento o descarta.
func TestByCategoryPagamentoEhReconhecidoPeloFluxo(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	inv := a.categoria(minhaCasa, "g-inv", "CDB", category.KindInvestment, nil, false)
	a.ledger.rows = []report.CategoryTotal{
		linhaFluxo(transaction.FlowCardPayment, ptr(inv.ID), 5_000, 1),
		pagamento(7_000, 1),
	}

	v, err := a.svc.ByCategory(t.Context(), ator(minhaCasa), report.ByCategoryInput{Month: "2026-09"})
	require.NoError(t, err)
	conferirInvariantes(t, v)
	require.Len(t, v.Items, 1, "UM item de pagamento, no máximo")
	assert.Equal(t, report.BucketCardPayment, v.Items[0].Bucket)
	assert.Equal(t, int64(12_000), v.TotalCents)
}

// Empate total: categoria, pagamento, "Sem categoria" — em qualquer ordem de
// chegada, que o GROUP BY não contrata.
func TestByCategoryEmpateEntreBaldesEhDeterministico(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	g := a.categoria(minhaCasa, "g", "Casa", category.KindExpense, nil, false)
	x, y, z := linha(nil, 100, 1), pagamento(100, 1), linha(ptr(g.ID), 100, 1)

	for _, rows := range [][]report.CategoryTotal{{x, y, z}, {y, x, z}, {z, x, y}, {y, z, x}} {
		a.ledger.rows = rows
		v, err := a.svc.ByCategory(t.Context(), ator(minhaCasa), report.ByCategoryInput{Month: "2026-09"})
		require.NoError(t, err)
		conferirInvariantes(t, v)
		require.Len(t, v.Items, 3)
		assert.Equal(t, report.BucketCategory, v.Items[0].Bucket)
		assert.Equal(t, report.BucketCardPayment, v.Items[1].Bucket)
		assert.Equal(t, report.BucketUncategorized, v.Items[2].Bucket)
	}
}

// Fluxo que a consulta não deveria devolver não vira gasto nem receita: fica
// fora dos números, com UM aviso sem centavos.
func TestFluxoInesperadoNaoEntraEmNumeroNenhum(t *testing.T) {
	t.Parallel()

	t.Run("income em despesas", func(t *testing.T) {
		t.Parallel()
		a := novoAmbiente(t)
		a.ledger.rows = []report.CategoryTotal{
			linhaFluxo("income", nil, 777_777, 1), linhaFluxo("transfer_out", nil, 888_888, 1), linha(nil, 100, 1),
		}
		v, err := a.svc.ByCategory(t.Context(), ator(minhaCasa), report.ByCategoryInput{Month: "2026-09"})
		require.NoError(t, err)
		assert.Equal(t, int64(100), v.TotalCents)
		log := a.logs.String()
		assert.Equal(t, 1, strings.Count(log, `"level":"WARN"`))
		assert.Contains(t, log, `"fluxo_inesperado":2`)
		assert.NotContains(t, log, "777777")
	})

	t.Run("pagamento em receitas", func(t *testing.T) {
		t.Parallel()
		a := novoAmbiente(t)
		a.ledger.rows = []report.CategoryTotal{linhaFluxo("income", nil, 100, 1), pagamento(500, 1)}
		v, err := a.svc.ByCategory(t.Context(), ator(minhaCasa), report.ByCategoryInput{Month: "2026-09", Kind: "income"})
		require.NoError(t, err)
		assert.Equal(t, int64(100), v.TotalCents)
		assert.Nil(t, porBucket(v.Items, report.BucketCardPayment), "card_payment nunca aparece em income")
	})

	t.Run("pagamento no cartão", func(t *testing.T) {
		t.Parallel()
		a := novoAmbiente(t)
		a.ledger.rowsCartao = []report.CategoryTotal{linha(nil, 100, 1), pagamento(500, 1)}
		v := a.cartao(t)
		assert.Equal(t, int64(100), v.TotalCents)
		assert.Zero(t, v.Credits)
	})
}

// --- relatório do cartão ----------------------------------------------------

// Gasto BRUTO, créditos à parte, categoria de investimento mantida, e a árvore
// de dois níveis igual à da movimentação.
func TestCardByCategoryGastoBrutoECreditosSeparados(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	casa := a.categoria(minhaCasa, "g-casa", "Casa", category.KindExpense, nil, false)
	luz := a.categoria(minhaCasa, "f-luz", "Luz", category.KindExpense, ptr(casa.ID), true)
	cdb := a.categoria(minhaCasa, "g-cdb", "CDB", category.KindInvestment, nil, false)

	a.ledger.rowsCartao = []report.CategoryTotal{
		linha(ptr(luz.ID), 20_000, 2),
		linha(ptr(casa.ID), 10_000, 1),
		linha(ptr(cdb.ID), 60_000, 1),
		linha(nil, 10_000, 5),
		// Estorno na MESMA categoria da compra: não abate dela.
		linhaFluxo("income", ptr(luz.ID), 4_000, 1),
		linhaFluxo("income", nil, 90_000, 2),
	}

	v := a.cartao(t)
	assert.Equal(t, "2026-09", v.Month)
	assert.Equal(t, int64(100_000), v.TotalCents, "bruto: o estorno não reduz")
	assert.Equal(t, int64(9), v.Count)
	assert.Equal(t, report.CardTotalsView{TotalCents: 94_000, Count: 3}, v.Credits)

	require.Len(t, v.Items, 3)
	assert.Equal(t, cdb.ID, *v.Items[0].CategoryID, "aporte no cartão NÃO é descartado aqui")
	assert.Equal(t, int64(6_000), v.Items[0].ShareBp)
	assert.Equal(t, casa.ID, *v.Items[1].CategoryID)
	assert.Equal(t, int64(30_000), v.Items[1].TotalCents)
	assert.Equal(t, int64(10_000), v.Items[1].DirectCents)
	require.Len(t, v.Items[1].Children, 1)
	assert.Equal(t, int64(20_000), v.Items[1].Children[0].TotalCents)
	assert.NotNil(t, v.Items[1].Children[0].ArchivedAt)
	assert.Equal(t, report.BucketUncategorized, v.Items[2].Bucket)

	// Só o lado do cartão foi consultado, com a casa do token.
	assert.Equal(t, []chamadaCartao{{minhaCasa, "2026-09"}}, a.ledger.chamadasCartao)
	assert.Empty(t, a.ledger.chamadas)
	assert.Equal(t, []chamadaCategorias{{minhaCasa, true}}, a.cats.chamadas)
}

// E o inverso: a rota da movimentação nunca consulta o cartão.
func TestByCategoryNuncaConsultaOCartao(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	a.ledger.rowsCartao = []report.CategoryTotal{linha(nil, 999, 1)}
	for _, kind := range []string{"", "expense", "income"} {
		v, err := a.svc.ByCategory(t.Context(), ator(minhaCasa), report.ByCategoryInput{Month: "2026-09", Kind: kind})
		require.NoError(t, err)
		assert.Zero(t, v.TotalCents)
	}
	assert.Empty(t, a.ledger.chamadasCartao)
}

// Mês vazio e mês só com créditos: zeros e `items: []`, sem ler categorias.
func TestCardByCategorySemCompras(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)

	v := a.cartao(t)
	assert.Zero(t, v.TotalCents)
	assert.Zero(t, v.Credits)
	assert.NotNil(t, v.Items)

	a.ledger.rowsCartao = []report.CategoryTotal{linhaFluxo("income", nil, 5_000, 1)}
	v = a.cartao(t)
	assert.Zero(t, v.TotalCents)
	assert.Empty(t, v.Items)
	assert.Equal(t, report.CardTotalsView{TotalCents: 5_000, Count: 1}, v.Credits)
	assert.Empty(t, a.cats.chamadas)
}

func TestCardByCategoryGuardas(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)

	_, err := a.svc.CardByCategory(t.Context(), report.Actor{}, report.CardByCategoryInput{Month: "2026-09"})
	assert.ErrorIs(t, err, report.ErrUnauthenticated)
	for _, mes := range []string{"", "2026-13", "2026-9", " 2026-09", "2026-09-01"} {
		_, err := a.svc.CardByCategory(t.Context(), ator(minhaCasa), report.CardByCategoryInput{Month: mes})
		assert.ErrorIs(t, err, transaction.ErrInvalidMonth, "mês %q", mes)
	}
	assert.Empty(t, a.ledger.chamadasCartao, "nada é consultado com entrada recusada")
}

// Falhas FECHADAS do cartão: nenhum número é publicado, nem os créditos.
func TestCardByCategoryFalhaFechado(t *testing.T) {
	t.Parallel()

	casos := map[string][]report.CategoryTotal{
		"compra negativa":         {linha(nil, -1, 1)},
		"crédito negativo":        {linhaFluxo("income", nil, -1, 1)},
		"contagem negativa":       {linhaFluxo("income", nil, 1, -1)},
		"crédito estourado":       {linhaFluxo("income", nil, math.MaxInt64, 1), linhaFluxo("income", ptr("x"), 1, 1)},
		"compra estourada":        {linha(nil, math.MaxInt64, 1), linha(ptr("x"), 1, 1)},
		"crédito ruim com compra": {linha(nil, 100, 1), linhaFluxo("income", nil, -1, 1)},
	}
	// Teto: (categorias + 1) × 2 fluxos = 402; aqui há 403.
	var demais []report.CategoryTotal
	for i := range 2*(category.MaxPerHousehold+1) + 1 {
		demais = append(demais, linha(ptr(fmt.Sprintf("c-%03d", i)), 1, 1))
	}
	casos["linhas demais"] = demais

	for nome, rows := range casos {
		t.Run(nome, func(t *testing.T) {
			t.Parallel()
			a := novoAmbiente(t)
			a.ledger.rowsCartao = rows
			v, err := a.svc.CardByCategory(t.Context(), ator(minhaCasa), report.CardByCategoryInput{Month: "2026-09"})
			require.Error(t, err)
			assert.False(t, transaction.IsValidationError(err))
			assert.Equal(t, report.CardCategoryReportView{}, v)
		})
	}

	t.Run("infraestrutura", func(t *testing.T) {
		t.Parallel()
		a := novoAmbiente(t)
		a.ledger.errCartao = errors.New("banco fora")
		_, err := a.svc.CardByCategory(t.Context(), ator(minhaCasa), report.CardByCategoryInput{Month: "2026-09"})
		assert.ErrorIs(t, err, a.ledger.errCartao)
	})

	t.Run("no teto passa", func(t *testing.T) {
		t.Parallel()
		a := novoAmbiente(t)
		a.ledger.rowsCartao = demais[1:]
		a.cartao(t)
	})
}

// Categoria de outra casa em linha do cartão cai no balde, com aviso sem nome.
func TestCardByCategoryCategoriaAlheiaCaiNoBalde(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	alheia := a.categoria(outraCasa, "g-alheia", "Segredo", category.KindExpense, nil, false)
	a.ledger.rowsCartao = []report.CategoryTotal{linha(ptr(alheia.ID), 1_234_567, 1)}

	v := a.cartao(t)
	require.Len(t, v.Items, 1)
	assert.Equal(t, report.BucketUncategorized, v.Items[0].Bucket)
	log := a.logs.String()
	assert.Contains(t, log, `"categoria_desconhecida":1`)
	assert.NotContains(t, log, "Segredo")
	assert.NotContains(t, log, "1234567")
}
