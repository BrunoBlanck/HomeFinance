package gormstore_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/brunorblanck/homefinance/backend/internal/account"
	"github.com/brunorblanck/homefinance/backend/internal/category"
	"github.com/brunorblanck/homefinance/backend/internal/civil"
	"github.com/brunorblanck/homefinance/backend/internal/dashboard"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Consulta agregada do painel (spec 0008, ADR-031b; spec 0011): `GROUP BY kind`
// sobre a competência, só da movimentação e dos pagamentos de fatura, com as
// duas colunas condicionais entrando só quando a casa marca investimento.
//
// O que estes testes guardam, e que um teste de RESULTADO não alcançaria:
//
//   - a forma do comando EMITIDO, porque é ela que decide se `IN ()` vai ao
//     banco — erro de sintaxe em três dialetos e `1=0` no quarto (ADR-029f);
//   - o ORÇAMENTO de parâmetros medido, sem nenhum id de conta.

const mesDoPainel = "2026-09"

// cenarioDoPainel é o mês montado uma vez e lido por vários testes: os números
// estão todos aqui para quem lê não precisar garimpá-los no meio das
// asserções.
type cenarioDoPainel struct {
	casa     string
	alheia   string
	corrente string
	cartao   string

	// marcadas são os ids das categorias de natureza investment/redemption da
	// casa — o MESMO conjunto que o serviço passa, vindo de uma leitura da
	// taxonomia com as arquivadas incluídas.
	marcadas []string
}

// contaDeCartao cria uma conta de tipo credit_card direto no repositório.
func contaDeCartao(t *testing.T, ctx context.Context, s *store, householdID, nome string) *account.Account {
	t.Helper()

	nomeOK, norm, err := account.NormalizeName(nome)
	require.NoError(t, err)

	a := &account.Account{
		ID:                  s.nextID("a"),
		HouseholdID:         householdID,
		Name:                nomeOK,
		NameNorm:            norm,
		Kind:                account.KindCreditCard,
		OpeningBalanceCents: 0,
		OpeningDate:         civil.MustNew(2026, 1, 1),
		CreatedAt:           now(),
		UpdatedAt:           now(),
	}
	require.NoError(t, s.accounts.Create(ctx, a))
	return a
}

