package transaction_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brunorblanck/homefinance/backend/internal/account"
	"github.com/brunorblanck/homefinance/backend/internal/audit"
	"github.com/brunorblanck/homefinance/backend/internal/category"
	"github.com/brunorblanck/homefinance/backend/internal/civil"
	"github.com/brunorblanck/homefinance/backend/internal/classify"
	"github.com/brunorblanck/homefinance/backend/internal/platform/config"
	"github.com/brunorblanck/homefinance/backend/internal/platform/httpserver"
	"github.com/brunorblanck/homefinance/backend/internal/platform/logging"
	"github.com/brunorblanck/homefinance/backend/internal/platform/storage"
	"github.com/brunorblanck/homefinance/backend/internal/platform/storage/gormstore"
	"github.com/brunorblanck/homefinance/backend/internal/textnorm"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Spec 0011: movimentação e cartão são dois lados que não se misturam. O ponto
// de contato é o pagamento de fatura, que é despesa da movimentação.

// marcaDoCartao está na descrição de TODA linha de cartão do cenário: procurar
// por ela no corpo inteiro pega vazamento em qualquer campo.
const marcaDoCartao = "SEGREDOCARTAO"

func (a *ambiente) comCategoria(t transaction.Transaction, categoriaID string) transaction.Transaction {
	t.CategoryID = &categoriaID
	a.repo.linhas[t.ID] = t
	return t
}

func linhaDoCartao(texto string) string { return marcaDoCartao + " " + texto }

// cenarioDosDoisLados semeia setembro com os dois lados em duas casas.
//
//	movimentação: salário 5.000,00; mercado 300,00; padaria 30,00 (sem
//	  categoria); aporte 2.000,00; transferência conta→poupança 800,00 (2
//	  pernas); pagamento de fatura 450,00; saque do cartão, perna da conta 90,00
//	cartão: compra mercado 120,00; compra na filha ARQUIVADA 40,00; compra sem
//	  categoria 15,00 em cartão ARQUIVADO; aporte 60,00; estorno 25,00
func cenarioDosDoisLados(t *testing.T, amb *ambiente) map[string]transaction.Transaction {
	t.Helper()

	amb.conta(minhaCasa, "acc-conta", "Conta", account.KindChecking)
	amb.conta(minhaCasa, "acc-poup", "Poupança", account.KindSavings)
	amb.conta(minhaCasa, "acc-card", "Cartão", account.KindCreditCard)
	velho := amb.conta(minhaCasa, "acc-card-velho", "Cartão velho", account.KindCreditCard)
	velho.ArchivedAt = &agora
	amb.contas.add(velho)

	amb.categoria(minhaCasa, "cat-mercado", "Mercado", category.KindExpense)
	amb.categorias.add(category.Category{
		ID: "cat-feira", HouseholdID: minhaCasa, Name: "Feira", NameNorm: "feira",
		Kind: category.KindExpense, ParentID: ptr("cat-mercado"), ArchivedAt: &agora,
	})
	amb.categoria(minhaCasa, "cat-cdb", "CDB", category.KindInvestment)
	amb.categoria(minhaCasa, "cat-salario", "Salário", category.KindIncome)

	l := map[string]transaction.Transaction{}
	l["salario"] = amb.comCategoria(amb.lancamento(minhaCasa, "acc-conta", transaction.KindIncome, "Salário", 5_000_00, 5), "cat-salario")
	l["mercado"] = amb.comCategoria(amb.lancamento(minhaCasa, "acc-conta", transaction.KindExpense, "Mercado", 300_00, 6), "cat-mercado")
	l["padaria"] = amb.lancamento(minhaCasa, "acc-conta", transaction.KindExpense, "Padaria", 30_00, 7)
	l["aporte"] = amb.comCategoria(amb.lancamento(minhaCasa, "acc-conta", transaction.KindExpense, "CDB", 2_000_00, 8), "cat-cdb")
	amb.parDeTransferencia(minhaCasa, "acc-conta", "acc-poup", 800_00, 9, "g-poup")

	pag, pagIn := amb.parDeTransferencia(minhaCasa, "acc-conta", "acc-card", 450_00, 10, "g-fatura")
	l["pagamento"], l["pagamentoNoCartao"] = pag, amb.marcar(pagIn)
	saqueOut, saqueIn := amb.parDeTransferencia(minhaCasa, "acc-card", "acc-conta", 90_00, 11, "g-saque")
	l["saqueNoCartao"], l["saque"] = amb.marcar(saqueOut), saqueIn

	l["compra"] = amb.comCategoria(amb.lancamento(minhaCasa, "acc-card", transaction.KindExpense, linhaDoCartao("mercado"), 120_00, 6), "cat-mercado")
	l["compraArquivada"] = amb.comCategoria(amb.lancamento(minhaCasa, "acc-card", transaction.KindExpense, linhaDoCartao("feira"), 40_00, 6), "cat-feira")
	l["compraSemCategoria"] = amb.lancamento(minhaCasa, "acc-card-velho", transaction.KindExpense, linhaDoCartao("loja"), 15_00, 6)
	l["aporteNoCartao"] = amb.comCategoria(amb.lancamento(minhaCasa, "acc-card", transaction.KindExpense, linhaDoCartao("cdb"), 60_00, 8), "cat-cdb")
	l["estorno"] = amb.lancamento(minhaCasa, "acc-card", transaction.KindIncome, linhaDoCartao("estorno"), 25_00, 12)

	amb.conta(outraCasa, "acc-x", "Conta dela", account.KindChecking)
	amb.conta(outraCasa, "acc-card-x", "Cartão dela", account.KindCreditCard)
	amb.categoria(outraCasa, "cat-x", "Mercado dela", category.KindExpense)
	amb.parDeTransferencia(outraCasa, "acc-x", "acc-card-x", 999_00, 10, "g-alheio")
	l["compraAlheia"] = amb.lancamento(outraCasa, "acc-card-x", transaction.KindExpense, "ALHEIA", 77_00, 6)
	return l
}

