package report_test

import (
	"errors"
	"net/http"
	"net/url"
	"testing"

	"github.com/brunorblanck/homefinance/backend/internal/category"
	"github.com/brunorblanck/homefinance/backend/internal/platform/httpserver"
	"github.com/brunorblanck/homefinance/backend/internal/report"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// O contrato das duas rotas depois do isolamento (spec 0011), visto do handler.

// `accountGroup` deixou de existir: qualquer valor, inclusive os que eram
// válidos, os hostis e a chave repetida, é ignorado como chave desconhecida. A
// resposta é BYTE A BYTE a do pedido sem ele, e nada do cartão é consultado.
func TestHandlerParametroDeLadoNaoTrazCartao(t *testing.T) {
	t.Parallel()

	montar := func(t *testing.T) *httpAmbiente {
		a := novoHTTPAmbiente(t)
		a.ledger.rows = []report.CategoryTotal{linha(nil, 2_000, 1), pagamento(3_000, 1)}
		a.ledger.rowsCartao = []report.CategoryTotal{linha(nil, 987_654, 1)}
		return a
	}
	referencia := montar(t).chamar(t, minhaCasa, rotaMovimentacao+"?month=2026-09")
	require.Equal(t, http.StatusOK, referencia.Code)
	assert.NotContains(t, referencia.Body.String(), "accountGroup")

	for _, extra := range []string{
		"accountGroup=credit", "accountGroup=debit", "accountGroup=", "accountGroup=CREDIT",
		"accountGroup=credit&accountGroup=debit", "scope=card", "accountId=meu-cartao",
		"accountGroup=" + url.QueryEscape("'; DROP TABLE transactions;--"),
	} {
		t.Run(extra, func(t *testing.T) {
			t.Parallel()
			a := montar(t)
			rec := a.chamar(t, minhaCasa, rotaMovimentacao+"?month=2026-09&"+extra)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, referencia.Body.String(), rec.Body.String())
			assert.Empty(t, a.ledger.chamadasCartao)
			assert.Len(t, a.ledger.chamadas, 1)
		})
	}
}

// A forma exata do item de pagamento e do relatório do cartão.
func TestHandlerFormaDoJSONDoIsolamento(t *testing.T) {
	t.Parallel()

	t.Run("pagamento de fatura", func(t *testing.T) {
		t.Parallel()
		a := novoHTTPAmbiente(t)
		a.ledger.rows = []report.CategoryTotal{pagamento(3_000, 2)}
		rec := a.chamar(t, minhaCasa, rotaMovimentacao+"?month=2026-09")
		require.Equal(t, http.StatusOK, rec.Code)
		assert.JSONEq(t, `{"month":"2026-09","kind":"expense","totalCents":3000,"count":2,
			"items":[{"bucket":"card_payment","categoryId":null,"name":null,"archivedAt":null,
				"totalCents":3000,"count":2,"shareBp":10000,
				"directCents":3000,"directCount":2,"directShareBp":10000,"children":[]}]}`, rec.Body.String())
	})

	t.Run("cartão", func(t *testing.T) {
		t.Parallel()
		a := novoHTTPAmbiente(t)
		g := a.categoria(minhaCasa, "11111111-1111-7111-8111-000000000001", "Casa", category.KindExpense, nil, false)
		a.ledger.rowsCartao = []report.CategoryTotal{linha(ptr(g.ID), 1_000, 1), linhaFluxo("income", nil, 400, 2)}
		rec := a.chamar(t, minhaCasa, rotaCartao+"?month=2026-09")
		require.Equal(t, http.StatusOK, rec.Code)
		assert.JSONEq(t, `{"month":"2026-09","totalCents":1000,"count":1,
			"items":[{"bucket":"category","categoryId":"11111111-1111-7111-8111-000000000001","name":"Casa","archivedAt":null,
				"totalCents":1000,"count":1,"shareBp":10000,
				"directCents":1000,"directCount":1,"directShareBp":10000,"children":[]}],
			"credits":{"totalCents":400,"count":2}}`, rec.Body.String())
	})

	t.Run("cartão vazio", func(t *testing.T) {
		t.Parallel()
		rec := novoHTTPAmbiente(t).chamar(t, minhaCasa, rotaCartao+"?month=2026-09")
		require.Equal(t, http.StatusOK, rec.Code)
		assert.JSONEq(t, `{"month":"2026-09","totalCents":0,"count":0,"items":[],"credits":{"totalCents":0,"count":0}}`, rec.Body.String())
	})
}

// Recusas da rota do cartão: 401 antes de 400, mês malformado com a redação das
// outras telas, 500 genérico. Nenhuma recusa consulta o banco.
func TestHandlerCartaoRecusas(t *testing.T) {
	t.Parallel()

	t.Run("sem sessão", func(t *testing.T) {
		t.Parallel()
		a := novoHTTPAmbiente(t)
		rec := a.chamar(t, "", rotaCartao+"?month=2026-13")
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
		codigo, _ := corpoDeErro(t, rec)
		assert.Equal(t, httpserver.CodeUnauthenticated, codigo)
		assert.Empty(t, a.ledger.chamadasCartao)
	})

	for _, query := range []string{"", "?month=", "?month=2026-13", "?month=2026-9", "?month=%202026-09", "?month=2026-09%27--"} {
		t.Run("mês inválido "+query, func(t *testing.T) {
			t.Parallel()
			a := novoHTTPAmbiente(t)
			rec := a.chamar(t, minhaCasa, rotaCartao+query)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			_, campos := corpoDeErro(t, rec)
			assert.Equal(t, map[string]string{"month": "Informe o mês no formato AAAA-MM."}, campos)
			assert.Empty(t, a.ledger.chamadasCartao)
		})
	}

	t.Run("erro interno", func(t *testing.T) {
		t.Parallel()
		a := novoHTTPAmbiente(t)
		a.ledger.errCartao = errors.New("dial tcp: connection refused")
		rec := a.chamar(t, minhaCasa, rotaCartao+"?month=2026-09")
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.Equal(t, `{"error":{"code":"INTERNAL_ERROR","message":"Erro interno."}}`, rec.Body.String())
		assert.Contains(t, a.logs.String(), `"operacao":"relatório do cartão por categoria"`)
	})
}

// A casa é a do TOKEN, e nenhum outro parâmetro muda a consulta do cartão.
func TestHandlerCartaoIgnoraParametrosAlheios(t *testing.T) {
	t.Parallel()
	a := novoHTTPAmbiente(t)
	q := url.Values{
		"month": {"2026-09"}, "householdId": {outraCasa}, "household_id": {outraCasa},
		"accountId": {"cartao-alheio"}, "categoryId": {"x"}, "kind": {"income", "expense"},
	}
	rec := a.chamar(t, minhaCasa, rotaCartao+"?"+q.Encode())
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []chamadaCartao{{minhaCasa, "2026-09"}}, a.ledger.chamadasCartao)
	assert.NotContains(t, rec.Body.String(), outraCasa)
}