// montarCenarioDoPainel monta um mês com TODOS os casos que a consulta precisa
// distinguir, e uma casa vizinha com dados EQUIVALENTES — mesmos valores,
// mesmo mês, mesmos nomes. Dado equivalente é o que faz o teste de isolamento
// valer: se o `household_id` sumisse do WHERE, os totais DOBRARIAM, e um
// cenário com valores diferentes só provaria que a busca falha.
//
// Mês 2026-09 da casa de cá:
//
//	(income,  corrente) 500.000 sem categoria + 100.000 marcado (resgate)
//	(expense, corrente)  20.000 em "Mercado"
//	(expense, cartão)    30.000 SEM categoria + 50.000 marcado (aporte) + 15.000 "Mercado"
//	transferência corrente → cartão de 400.000 (as DUAS pernas)
//	ruído: 999.900 de outro mês, 777.700 excluído logicamente
func montarCenarioDoPainel(t *testing.T, s *store) cenarioDoPainel {
	t.Helper()

	ctx := t.Context()
	minha, alheia := s.duasCasas(t, ctx)
	corrente := s.makeAccount(t, ctx, minha.ID, "Conta Corrente")
	cartao := contaDeCartao(t, ctx, s, minha.ID, "Cartão Roxo")

	cdb := s.makeCategory(t, ctx, minha.ID, "CDB", category.KindInvestment, nil)
	resgate := s.makeCategory(t, ctx, minha.ID, "Resgate CDB", category.KindRedemption, nil)
	mercado := s.makeCategory(t, ctx, minha.ID, "Mercado", category.KindExpense, nil)

	dia := civil.MustNew(2026, 9, 10)

	// --- receita ------------------------------------------------------------
	s.makeTransaction(t, ctx, minha.ID, corrente.ID, txSpec{
		Kind: transaction.KindIncome, AmountCents: 500_000, OccurredOn: dia, Description: "Salário",
	})
	s.makeTransaction(t, ctx, minha.ID, corrente.ID, txSpec{
		Kind: transaction.KindIncome, AmountCents: 100_000, OccurredOn: dia,
		CategoryID: &resgate.ID, Description: "Resgate",
	})

	// --- despesa na conta corrente -----------------------------------------
	s.makeTransaction(t, ctx, minha.ID, corrente.ID, txSpec{
		Kind: transaction.KindExpense, AmountCents: 20_000, OccurredOn: dia, CategoryID: &mercado.ID,
	})

	// --- despesa no cartão, incluindo a SEM categoria -----------------------
	s.makeTransaction(t, ctx, minha.ID, cartao.ID, txSpec{
		Kind: transaction.KindExpense, AmountCents: 30_000, OccurredOn: dia,
		Description: "Compra importada da fatura", // sem categoria: o estado normal pós-importação
	})
	s.makeTransaction(t, ctx, minha.ID, cartao.ID, txSpec{
		Kind: transaction.KindExpense, AmountCents: 50_000, OccurredOn: dia, CategoryID: &cdb.ID,
		Description: "Aporte no cartão",
	})
	s.makeTransaction(t, ctx, minha.ID, cartao.ID, txSpec{
		Kind: transaction.KindExpense, AmountCents: 15_000, OccurredOn: dia, CategoryID: &mercado.ID,
	})

	// --- transferência interna: as DUAS pernas ------------------------------
	grupo := s.nextID("tg")
	s.makeTransaction(t, ctx, minha.ID, corrente.ID, txSpec{
		Kind: transaction.KindTransferOut, AmountCents: 400_000, OccurredOn: dia,
		TransferGroupID: &grupo, Description: "Pagamento da fatura",
	})
	s.makeTransaction(t, ctx, minha.ID, cartao.ID, txSpec{
		Kind: transaction.KindTransferIn, AmountCents: 400_000, OccurredOn: dia,
		TransferGroupID: &grupo, Description: "Pagamento recebido",
	})

	// --- ruído que o WHERE precisa podar ------------------------------------
	s.makeTransaction(t, ctx, minha.ID, corrente.ID, txSpec{
		Kind: transaction.KindIncome, AmountCents: 999_900, OccurredOn: civil.MustNew(2026, 10, 5),
	})
	excluida := s.makeTransaction(t, ctx, minha.ID, cartao.ID, txSpec{
		Kind: transaction.KindExpense, AmountCents: 777_700, OccurredOn: dia,
	})
	require.NoError(t, s.transactions.SoftDelete(ctx, minha.ID, excluida.ID, now()))

	// --- a casa vizinha, com dados EQUIVALENTES -----------------------------
	correnteAlheia := s.makeAccount(t, ctx, alheia.ID, "Conta Corrente")
	cartaoAlheio := contaDeCartao(t, ctx, s, alheia.ID, "Cartão Roxo")
	cdbAlheia := s.makeCategory(t, ctx, alheia.ID, "CDB", category.KindInvestment, nil)
	s.makeTransaction(t, ctx, alheia.ID, correnteAlheia.ID, txSpec{
		Kind: transaction.KindIncome, AmountCents: 500_000, OccurredOn: dia, Description: "Salário",
	})
	s.makeTransaction(t, ctx, alheia.ID, cartaoAlheio.ID, txSpec{
		Kind: transaction.KindExpense, AmountCents: 30_000, OccurredOn: dia,
	})
	s.makeTransaction(t, ctx, alheia.ID, cartaoAlheio.ID, txSpec{
		Kind: transaction.KindExpense, AmountCents: 50_000, OccurredOn: dia, CategoryID: &cdbAlheia.ID,
	})

	return cenarioDoPainel{
		casa:     minha.ID,
		alheia:   alheia.ID,
		corrente: corrente.ID,
		cartao:   cartao.ID,
		marcadas: []string{cdb.ID, resgate.ID},
	}
}