func (a *ambiente) marcar(t transaction.Transaction) transaction.Transaction {
	t.Description = linhaDoCartao(t.Description)
	a.repo.linhas[t.ID] = t
	return t
}

func idsDe(itens []transaction.View) []string {
	out := make([]string, 0, len(itens))
	for _, i := range itens {
		out = append(out, i.ID)
	}
	return out
}

// Critérios 1, 3 e 5: nenhum recorte traz cartão; os quatro grupos particionam;
// `card_payment` está contido em `expense`; lista e resumo falam do mesmo.
func TestMovimentacaoNaoTrazCartaoESomaOPagamentoEmDespesas(t *testing.T) {
	t.Parallel()

	amb := novoAmbiente(t)
	l := cenarioDosDoisLados(t, amb)

	casos := map[string]struct{ count, income, expense, semCategoria int64 }{
		"":                               {count: 8, income: 5_000_00, expense: 780_00, semCategoria: 1},
		transaction.KindGroupIncome:      {count: 1, income: 5_000_00},
		transaction.KindGroupExpense:     {count: 3, expense: 780_00, semCategoria: 1},
		transaction.KindGroupCardPayment: {count: 1, expense: 450_00},
		transaction.KindGroupTransfer:    {count: 3},
		transaction.KindGroupInvestment:  {count: 1},
	}
	var soma int64
	for grupo, c := range casos {
		v := listar(t, amb, grupo)
		assert.Len(t, v.Items, int(c.count), "lista sob %q", grupo)
		assert.Equal(t, transaction.SummaryView{
			IncomeCents: c.income, ExpenseCents: c.expense, NetCents: c.income - c.expense,
			Count: c.count, UncategorizedCount: c.semCategoria, InvestedCents: 2_000_00,
		}, v.Summary, "resumo sob %q", grupo)
		if grupo != "" && grupo != transaction.KindGroupCardPayment {
			soma += v.Summary.Count
		}
		for _, item := range v.Items {
			assert.NotContains(t, item.Description, marcaDoCartao)
			assert.Equal(t, item.ID == l["pagamento"].ID, item.CardPayment, "só o pagamento é marcado")
		}
	}
	assert.EqualValues(t, 8, soma, "os quatro grupos particionam a janela")
	for _, e := range amb.repo.escopos {
		assert.Equal(t, transaction.ScopeLedger, e)
	}

	pagos := listar(t, amb, transaction.KindGroupCardPayment)
	assert.Equal(t, []string{l["pagamento"].ID}, idsDe(pagos.Items))
	assert.Equal(t, transaction.KindTransferOut, pagos.Items[0].Kind, "o kind não é projetado")

	// Com categoria, o pagamento sai da lista e da despesa: ele não tem uma.
	v, err := amb.svc.List(t.Context(), ator(minhaCasa), transaction.ListInput{Month: "2026-09", CategoryID: "cat-mercado"})
	require.NoError(t, err)
	assert.Equal(t, []string{l["mercado"].ID}, idsDe(v.Items))
	assert.EqualValues(t, 300_00, v.Summary.ExpenseCents)
}

// Critério 6: parear o pagamento importado como despesa não muda Despesas nem a
// contagem — ele só troca de linha.
func TestParearPagamentoNaoMudaDespesas(t *testing.T) {
	t.Parallel()

	amb := novoAmbienteTransacional(t)
	amb.conta(minhaCasa, "acc-conta", "Conta", account.KindChecking)
	amb.conta(minhaCasa, "acc-card", "Cartão", account.KindCreditCard)
	amb.palavraDeConta(minhaCasa, "acc-card", "fatura")
	amb.lancamento(minhaCasa, "acc-conta", transaction.KindExpense, "Padaria", 30_00, 7)
	pago := amb.lancamento(minhaCasa, "acc-conta", transaction.KindExpense, "Pagamento de fatura", 450_00, 10)
	amb.lancamento(minhaCasa, "acc-card", transaction.KindIncome, linhaDoCartao("recebido"), 450_00, 10)

	antes := listar(t, amb, transaction.KindGroupExpense)
	r, err := amb.svc.DetectTransfers(t.Context(), ator(minhaCasa), transaction.TransferDetectInput{Month: "2026-09"})
	require.NoError(t, err)
	require.EqualValues(t, 1, r.CardPaymentsPaired)
	depois := listar(t, amb, transaction.KindGroupExpense)

	assert.EqualValues(t, 480_00, antes.Summary.ExpenseCents)
	assert.Equal(t, antes.Summary.ExpenseCents, depois.Summary.ExpenseCents)
	assert.Equal(t, antes.Summary.Count, depois.Summary.Count)
	assert.ElementsMatch(t, idsDe(antes.Items), idsDe(depois.Items))
	assert.EqualValues(t, 1, depois.Summary.UncategorizedCount, "pagamento não é pendência")

	view, err := amb.svc.ByID(t.Context(), ator(minhaCasa), pago.ID)
	require.NoError(t, err)
	assert.True(t, view.CardPayment)

	// PATCH em pagamento segue 422; DELETE leva o par inteiro.
	amb.categoria(minhaCasa, "cat-1", "Mercado", category.KindExpense)
	_, err = amb.svc.UpdateCategory(t.Context(), ator(minhaCasa), pago.ID, "cat-1")
	require.ErrorIs(t, err, transaction.ErrCategoryOnTransfer)
}

// Casos de abuso: nenhum parâmetro inventado troca o lado de uma rota.
func TestParametroDesconhecidoNaoTrocaOLado(t *testing.T) {
	t.Parallel()

	amb := novoHTTPAmbiente(t)
	cenarioDosDoisLados(t, amb.ambiente)

	extras := "&scope=card&accountGroup=credit&Scope=card&lado=card&uncategorized=true"
	for rota, h := range map[string]http.HandlerFunc{
		"/transactions": amb.handler.List,
		"/transfers":    amb.handler.ListTransfers,
	} {
		limpo := amb.chamar(t, minhaCasa, http.MethodGet, rota+"?month=2026-09", "", h)
		sujo := amb.chamar(t, minhaCasa, http.MethodGet, rota+"?month=2026-09"+extras, "", h)
		require.Equal(t, http.StatusOK, sujo.Code, sujo.Body.String())
		assert.JSONEq(t, limpo.Body.String(), sujo.Body.String(), rota)
		assert.NotContains(t, sujo.Body.String(), marcaDoCartao)
		assert.NotContains(t, sujo.Body.String(), "ALHEIA")
	}

	limpo := amb.chamar(t, minhaCasa, http.MethodGet, "/card/transactions?month=2026-09", "", amb.handler.ListCard)
	sujo := amb.chamar(t, minhaCasa, http.MethodGet,
		"/card/transactions?month=2026-09&scope=ledger&accountId=acc-conta&kindGroup=transfer", "", amb.handler.ListCard)
	require.Equal(t, http.StatusOK, sujo.Code, sujo.Body.String())
	assert.JSONEq(t, limpo.Body.String(), sujo.Body.String())
}

// Critério 15: cartão, conta alheia e inexistente dão o MESMO 404, byte a byte.
func TestContaDeCartaoE404IdenticoAoDaInexistente(t *testing.T) {
	t.Parallel()

	amb := novoHTTPAmbiente(t)
	cenarioDosDoisLados(t, amb.ambiente)

	casos := map[string]struct {
		alvo string
		h    http.HandlerFunc
	}{
		"transactions":            {"/transactions?month=2026-09&accountId=%s", amb.handler.List},
		"transfers":               {"/transfers?month=2026-09&accountId=%s", amb.handler.ListTransfers},
		"transfers, contraparte":  {"/transfers?month=2026-09&accountId=acc-conta&counterpartAccountId=%s", amb.handler.ListTransfers},
		"transfers, com par real": {"/transfers?month=2026-09&accountId=%s&counterpartAccountId=acc-conta", amb.handler.ListTransfers},
	}
	for nome, c := range casos {
		pedir := func(conta string) string {
			rec := amb.chamar(t, minhaCasa, http.MethodGet, fmt.Sprintf(c.alvo, conta), "", c.h)
			require.Equal(t, http.StatusNotFound, rec.Code, "%s com %s: %s", nome, conta, rec.Body.String())
			return rec.Body.String()
		}
		inexistente := pedir("acc-nao-existe")
		for _, conta := range []string{"acc-card", "acc-card-velho", "acc-x", "acc-card-x"} {
			assert.Equal(t, inexistente, pedir(conta), "%s com %s", nome, conta)
		}
	}
	assert.Zero(t, amb.repo.listagens, "o 404 vem antes de qualquer lista")
}

// Critério 7: o par que toca cartão não aparece em bloco nenhum de /transfers,
// nem paginando de um em um.
func TestTransfersNaoMostraParComCartao(t *testing.T) {
	t.Parallel()

	amb := novoAmbiente(t)
	cenarioDosDoisLados(t, amb)

	var grupos []string
	cursor := ""
	for range 10 {
		v, err := amb.svc.ListTransfers(t.Context(), ator(minhaCasa),
			transaction.TransferListInput{Month: "2026-09", Limit: 1, Cursor: cursor})
		require.NoError(t, err)
		for _, i := range v.Items {
			grupos = append(grupos, i.GroupID)
		}
		require.Len(t, v.Pairs, 1)
		require.Len(t, v.Balances, 2)
		for _, b := range v.Balances {
			assert.NotEqual(t, "acc-card", b.AccountID)
		}
		if v.NextCursor == nil {
			break
		}
		cursor = *v.NextCursor
	}
	assert.Equal(t, []string{"g-poup"}, grupos)
}