// porFluxo indexa a agregação e falha se um fluxo vier em duas linhas.
func porFluxo(t *testing.T, rows []dashboard.FlowTotals) map[string]dashboard.FlowTotals {
	t.Helper()
	out := make(map[string]dashboard.FlowTotals, len(rows))
	for _, r := range rows {
		_, repetida := out[r.Flow]
		require.Falsef(t, repetida, "fluxo %q em duas linhas", r.Flow)
		out[r.Flow] = r
	}
	return out
}

// grupoDoComando devolve o trecho do SQL a partir do GROUP BY.
func grupoDoComando(t *testing.T, sql string) string {
	t.Helper()
	i := strings.Index(strings.ToUpper(sql), "GROUP BY")
	require.GreaterOrEqual(t, i, 0, "a agregação do painel tem GROUP BY: %s", sql)
	return sql[i:]
}

// Forma do comando EMITIDO: 3 colunas sem categoria marcada, 5 com. E as três
// formas de "vazio" (nil, slice vazio e slice só com string vazia) produzem a
// MESMA string, byte a byte — nenhuma delas emite `IN ()`.
//
// Conferido por comando emitido, e não por resultado: uma casa sem categoria
// de investimento devolve `marked = 0` de qualquer jeito, então um teste de
// resultado passaria igual se o `IN ()` tivesse ido ao banco.
func TestPainelEmiteAFormaCurtaSemCategoriaMarcada(t *testing.T) {
	t.Parallel()

	eachBackend(t, func(t *testing.T, s *store) {
		ctx := t.Context()
		c := montarCenarioDoPainel(t, s)
		spy := s.espiarSQL(t)

		emitido := func(t *testing.T, ids []string) comandoSQL {
			t.Helper()
			spy.ligar()
			_, err := s.transactions.SumMonthByFlow(ctx, c.casa, mesDoPainel, ids)
			require.NoError(t, err)
			cmds := spy.comandosEmitidos()
			require.Len(t, cmds, 1, "o resumo do painel é UMA consulta, sempre")
			return cmds[0]
		}

		semNada := emitido(t, nil)
		vazio := emitido(t, []string{})
		soVazias := emitido(t, []string{"", ""})

		assert.Equal(t, semNada.SQL, vazio.SQL)
		assert.Equal(t, semNada.SQL, soVazias.SQL,
			"lista só com string vazia é lista vazia: as colunas condicionais não podem entrar")
		assert.NotContains(t, semNada.SQL, "category_id IN", "IN () nunca é emitido (ADR-029f)")
		assert.NotContains(t, semNada.SQL, "NOT IN", "o painel não tem NOT IN: os marcados saem por CASE na projeção")
		assert.NotContains(t, semNada.SQL, "marked_total")
		assert.NotContains(t, semNada.SQL, "marked_cnt")
		assert.Contains(t, semNada.SQL, "SELECT kind AS kind, COUNT(*) AS cnt")
		assert.NotContains(t, strings.ToUpper(semNada.SQL), "ORDER BY",
			"sem ORDER BY: a dobra é em Go, e collation é a última diferença entre dialetos")
		assert.Equal(t, 11, semNada.Parametros)
		assert.NotContains(t, grupoDoComando(t, semNada.SQL), "account_id",
			"a conta não é chave: o lado sai por subconsulta")

		// --- com o conjunto de verdade: a forma de 5 colunas -----------------
		comIDs := emitido(t, c.marcadas)
		assert.Contains(t, comIDs.SQL, "marked_total")
		assert.Contains(t, comIDs.SQL, "marked_cnt",
			"dinheiro marcado e contagem marcada saem da MESMA varredura")
		assert.Equal(t, 15, comIDs.Parametros,
			"2 categorias em marked_total + 2 em marked_cnt + as 11 de sempre")
		assert.Equal(t, grupoDoComando(t, semNada.SQL), grupoDoComando(t, comIDs.SQL),
			"as colunas condicionais mudam a projeção, nunca a chave de agrupamento")
	})
}