// Critério 18: a detecção converte os dois tipos de par e responde só sobre a
// movimentação. Quem casa aqui é a ENTRADA NO CARTÃO, que é o caso em que o
// texto dela poderia escapar por matchedKeyword.
func TestDetectSeparaPagamentosENaoExpoeOCartao(t *testing.T) {
	t.Parallel()

	schemas := schemasDoContrato(t)
	amb := novoHTTPAmbienteTransacional(t)
	amb.conta(minhaCasa, "acc-conta", "Conta", account.KindChecking)
	amb.conta(minhaCasa, "acc-poup", "Poupança", account.KindSavings)
	amb.conta(minhaCasa, "acc-card", "Cartão", account.KindCreditCard)
	amb.palavraDeConta(minhaCasa, "acc-conta", "recebido")
	amb.palavraDeConta(minhaCasa, "acc-poup", "poupanca")

	saida := amb.lancamento(minhaCasa, "acc-conta", transaction.KindExpense, "Boleto banco", 450_00, 10)
	entrada := amb.lancamento(minhaCasa, "acc-card", transaction.KindIncome, linhaDoCartao("recebido"), 450_00, 11)
	guardado := amb.lancamento(minhaCasa, "acc-conta", transaction.KindExpense, "Para poupanca", 100_00, 12)
	amb.lancamento(minhaCasa, "acc-poup", transaction.KindIncome, "Chegou", 100_00, 12)
	// Sem espelho: a do cartão some, a da conta é contada.
	orfaoCartao := amb.lancamento(minhaCasa, "acc-card", transaction.KindIncome, linhaDoCartao("recebido orfao"), 33_00, 20)
	orfaoConta := amb.lancamento(minhaCasa, "acc-conta", transaction.KindExpense, "Para poupanca de novo", 44_00, 20)

	previa := amb.chamar(t, minhaCasa, http.MethodPost, "/transfers/detect", `{"month":"2026-09","dryRun":true}`, amb.handler.DetectTransfers)
	require.Equal(t, http.StatusOK, previa.Code, previa.Body.String())
	conferirContrato(t, schemas, "TransferDetectResult", previa.Body.Bytes())
	corpo := previa.Body.String()
	for _, proibido := range []string{marcaDoCartao, "acc-card", entrada.ID, orfaoCartao.ID, "2026-09-11"} {
		assert.NotContains(t, corpo, proibido)
	}

	var view transaction.TransferDetectView
	require.NoError(t, json.Unmarshal(previa.Body.Bytes(), &view))
	assert.EqualValues(t, 1, view.Paired)
	assert.EqualValues(t, 1, view.CardPaymentsPaired)
	assert.EqualValues(t, 1, view.Unpaired)
	require.Len(t, view.Items, 1)
	assert.Equal(t, guardado.ID, view.Items[0].OutTransactionID)
	require.Len(t, view.UnpairedItems, 1)
	assert.Equal(t, orfaoConta.ID, view.UnpairedItems[0].ID)
	assert.Equal(t, []transaction.TransferDetectCardPaymentView{{
		TransactionID: saida.ID, OccurredOn: civil.MustNew(2026, 9, 10), AccountID: "acc-conta",
		AccountName: "Conta", AmountCents: 450_00, Description: "Boleto banco",
		MatchedKeyword: "recebido", MatchScore: 100,
	}}, view.CardPayments)
	var bruto struct {
		CardPayments []json.RawMessage `json:"cardPayments"`
	}
	require.NoError(t, json.Unmarshal(previa.Body.Bytes(), &bruto))
	conferirContrato(t, schemas, "TransferDetectCardPayment", bruto.CardPayments[0])
	assert.Zero(t, amb.repo.conversoes, "a prévia não escreve")

	real := amb.chamar(t, minhaCasa, http.MethodPost, "/transfers/detect", `{"month":"2026-09","dryRun":false}`, amb.handler.DetectTransfers)
	require.Equal(t, http.StatusOK, real.Code, real.Body.String())
	assert.JSONEq(t, `{"month":"2026-09","paired":1,"unpaired":1,"items":[],"unpairedItems":[],
		"cardPaymentsPaired":1,"cardPayments":[]}`, real.Body.String())
	assert.Equal(t, transaction.KindTransferIn, amb.repo.linhas[entrada.ID].Kind, "o lado do cartão também é convertido")
	assert.NotContains(t, amb.logs.String(), marcaDoCartao)
	assert.Contains(t, amb.logs.String(), `"card_payments_paired":1`)

	denovo := amb.chamar(t, minhaCasa, http.MethodPost, "/transfers/detect", `{"month":"2026-09","dryRun":false}`, amb.handler.DetectTransfers)
	assert.Contains(t, denovo.Body.String(), `"cardPaymentsPaired":0`)
}

// Critérios 2, 8, 9, 10 e 13 do lado da lista.
func TestListCardTrazSoCartaoComOTotalDoMesmoFiltro(t *testing.T) {
	t.Parallel()

	amb := novoAmbiente(t)
	l := cenarioDosDoisLados(t, amb)

	casos := map[string]struct {
		in    transaction.CardListInput
		ids   []string
		total int64
	}{
		"padrão são as compras, com aporte e cartão arquivado": {
			transaction.CardListInput{},
			[]string{l["compra"].ID, l["compraArquivada"].ID, l["compraSemCategoria"].ID, l["aporteNoCartao"].ID}, 235_00,
		},
		"expense explícito": {
			transaction.CardListInput{Kind: "expense"},
			[]string{l["compra"].ID, l["compraArquivada"].ID, l["compraSemCategoria"].ID, l["aporteNoCartao"].ID}, 235_00,
		},
		"créditos à parte, sem o pagamento já pareado": {
			transaction.CardListInput{Kind: "income"}, []string{l["estorno"].ID}, 25_00,
		},
		"grupo inclui a filha arquivada": {
			transaction.CardListInput{CategoryID: "cat-mercado"}, []string{l["compra"].ID, l["compraArquivada"].ID}, 160_00,
		},
		"folha arquivada": {
			transaction.CardListInput{CategoryID: "cat-feira"}, []string{l["compraArquivada"].ID}, 40_00,
		},
		"categoria de investimento": {
			transaction.CardListInput{CategoryID: "cat-cdb"}, []string{l["aporteNoCartao"].ID}, 60_00,
		},
		"sem categoria": {
			transaction.CardListInput{Uncategorized: true}, []string{l["compraSemCategoria"].ID}, 15_00,
		},
		"sem categoria, créditos": {
			transaction.CardListInput{Uncategorized: true, Kind: "income"}, []string{l["estorno"].ID}, 25_00,
		},
		"categoria sem linha de cartão": {
			transaction.CardListInput{CategoryID: "cat-salario"}, []string{}, 0,
		},
	}
	for nome, c := range casos {
		c.in.Month = "2026-09"
		v, err := amb.svc.ListCard(t.Context(), ator(minhaCasa), c.in)
		require.NoError(t, err, nome)
		assert.ElementsMatch(t, c.ids, idsDe(v.Items), nome)
		assert.Equal(t, transaction.CardTotalsView{TotalCents: c.total, Count: int64(len(c.ids))}, v.Summary, nome)
		for _, i := range v.Items {
			assert.Contains(t, i.Description, marcaDoCartao)
			assert.False(t, i.CardPayment)
		}
	}
	for _, e := range amb.repo.escopos {
		assert.Equal(t, transaction.ScopeCard, e)
	}
}

// Critério 14: as três compras do dia 6 dividem a data com uma linha da conta.
// De uma em uma, nenhuma repete nem some, e o total é sempre o da janela.
func TestListCardPaginaSemRepetirNemPerder(t *testing.T) {
	t.Parallel()

	amb := novoAmbiente(t)
	cenarioDosDoisLados(t, amb)

	vistos := map[string]bool{}
	cursor := ""
	for range 10 {
		v, err := amb.svc.ListCard(t.Context(), ator(minhaCasa),
			transaction.CardListInput{Month: "2026-09", Limit: 1, Cursor: cursor})
		require.NoError(t, err)
		require.Len(t, v.Items, 1)
		require.False(t, vistos[v.Items[0].ID], "linha repetida")
		vistos[v.Items[0].ID] = true
		assert.EqualValues(t, 235_00, v.Summary.TotalCents)
		if v.NextCursor == nil {
			break
		}
		cursor = *v.NextCursor
	}
	assert.Len(t, vistos, 4)
}

func TestListCardHandlerValidaTudoNaBorda(t *testing.T) {
	t.Parallel()

	casos := map[string]struct{ query, campo string }{
		"sem mês":                      {"", "month"},
		"mês vazio":                    {"month=", "month"},
		"mês 13":                       {"month=2026-13", "month"},
		"perna de transferência":       {"month=2026-09&kind=transfer_in", "kind"},
		"caixa trocada":                {"month=2026-09&kind=EXPENSE", "kind"},
		"injeção no kind":              {"month=2026-09&kind=" + url.QueryEscape(lixoSQL), "kind"},
		"uncategorized=false":          {"month=2026-09&uncategorized=false", "uncategorized"},
		"uncategorized=1":              {"month=2026-09&uncategorized=1", "uncategorized"},
		"uncategorized=TRUE":           {"month=2026-09&uncategorized=TRUE", "uncategorized"},
		"uncategorized com categoria":  {"month=2026-09&uncategorized=true&categoryId=cat-mercado", "uncategorized"},
		"limite acima do teto":         {"month=2026-09&limit=101", "limit"},
		"limite zero":                  {"month=2026-09&limit=0", "limit"},
		"cursor malformado, sem campo": {"month=2026-09&cursor=forjado", ""},
	}
	for nome, c := range casos {
		t.Run(nome, func(t *testing.T) {
			t.Parallel()
			amb := novoHTTPAmbiente(t)
			cenarioDosDoisLados(t, amb.ambiente)
			rec := amb.chamar(t, minhaCasa, http.MethodGet, "/card/transactions?"+c.query, "", amb.handler.ListCard)
			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			codigo, campos := corpoDeErro(t, rec)
			assert.Equal(t, httpserver.CodeValidationFailed, codigo)
			if c.campo == "" {
				assert.Empty(t, campos)
			} else {
				require.Len(t, campos, 1)
				assert.Contains(t, campos, c.campo)
			}
			assert.NotContains(t, rec.Body.String(), lixoSQL)
			assert.Zero(t, amb.repo.listagens)
			assert.Empty(t, amb.repo.resumosPedidos)
		})
	}
}