// Orçamento de parâmetros MEDIDO no pior caso (molde:
// TestSetCategoryWhereCurrentInCabeNoOrcamentoDeParametros).
//
// O que não pode acontecer é o número crescer com as CONTAS da casa: o lado sai
// por subconsulta, e nenhum id de conta vira parâmetro.
func TestPainelCabeNoOrcamentoDeParametros(t *testing.T) {
	t.Parallel()

	const (
		pisoSQLite = 999
		tetoMSSQL  = 2100
	)

	eachBackend(t, func(t *testing.T, s *store) {
		ctx := t.Context()
		c := montarCenarioDoPainel(t, s)

		// Os ids não precisam existir: o que está sob teste é o COMANDO
		// emitido, não o que ele encontra. 200 é o teto real (o mesmo
		// category.MaxPerHousehold).
		marcadas := make([]string, 0, 200)
		for i := range 200 {
			marcadas = append(marcadas, fmt.Sprintf("c-marcada-%03d", i))
		}

		spy := s.espiarSQL(t)
		spy.ligar()
		_, err := s.transactions.SumMonthByFlow(ctx, c.casa, mesDoPainel, marcadas)
		require.NoError(t, err)

		cmds := spy.comandosEmitidos()
		require.Len(t, cmds, 1, "o resumo do painel é UMA consulta, sempre")
		pior := cmds[0]
		t.Logf("PIOR CASO do painel: %d parâmetros", pior.Parametros)

		assert.LessOrEqual(t, pior.Parametros, pisoSQLite,
			"o pior caso tem de caber no piso histórico de 999 do SQLite")
		assert.LessOrEqual(t, pior.Parametros, tetoMSSQL,
			"o pior caso tem de caber nos 2100 do SQL Server")
		assert.Equal(t, 411, pior.Parametros,
			"200 de marked_total + 200 de marked_cnt + 11 fixos — e NENHUM id de conta")
	})
}

// Os números do mês, por igualdade de MAPA: um fluxo a mais ou a menos falha.
//
// Compra no cartão não entra em nenhum fluxo, aporte no cartão não é marcado, e
// o pagamento da fatura entra uma vez — só a perna da conta.
func TestPainelSomaSoAMovimentacaoEOsPagamentos(t *testing.T) {
	t.Parallel()

	eachBackend(t, func(t *testing.T, s *store) {
		ctx := t.Context()
		c := montarCenarioDoPainel(t, s)

		rows, err := s.transactions.SumMonthByFlow(ctx, c.casa, mesDoPainel, c.marcadas)
		require.NoError(t, err)
		assert.Equal(t, map[string]dashboard.FlowTotals{
			transaction.KindIncome: {
				Flow: transaction.KindIncome, Count: 2, TotalCents: 600_000, MarkedCount: 1, MarkedTotalCents: 100_000,
			},
			transaction.KindExpense: {
				Flow: transaction.KindExpense, Count: 1, TotalCents: 20_000,
			},
			transaction.FlowCardPayment: {
				Flow: transaction.FlowCardPayment, Count: 1, TotalCents: 400_000,
			},
		}, porFluxo(t, rows))
	})
}