func TestListCardHandlerIsolaACasaECumpreOContrato(t *testing.T) {
	t.Parallel()

	schemas := schemasDoContrato(t)
	amb := novoHTTPAmbiente(t)
	cenarioDosDoisLados(t, amb.ambiente)
	pedir := func(casa, extra string) (int, string) {
		rec := amb.chamar(t, casa, http.MethodGet, "/card/transactions?month=2026-09"+extra, "", amb.handler.ListCard)
		return rec.Code, rec.Body.String()
	}

	codigo, corpo := pedir("", "")
	assert.Equal(t, http.StatusUnauthorized, codigo, corpo)

	codigo, inexistente := pedir(minhaCasa, "&categoryId=cat-nao-existe")
	assert.Equal(t, http.StatusNotFound, codigo)
	codigo, alheia := pedir(minhaCasa, "&categoryId=cat-x")
	assert.Equal(t, http.StatusNotFound, codigo)
	assert.Equal(t, inexistente, alheia)

	codigo, corpo = pedir(minhaCasa, "")
	require.Equal(t, http.StatusOK, codigo, corpo)
	assert.NotContains(t, corpo, "ALHEIA")
	conferirContrato(t, schemas, "CardTransactionList", []byte(corpo))
	var lista struct {
		Items   []json.RawMessage `json:"items"`
		Summary json.RawMessage   `json:"summary"`
	}
	require.NoError(t, json.Unmarshal([]byte(corpo), &lista))
	conferirContrato(t, schemas, "Transaction", lista.Items[0])
	conferirContrato(t, schemas, "CardTotals", lista.Summary)

	// Vazio vale o mesmo que ausente, nos opcionais.
	codigo, vazios := pedir(minhaCasa, "&kind=&categoryId=&uncategorized=&limit=&cursor=")
	require.Equal(t, http.StatusOK, codigo, vazios)
	assert.JSONEq(t, corpo, vazios)

	codigo, corpo = pedir(outraCasa, "")
	require.Equal(t, http.StatusOK, codigo)
	assert.NotContains(t, corpo, marcaDoCartao)
	assert.Contains(t, corpo, "ALHEIA")
}

// O serviço recusa por conta própria o que a borda já recusou: falha fechada
// para quem o chamar por outro caminho.
func TestListCardServicoFalhaFechado(t *testing.T) {
	t.Parallel()

	amb := novoAmbiente(t)
	cenarioDosDoisLados(t, amb)
	_, err := amb.svc.ListCard(t.Context(), ator(minhaCasa), transaction.CardListInput{Month: "2026-09", Kind: "transfer_out"})
	require.ErrorIs(t, err, transaction.ErrInvalidCardKind)
	assert.NotContains(t, err.Error(), "transfer_out")
	_, err = amb.svc.ListCard(t.Context(), ator(minhaCasa),
		transaction.CardListInput{Month: "2026-09", CategoryID: "cat-mercado", Uncategorized: true})
	require.ErrorIs(t, err, transaction.ErrUncategorizedWithCategory)
	_, err = amb.svc.ListCard(t.Context(), transaction.Actor{}, transaction.CardListInput{Month: "2026-09"})
	require.ErrorIs(t, err, transaction.ErrNotFound)

	amb.repo.resumoForcado = &transaction.Summary{ByKind: []transaction.SummaryKindTotals{
		{Kind: transaction.KindExpense, Count: 1, TotalCents: -1},
	}}
	_, err = amb.svc.ListCard(t.Context(), ator(minhaCasa), transaction.CardListInput{Month: "2026-09"})
	require.Error(t, err, "total negativo é corrupção, nunca é publicado")
}

// Critério 11: cada rota lê, conta, mostra e grava só o seu lado.
func TestAutoCategorizeDeUmLadoNaoTocaNoOutro(t *testing.T) {
	t.Parallel()

	amb := novoHTTPAmbiente(t)
	amb.conta(minhaCasa, "acc-conta", "Conta", account.KindChecking)
	amb.conta(minhaCasa, "acc-card", "Cartão", account.KindCreditCard)
	amb.categoria(minhaCasa, "cat-1", "Mercado", category.KindExpense)
	amb.palavraDeCategoria(minhaCasa, "cat-1", "supermercado")
	daConta := amb.lancamento(minhaCasa, "acc-conta", transaction.KindExpense, "Supermercado A", 10_00, 3)
	doCartao := amb.lancamento(minhaCasa, "acc-card", transaction.KindExpense, "Supermercado B", 20_00, 3)
	amb.conta(outraCasa, "acc-card-x", "Cartão dela", account.KindCreditCard)
	alheia := amb.lancamento(outraCasa, "acc-card-x", transaction.KindExpense, "Supermercado C", 20_00, 3)
	categoriaDe := func(t transaction.Transaction) *string { return amb.repo.linhas[t.ID].CategoryID }

	const rota = "/card/transactions/auto-categorize"
	previa := amb.chamar(t, minhaCasa, http.MethodPost, rota, `{"month":"2026-09","dryRun":true}`, amb.handler.AutoCategorizeCard)
	require.Equal(t, http.StatusOK, previa.Code, previa.Body.String())
	conferirContrato(t, schemasDoContrato(t), "AutoCategorizeResult", previa.Body.Bytes())
	assert.Contains(t, previa.Body.String(), doCartao.ID)
	assert.NotContains(t, previa.Body.String(), daConta.ID)
	assert.Nil(t, categoriaDe(doCartao))
	assert.Empty(t, amb.auditor.registros, "a prévia não escreve, então não deixa rastro")

	real := amb.chamar(t, minhaCasa, http.MethodPost, rota, `{"month":"2026-09","dryRun":false}`, amb.handler.AutoCategorizeCard)
	require.Equal(t, http.StatusOK, real.Code, real.Body.String())
	assert.Contains(t, real.Body.String(), `"categorized":1`)
	assert.Equal(t, ptr("cat-1"), categoriaDe(doCartao))
	assert.Nil(t, categoriaDe(daConta), "a rota do cartão não alcança a conta")
	assert.Nil(t, categoriaDe(alheia))
	assert.Equal(t, []string{"transaction.card_auto_categorized"}, amb.auditor.acoes())

	// E o contrário: com o cartão pendente de novo, a rota da movimentação não o vê.
	amb.repo.linhas[doCartao.ID] = doCartao
	daMovimentacao := amb.chamar(t, minhaCasa, http.MethodPost, "/transactions/auto-categorize",
		`{"month":"2026-09","dryRun":false}`, amb.handler.AutoCategorize)
	require.Equal(t, http.StatusOK, daMovimentacao.Code, daMovimentacao.Body.String())
	assert.Contains(t, daMovimentacao.Body.String(), `"categorized":1`)
	assert.Nil(t, categoriaDe(doCartao))
	assert.Equal(t, ptr("cat-1"), categoriaDe(daConta))

	// A trilha diz qual lado foi alterado. Só a AÇÃO muda: o alvo é o mês nas
	// duas, sem id, descrição, valor nem contagem.
	require.Len(t, amb.auditor.registros, 2)
	assert.Equal(t, []string{"transaction.card_auto_categorized", "transaction.auto_categorized"}, amb.auditor.acoes())
	doLadoDoCartao := amb.auditor.registros[0]
	assert.Equal(t, audit.EntityTransactionMonth, doLadoDoCartao.Entity)
	assert.Equal(t, "2026-09", doLadoDoCartao.EntityID)
	doLadoDoCartao.Action = amb.auditor.registros[1].Action
	assert.Equal(t, amb.auditor.registros[1], doLadoDoCartao)

	log := amb.logs.String()
	assert.Contains(t, log, `"scope":"card"`)
	assert.NotContains(t, log, "Supermercado")

	for corpo, status := range map[string]int{
		`{"month":"2026-09"}`:                                http.StatusBadRequest,
		`{"month":"2026-09","dryRun":true,"scope":"ledger"}`: http.StatusBadRequest,
	} {
		rec := amb.chamar(t, minhaCasa, http.MethodPost, rota, corpo, amb.handler.AutoCategorizeCard)
		assert.Equal(t, status, rec.Code, corpo)
	}
	rec := amb.chamar(t, "", http.MethodPost, rota, `{"month":"2026-09","dryRun":true}`, amb.handler.AutoCategorizeCard)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

// Com a MESMA instância do limitador — como a T5 tem de registrar —, alternar as
// duas rotas não dobra a cota.
func TestAlternarAsRotasDeAutoCategorizeNaoDobraACota(t *testing.T) {
	t.Parallel()

	amb := novoHTTPAmbiente(t)
	regra := config.DefaultRateLimits().AutoCategorize
	instante := time.Date(2026, 9, 17, 10, 0, 0, 0, time.UTC)
	limitador := httpserver.NewLimiter(regra.Requests, regra.Window, config.DefaultRateLimits().IdleTTL).
		WithClock(func() time.Time { return instante })
	porCasa := httpserver.HouseholdKey(strings.ToUpper)
	rotas := []http.Handler{
		httpserver.RateLimit(limitador, porCasa)(http.HandlerFunc(amb.handler.AutoCategorize)),
		httpserver.RateLimit(limitador, porCasa)(http.HandlerFunc(amb.handler.AutoCategorizeCard)),
	}
	passaram := 0
	for i := range 2 * regra.Requests {
		if amb.chamarNaCadeia(t, rotas[i%2], minhaCasa, `{"month":"2026-09","dryRun":true}`).Code == http.StatusOK {
			passaram++
		}
	}
	assert.Equal(t, regra.Requests, passaram)
}

// PATCH e DELETE por id servem aos dois lados, com as regras de sempre.
func TestPatchEDeletePorIDServemAoCartao(t *testing.T) {
	t.Parallel()

	amb := novoAmbiente(t)
	l := cenarioDosDoisLados(t, amb)

	// Critério 12: a compra corrigida muda de recorte.
	v, err := amb.svc.UpdateCategory(t.Context(), ator(minhaCasa), l["compraSemCategoria"].ID, "cat-cdb")
	require.NoError(t, err)
	assert.False(t, v.CardPayment)
	semCategoria, err := amb.svc.ListCard(t.Context(), ator(minhaCasa), transaction.CardListInput{Month: "2026-09", Uncategorized: true})
	require.NoError(t, err)
	assert.Empty(t, semCategoria.Items)

	_, err = amb.svc.UpdateCategory(t.Context(), ator(minhaCasa), l["compraAlheia"].ID, "cat-mercado")
	require.ErrorIs(t, err, transaction.ErrNotFound)
	require.ErrorIs(t, amb.svc.SoftDelete(t.Context(), ator(minhaCasa), l["compraAlheia"].ID), transaction.ErrNotFound)

	require.NoError(t, amb.svc.SoftDelete(t.Context(), ator(minhaCasa), l["compra"].ID))
	assert.NotNil(t, amb.repo.linhas[l["compra"].ID].DeletedAt)

	require.NoError(t, amb.svc.SoftDelete(t.Context(), ator(minhaCasa), l["pagamento"].ID))
	assert.NotNil(t, amb.repo.linhas[l["pagamentoNoCartao"].ID].DeletedAt, "excluir o pagamento leva o par")
	assert.EqualValues(t, 330_00, listar(t, amb, transaction.KindGroupExpense).Summary.ExpenseCents)
}

// O dublê promete o que o SQL faz; aqui o MESMO cenário passa pelo repositório
// real em SQLite, e as respostas têm de ser as mesmas do dublê.
func TestOsDoisLadosNoRepositorioReal(t *testing.T) {
	t.Parallel()

	amb := novoAmbiente(t)
	cenarioDosDoisLados(t, amb)

	ctx := t.Context()
	db, err := storage.Open(ctx, storage.Options{
		Driver: storage.DriverSQLite, DSN: filepath.Join(t.TempDir(), "dois-lados.db"), MaxOpenConns: 1, MaxIdleConns: 1,
	}, logging.Discard())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, storage.Migrate(ctx, db, nil, gormstore.Models()...))

	repoTx, repoConta := gormstore.NewTransactionRepository(db), gormstore.NewAccountRepository(db)
	repoCategoria := gormstore.NewCategoryRepository(db)
	for _, c := range amb.contas.linhas {
		c.OpeningDate, c.CreatedAt, c.UpdatedAt = civil.MustNew(2026, 1, 1), agora, agora
		require.NoError(t, repoConta.Create(ctx, &c))
	}
	for _, c := range amb.categorias.linhas {
		c.CreatedAt, c.UpdatedAt = agora, agora
		require.NoError(t, repoCategoria.Create(ctx, &c))
	}
	for _, casa := range []string{minhaCasa, outraCasa} {
		var linhas []transaction.Transaction
		for _, id := range amb.repo.ordem {
			if x := amb.repo.linhas[id]; x.HouseholdID == casa {
				x.CreatedBy, x.CreatedAt, x.UpdatedAt = usuario, agora, agora
				x.DescriptionNorm = textnorm.Normalize(x.Description)
				amb.repo.linhas[id] = x
				linhas = append(linhas, x)
			}
		}
		require.NoError(t, repoTx.CreateBatch(ctx, casa, linhas))
	}
	svc := transaction.NewService(repoTx, repoConta, repoCategoria, gormstore.NewCardStatementRepository(db),
		gormstore.NewUnitOfWork(db), classify.NewLoader(repoCategoria, repoConta))

	for _, grupo := range []string{"", "income", "expense", "card_payment", "transfer", "investment"} {
		for _, categoria := range []string{"", "cat-mercado"} {
			in := transaction.ListInput{Month: "2026-09", KindGroup: grupo, CategoryID: categoria}
			real, err := svc.List(ctx, ator(minhaCasa), in)
			require.NoError(t, err)
			dublo, err := amb.svc.List(ctx, ator(minhaCasa), in)
			require.NoError(t, err)
			assert.Equal(t, dublo, real, "grupo=%q categoria=%q", grupo, categoria)
		}
	}
	for _, in := range []transaction.CardListInput{
		{}, {Kind: "income"}, {CategoryID: "cat-mercado"}, {CategoryID: "cat-cdb"}, {Uncategorized: true},
		{Uncategorized: true, Kind: "income"}, {Limit: 2},
	} {
		in.Month = "2026-09"
		real, err := svc.ListCard(ctx, ator(minhaCasa), in)
		require.NoError(t, err)
		dublo, err := amb.svc.ListCard(ctx, ator(minhaCasa), in)
		require.NoError(t, err)
		assert.Equal(t, dublo, real, "%+v", in)
	}
	real, err := svc.ListTransfers(ctx, ator(minhaCasa), transaction.TransferListInput{Month: "2026-09"})
	require.NoError(t, err)
	dublo, err := amb.svc.ListTransfers(ctx, ator(minhaCasa), transaction.TransferListInput{Month: "2026-09"})
	require.NoError(t, err)
	assert.Equal(t, dublo, real)
}