// Isolamento por casa: duas casas com dados EQUIVALENTES. Se `household_id`
// saísse do WHERE, os totais subiriam em vez de simplesmente errarem.
func TestPainelNaoVeAOutraCasa(t *testing.T) {
	t.Parallel()

	eachBackend(t, func(t *testing.T, s *store) {
		ctx := t.Context()
		c := montarCenarioDoPainel(t, s)

		// A vizinha só tem uma receita na conta corrente: as compras dela são de
		// cartão. As categorias marcadas passadas são as da casa de CÁ, e
		// nenhuma marca lançamento dela.
		dela, err := s.transactions.SumMonthByFlow(ctx, c.alheia, mesDoPainel, c.marcadas)
		require.NoError(t, err)
		assert.Equal(t, []dashboard.FlowTotals{
			{Flow: transaction.KindIncome, Count: 1, TotalCents: 500_000},
		}, dela)
	})
}

// Guardas ANTES de qualquer SQL: casa vazia e mês vazio são ERRO, e NENHUM
// comando é emitido.
//
// Mês vazio devolveria um mês inteiramente zerado em silêncio — a tela diria
// "você não gastou nada" —, e casa vazia é a porta do BOLA. Conferido pela
// contagem de comandos, e não pelo resultado: uma consulta que rodasse e
// voltasse vazia daria o mesmo `len(rows) == 0`.
func TestPainelRecusaCasaOuMesVazioSemTocarOBanco(t *testing.T) {
	t.Parallel()

	eachBackend(t, func(t *testing.T, s *store) {
		ctx := t.Context()
		c := montarCenarioDoPainel(t, s)
		spy := s.espiarSQL(t)

		casos := []struct {
			nome string
			casa string
			mes  string
		}{
			{"casa vazia", "", mesDoPainel},
			{"mês vazio", c.casa, ""},
			{"os dois vazios", "", ""},
		}
		for _, caso := range casos {
			t.Run(caso.nome, func(t *testing.T) {
				spy.ligar()
				rows, err := s.transactions.SumMonthByFlow(ctx, caso.casa, caso.mes, c.marcadas)
				require.Error(t, err)
				assert.Nil(t, rows)
				assert.Empty(t, spy.comandosEmitidos(),
					"a guarda vem ANTES do SQL: nenhum comando pode ter ido ao banco")
			})
		}
	})
}

// Acima do teto da taxonomia é transaction.ErrTooManyCategories — falha ALTA,
// sem emitir comando — e não um `IN (...)` com 201 ids que estouraria dentro
// do driver em dois dialetos só.
//
// O conjunto NÃO é fatiado: fatiar uma agregação obrigaria a somar fatias de
// dinheiro, e é assim que se passa a ter dois números para o mesmo mês.
func TestPainelRecusaCategoriasDemaisSemTocarOBanco(t *testing.T) {
	t.Parallel()

	eachBackend(t, func(t *testing.T, s *store) {
		ctx := t.Context()
		c := montarCenarioDoPainel(t, s)

		demais := make([]string, 0, 201)
		for i := range 201 {
			demais = append(demais, fmt.Sprintf("c-marcada-%03d", i))
		}

		spy := s.espiarSQL(t)
		spy.ligar()
		rows, err := s.transactions.SumMonthByFlow(ctx, c.casa, mesDoPainel, demais)
		require.ErrorIs(t, err, transaction.ErrTooManyCategories)
		assert.Nil(t, rows)
		assert.Empty(t, spy.comandosEmitidos(), "a recusa acontece antes de qualquer SQL")

		// Exatamente 200 passa — e o teto é conferido DEPOIS do dedupe: 201
		// ids com uma repetição são 200 ids, e a consulta roda.
		comRepetido := make([]string, 0, 201)
		comRepetido = append(comRepetido, demais[:200]...)
		comRepetido = append(comRepetido, demais[0])
		spy.ligar()
		_, err = s.transactions.SumMonthByFlow(ctx, c.casa, mesDoPainel, comRepetido)
		require.NoError(t, err)
		cmds := spy.comandosEmitidos()
		require.Len(t, cmds, 1)
		assert.Equal(t, 411, cmds[0].Parametros, "o id repetido não vira parâmetro a mais")
	})
}
