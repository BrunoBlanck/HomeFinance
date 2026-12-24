package importer_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/brunorblanck/homefinance/backend/internal/account"
	"github.com/brunorblanck/homefinance/backend/internal/aiprompt"
	"github.com/brunorblanck/homefinance/backend/internal/cardstatement"
	"github.com/brunorblanck/homefinance/backend/internal/category"
	"github.com/brunorblanck/homefinance/backend/internal/dashboard"
	"github.com/brunorblanck/homefinance/backend/internal/importer/dedup"
	"github.com/brunorblanck/homefinance/backend/internal/investment"
	"github.com/brunorblanck/homefinance/backend/internal/platform/logging"
	"github.com/brunorblanck/homefinance/backend/internal/platform/storage/gormstore"
	"github.com/brunorblanck/homefinance/backend/internal/report"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Spec 0011 com dado IMPORTADO: extrato e fatura entram pela API, e as mesmas
// linhas são lidas por TODAS as rotas, sobre um SQLite só. Cada pacote prova a
// sua consulta; aqui se prova que as rotas concordam entre si sobre as mesmas
// linhas, antes e depois de o pagamento ser pareado.

const (
	mesIsolado = "2026-09"
	// Toda descrição de um lado leva a marca dele: procurar por ela no corpo
	// inteiro da resposta pega vazamento em qualquer campo.
	marcaCartao = "SEGREDOCARTAO"
	marcaConta  = "SEGREDOCONTA"
)

// valoresDoCartao são distintos entre si e de qualquer valor ou soma da conta.
var valoresDoCartao = []int64{12_347, 4_561, 7_893, 60_013, 2_511, 45_000}

type isolamento struct {
	*ambiente
	conta, poupanca, cartao *account.Account
	mercado, cdb            string
	extrato, fatura         []byte
	statementID             string
	rotas                   *http.ServeMux
}

func montarIsolamento(t *testing.T) *isolamento {
	t.Helper()
	a := novoAmbiente(t)
	i := &isolamento{ambiente: a, conta: a.contaCorrente(t), cartao: a.contaCartao(t)}
	i.poupanca = a.conta(t, a.casa.ID, "Reserva", account.KindSavings, account.InstitutionOther)
	a.palavrasNaConta(t, i.cartao.ID, "quitacao")
	a.palavrasNaConta(t, i.poupanca.ID, "reserva")

	i.mercado = a.categoriaComPalavras(t, "Mercado", category.KindExpense, "zumbra").ID
	i.cdb = a.categoriaComPalavras(t, "Aplicações", category.KindInvestment, "krevol").ID
	a.categoriaComPalavras(t, "Salário", category.KindIncome, "tarvin")

	lg := logging.Discard()
	uow := gormstore.NewUnitOfWork(a.db)
	categorias := a.contadorDeCategorias.CategoryRepository
	lancamentos, relatorios := a.handlerLancamento(), report.NewHandler(report.NewService(a.repoTx, categorias, lg), lg)
	investimentos := investment.NewHandler(
		investment.NewService(a.repoTx, categorias, a.repoConta, a.classificador, uow, lg), lg, 0)
	i.rotas = http.NewServeMux()
	for padrao, h := range map[string]http.HandlerFunc{
		"GET /transactions":                       lancamentos.List,
		"GET /transactions/{id}":                  lancamentos.Get,
		"DELETE /transactions/{id}":               lancamentos.Delete,
		"PATCH /transactions/{id}":                lancamentos.UpdateCategory,
		"POST /transactions/auto-categorize":      lancamentos.AutoCategorize,
		"GET /transfers":                          lancamentos.ListTransfers,
		"POST /transfers/detect":                  lancamentos.DetectTransfers,
		"GET /card/transactions":                  lancamentos.ListCard,
		"POST /card/transactions/auto-categorize": lancamentos.AutoCategorizeCard,
		"GET /reports/by-category":                relatorios.ByCategory,
		"GET /card/reports/by-category":           relatorios.CardByCategory,
		"GET /dashboard":                          dashboard.NewHandler(dashboard.NewService(a.repoTx, categorias, lg), lg).Summary,
		"GET /investments":                        investimentos.Overview,
		"POST /investments/detect":                investimentos.Detect,
		"GET /ai/export-prompt":                   aiprompt.NewHandler(aiprompt.NewService(a.repoTx, categorias, a.repoConta, lg), lg).ExportPrompt,
		"GET /accounts":                           account.NewHandler(a.contaSvc, lg, 0).List,
		"GET /card-statements":                    a.handlerFatura().List,
	} {
		i.rotas.HandleFunc(padrao, h)
	}

	i.extrato = csvExtratoNoMes(9,
		linhaExtrato{1, "-450.00", "01", marcaConta + " Quitacao boleto"},
		linhaExtrato{2, "5000.00", "02", marcaConta + " Tarvin"},
		linhaExtrato{2, "-300.00", "03", marcaConta + " Zumbra"},
		linhaExtrato{2, "-30.00", "04", marcaConta + " Plintaq"},
		linhaExtrato{2, "-200.00", "05", marcaConta + " Krevol"},
		linhaExtrato{2, "-80.00", "06", marcaConta + " Para reserva"},
	)
	lote := loteDaResposta(t, enviarPelaAPI(t, a, i.conta.ID, "extrato.csv", i.extrato))
	i.importarTudo(t, lote.ID, "")

	i.fatura = csvFaturaAPI(
		linhaFatura{"2026-09-02", marcaCartao + " Zumbra", "123,47"},
		linhaFatura{"2026-09-02", marcaCartao + " Vrandix", "45,61"},
		linhaFatura{"2026-09-02", marcaCartao + " Glimpo", "78,93"},
		linhaFatura{"2026-09-02", marcaCartao + " Krevol", "600,13"},
		linhaFatura{"2026-09-03", marcaCartao + " Estorno dornek", "-25,11"},
		linhaFatura{"2026-09-01", "Pagamento recebido", "-450,00"},
	)
	lote = loteDaResposta(t, enviarPelaAPI(t, a, i.cartao.ID, "fatura.csv", i.fatura))
	i.statementID = i.importarTudo(t, lote.ID, `,"statement":{"competenceMonth":"2026-09","closingDate":"2026-09-05","dueDate":"2026-09-12"}`)
	return i
}

// importarTudo confirma o lote com `import` explícito em cada linha: o
// pagamento entra dos dois lados como lançamento comum, ainda sem par.
func (i *isolamento) importarTudo(t *testing.T, loteID, extra string) (statementID string) {
	t.Helper()
	itens := revisarPelaAPI(t, i.ambiente, loteID).Items
	decisoes := make([]string, 0, len(itens))
	for _, l := range itens {
		decisoes = append(decisoes, fmt.Sprintf(`{"rowId":%q,"action":"import"}`, l.ID))
	}
	res := resultadoDaResposta(t, confirmarPelaAPI(t, i.ambiente, loteID,
		`{"decisions":[`+strings.Join(decisoes, ",")+`]`+extra+`}`))
	require.Equal(t, len(itens), res.Imported)
	return texto(res.StatementID)
}

func (i *isolamento) pedir(t *testing.T, metodo, caminho, corpo string) *httptest.ResponseRecorder {
	t.Helper()
	r := requisicao(t, metodo, caminho, strings.NewReader(corpo), identidade(i.casa.ID, i.usuario.ID))
	if corpo != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	i.rotas.ServeHTTP(rec, r)
	return rec
}

func lerDe[T any](t *testing.T, i *isolamento, caminho string) T {
	t.Helper()
	rec := i.pedir(t, http.MethodGet, caminho, "")
	require.Equal(t, http.StatusOK, rec.Code, "%s: %s", caminho, rec.Body.String())
	var v T
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &v))
	return v
}

func (i *isolamento) detectar(t *testing.T, dryRun bool) (transaction.TransferDetectView, string) {
	t.Helper()
	rec := i.pedir(t, http.MethodPost, "/transfers/detect", fmt.Sprintf(`{"month":%q,"dryRun":%t}`, mesIsolado, dryRun))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var v transaction.TransferDetectView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &v))
	return v, rec.Body.String()
}

// paginar percorre a rota inteira de `limite` em `limite` e devolve os ids na
// ordem, exigindo página cheia até a última.
func (i *isolamento) paginar(t *testing.T, caminho string, limite int) []transaction.View {
	t.Helper()
	var todos []transaction.View
	cursor := ""
	for range 100 {
		v := lerDe[struct {
			Items      []transaction.View `json:"items"`
			NextCursor *string            `json:"nextCursor"`
		}](t, i, fmt.Sprintf("%s&limit=%d&cursor=%s", caminho, limite, url.QueryEscape(cursor)))
		todos = append(todos, v.Items...)
		if v.NextCursor == nil {
			return todos
		}
		require.Len(t, v.Items, limite, "página incompleta no meio de %s", caminho)
		cursor = *v.NextCursor
	}
	t.Fatalf("%s não termina", caminho)
	return nil
}

func idsDasViews(linhas []transaction.View) []string {
	ids := make([]string, 0, len(linhas))
	for _, l := range linhas {
		ids = append(ids, l.ID)
	}
	return ids
}

const doMes = "?month=" + mesIsolado

// conferirCorposSemOOutroLado são os critérios 1 e 2 sobre o CORPO de cada
// rota, com as linhas reais dos dois lados.
func (i *isolamento) conferirCorposSemOOutroLado(t *testing.T) {
	t.Helper()
	var idsDoCartao, idsDaConta []string
	for _, l := range i.lancamentosDa(t, i.casa.ID, mesIsolado) {
		if l.AccountID == i.cartao.ID {
			idsDoCartao = append(idsDoCartao, l.ID)
		} else {
			idsDaConta = append(idsDaConta, l.ID)
		}
	}
	require.Len(t, idsDoCartao, 6)
	require.Len(t, idsDaConta, 6)

	corpos := map[string]string{}
	ler := func(metodo, caminho, corpo string) {
		rec := i.pedir(t, metodo, caminho, corpo)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", caminho, rec.Body.String())
		corpos[metodo+" "+caminho] = rec.Body.String()
	}
	previa := fmt.Sprintf(`{"month":%q,"dryRun":true}`, mesIsolado)
	for _, grupo := range []string{"", "income", "expense", "card_payment", "transfer", "investment"} {
		ler(http.MethodGet, "/transactions"+doMes+"&kindGroup="+grupo, "")
	}
	ler(http.MethodGet, "/transactions"+doMes+"&categoryId="+i.mercado, "")
	// Caso de abuso: parâmetro inventado não troca o lado.
	ler(http.MethodGet, "/transactions"+doMes+"&scope=card&accountGroup=credit", "")
	ler(http.MethodGet, "/reports/by-category"+doMes+"&kind=expense&accountGroup=credit&scope=card", "")
	ler(http.MethodGet, "/reports/by-category"+doMes+"&kind=income", "")
	ler(http.MethodGet, "/dashboard"+doMes+"&accountGroup=credit&scope=card", "")
	ler(http.MethodGet, "/transfers"+doMes, "")
	ler(http.MethodGet, "/investments"+doMes, "")
	ler(http.MethodGet, "/ai/export-prompt?fromMonth="+mesIsolado+"&toMonth="+mesIsolado, "")
	ler(http.MethodPost, "/transactions/auto-categorize", previa)
	ler(http.MethodPost, "/investments/detect", previa)
	ler(http.MethodPost, "/transfers/detect", previa)

	for rota, corpo := range corpos {
		assert.NotContains(t, corpo, marcaCartao, rota)
		assert.NotContains(t, corpo, i.cartao.ID, rota)
		assert.NotContains(t, corpo, i.cartao.Name, rota)
		for _, id := range idsDoCartao {
			assert.NotContains(t, corpo, id, rota)
		}
		for _, valor := range valoresDoCartao[:5] { // o último é o do pagamento, que é dos dois lados
			assert.NotContains(t, corpo, fmt.Sprintf(":%d,", valor), rota)
			assert.NotContains(t, corpo, fmt.Sprintf(":%d}", valor), rota)
		}
	}

	clear(corpos)
	for _, q := range []string{"", "&kind=income", "&uncategorized=true", "&categoryId=" + i.mercado, "&accountId=" + i.conta.ID} {
		ler(http.MethodGet, "/card/transactions"+doMes+q, "")
	}
	ler(http.MethodGet, "/card/reports/by-category"+doMes, "")
	ler(http.MethodPost, "/card/transactions/auto-categorize", previa)
	for rota, corpo := range corpos {
		assert.NotContains(t, corpo, marcaConta, rota)
		assert.NotContains(t, corpo, i.conta.ID, rota)
		assert.NotContains(t, corpo, `"transfer_`, rota)
		for _, id := range idsDaConta {
			assert.NotContains(t, corpo, id, rota)
		}
	}
}

// conferirNumeros são os critérios 3, 4, 5, 7 e 14 da movimentação e o 8 do
// cartão.
func (i *isolamento) conferirNumeros(t *testing.T) {
	t.Helper()
	lista := func(grupo string) transaction.SummaryView {
		return lerDe[transaction.ListView](t, i, "/transactions"+doMes+"&kindGroup="+grupo).Summary
	}

	// 3 e 4.
	painel := lerDe[dashboard.SummaryView](t, i, "/dashboard"+doMes)
	despesas := lerDe[report.CategoryReportView](t, i, "/reports/by-category"+doMes+"&kind=expense")
	assert.Equal(t, painel.ExpenseCents, despesas.TotalCents)
	assert.Equal(t, painel.ExpenseCount, despesas.Count)
	assert.Equal(t, painel.ExpenseCents, lista("expense").ExpenseCents)
	assert.Equal(t, painel.ExpenseCount, lista("expense").Count)
	var itemPago report.CategoryReportGroupView
	for _, it := range despesas.Items {
		if it.Bucket == report.BucketCardPayment {
			require.Empty(t, itemPago.Bucket, "um item só")
			itemPago = it
		}
	}
	assert.Equal(t, itemPago.TotalCents, lista("card_payment").ExpenseCents)
	assert.Equal(t, itemPago.Count, lista("card_payment").Count)

	// 5 e 14, por CONJUNTO de ids e de uma em uma linha: as datas têm linhas
	// dos dois lados.
	for _, limite := range []int{1, 2, 100} {
		tudo := idsDasViews(i.paginar(t, "/transactions"+doMes, limite))
		assert.Len(t, tudo, 6)
		var uniao []string
		for _, grupo := range []string{"income", "expense", "transfer", "investment"} {
			uniao = append(uniao, idsDasViews(i.paginar(t, "/transactions"+doMes+"&kindGroup="+grupo, limite))...)
		}
		assert.ElementsMatch(t, tudo, uniao, "os quatro grupos particionam a lista, limite %d", limite)
		assert.Subset(t, idsDasViews(i.paginar(t, "/transactions"+doMes+"&kindGroup=expense", limite)),
			idsDasViews(i.paginar(t, "/transactions"+doMes+"&kindGroup=card_payment", limite)))
		assert.Len(t, slices.Compact(slices.Sorted(slices.Values(tudo))), 6, "sem repetição")
		compras := idsDasViews(i.paginar(t, "/card/transactions"+doMes, limite))
		assert.Len(t, slices.Compact(slices.Sorted(slices.Values(compras))), 4)
		assert.Len(t, compras, 4)
	}

	// 8: cada linha do relatório do cartão, grupo e filha, contra a lista.
	cartao := lerDe[report.CardCategoryReportView](t, i, "/card/reports/by-category"+doMes)
	resumo := func(filtro string) report.CardTotalsView {
		v := lerDe[transaction.CardListView](t, i, "/card/transactions"+doMes+filtro)
		assert.Len(t, v.Items, int(v.Summary.Count), "o resumo conta as linhas mostradas")
		return report.CardTotalsView(v.Summary)
	}
	require.NotEmpty(t, cartao.Items)
	for _, it := range cartao.Items {
		filtro := "&uncategorized=true"
		if it.Bucket == report.BucketCategory {
			filtro = "&categoryId=" + *it.CategoryID
		}
		assert.Equal(t, report.CardTotalsView{TotalCents: it.TotalCents, Count: it.Count}, resumo(filtro), "bucket %s", it.Bucket)
		for _, filha := range it.Children {
			assert.Equal(t, report.CardTotalsView{TotalCents: filha.TotalCents, Count: filha.Count},
				resumo("&categoryId="+filha.CategoryID), filha.Name)
		}
	}
	assert.Equal(t, report.CardTotalsView{TotalCents: cartao.TotalCents, Count: cartao.Count}, resumo(""))
	assert.Equal(t, cartao.Credits, resumo("&kind=income"))
	// 9 e 10: o aporte fica no gasto do cartão, e o estorno não abate.
	assert.EqualValues(t, 12_347+4_561+7_893+60_013, cartao.TotalCents)
	assert.EqualValues(t, 200_00, lerDe[investment.OverviewView](t, i, "/investments"+doMes).Monthly.ContributionsCents)
}

func (i *isolamento) faturas(t *testing.T) cardstatement.View {
	t.Helper()
	v := lerDe[cardstatement.ListView](t, i, "/card-statements")
	require.Len(t, v.Items, 1)
	require.Equal(t, i.statementID, v.Items[0].ID)
	return v.Items[0]
}

// Critérios 1 a 10, 14, 16, 17 e 18 com dado importado, antes e depois de
// parear o pagamento.
func TestIsolamentoComExtratoEFaturaImportados(t *testing.T) {
	t.Parallel()
	i := montarIsolamento(t)
	i.conferirCorposSemOOutroLado(t)
	i.conferirNumeros(t)

	antes := lerDe[dashboard.SummaryView](t, i, "/dashboard"+doMes)
	assert.EqualValues(t, 450_00+300_00+30_00+80_00, antes.ExpenseCents)
	saldosAntes, faturaAntes := i.saldos(t), i.faturas(t)
	assert.Zero(t, faturaAntes.PaidCents)
	// O "pagamento recebido" sem par é crédito do cartão, à vista.
	assert.Equal(t, report.CardTotalsView{TotalCents: 25_11 + 450_00, Count: 2},
		lerDe[report.CardCategoryReportView](t, i, "/card/reports/by-category"+doMes).Credits)

	// 16.
	contas := lerDe[account.ListView](t, i, "/accounts")
	assert.Equal(t, saldosAntes[i.conta.ID]+saldosAntes[i.poupanca.ID], contas.TotalBalanceCents)
	assert.NotZero(t, saldosAntes[i.cartao.ID])

	// 18: a prévia separa o pagamento e não expõe a perna do cartão.
	previa, corpo := i.detectar(t, true)
	assert.Zero(t, previa.Paired)
	assert.EqualValues(t, 1, previa.CardPaymentsPaired)
	require.Len(t, previa.CardPayments, 1)
	assert.Equal(t, i.conta.ID, previa.CardPayments[0].AccountID)
	assert.EqualValues(t, 1, previa.Unpaired, "a transferência para a reserva, sem a outra perna")
	assert.NotContains(t, corpo, "Pagamento recebido")

	real, corpo := i.detectar(t, false)
	assert.Zero(t, real.Paired)
	assert.EqualValues(t, 1, real.CardPaymentsPaired)
	assert.Contains(t, corpo, `"cardPayments":[]`)

	// 6: Despesas e saldos ficam. ATENÇÃO, a spec diz que o totalCents da
	// fatura também não muda, e AQUI ele muda: a entrada tem statement_id, e
	// como `income` ela abatia o total (contrato: despesas menos receitas);
	// pareada, sai do total e entra no pago. O que falta pagar é que é igual.
	// O texto da spec só vale sem statement_id (teste seguinte).
	assert.Equal(t, antes, lerDe[dashboard.SummaryView](t, i, "/dashboard"+doMes))
	assert.Equal(t, saldosAntes, i.saldos(t))
	faturaDepois := i.faturas(t)
	assert.EqualValues(t, 450_00, faturaDepois.PaidCents)
	assert.Equal(t, faturaAntes.TotalCents-faturaAntes.PaidCents, faturaDepois.TotalCents-faturaDepois.PaidCents)
	assert.EqualValues(t, 12_347+4_561+7_893+60_013-25_11, faturaDepois.TotalCents, "compras menos o estorno")
	assert.Equal(t, report.CardTotalsView{TotalCents: 25_11, Count: 1},
		lerDe[report.CardCategoryReportView](t, i, "/card/reports/by-category"+doMes).Credits)

	i.conferirCorposSemOOutroLado(t)
	i.conferirNumeros(t)
	pagos := lerDe[transaction.ListView](t, i, "/transactions"+doMes+"&kindGroup=card_payment")
	require.Len(t, pagos.Items, 1)
	assert.True(t, pagos.Items[0].CardPayment)

	// 7: nada em /transfers, nem de um em um.
	transferencias := lerDe[transaction.TransferListView](t, i, "/transfers"+doMes+"&limit=1")
	assert.Empty(t, transferencias.Items)
	assert.Empty(t, transferencias.Pairs)
	assert.Nil(t, transferencias.NextCursor)

	// 17: os dois arquivos de novo, com o pagamento já pareado.
	for nome, c := range map[string]struct {
		conta   string
		arquivo []byte
	}{"extrato": {i.conta.ID, i.extrato}, "fatura": {i.cartao.ID, i.fatura}} {
		lote := loteDaResposta(t, enviarPelaAPI(t, i.ambiente, c.conta, nome+"-de-novo.csv", c.arquivo))
		itens := revisarPelaAPI(t, i.ambiente, lote.ID).Items
		assert.Equal(t, 6, contarStatus(itens, dedup.StatusDuplicateExact), nome)
	}

	// DELETE do pagamento leva o par: Despesas cai e a dívida volta.
	rec := i.pedir(t, http.MethodDelete, "/transactions/"+pagos.Items[0].ID, "")
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.Equal(t, antes.ExpenseCents-450_00, lerDe[dashboard.SummaryView](t, i, "/dashboard"+doMes).ExpenseCents)
	assert.Equal(t, saldosAntes[i.cartao.ID]-450_00, i.saldos(t)[i.cartao.ID])
	assert.Zero(t, i.faturas(t).PaidCents)
}

// O outro ramo do critério 6: entrada sem `statement_id` quita a dívida no
// saldo, mas não é paga em fatura nenhuma.
func TestParearEntradaSemFaturaNaoMudaOPago(t *testing.T) {
	t.Parallel()
	i := montarIsolamento(t)
	require.NoError(t, i.db.Gorm().Exec(
		"UPDATE transactions SET statement_id = NULL WHERE description = 'Pagamento recebido'").Error)
	antes, saldos := i.faturas(t), i.saldos(t)
	real, _ := i.detectar(t, false)
	require.EqualValues(t, 1, real.CardPaymentsPaired)
	assert.Equal(t, antes, i.faturas(t))
	assert.Equal(t, saldos, i.saldos(t))
}

// Critério 15 pela tabela de rotas, com contas REAIS dos três tipos.
func TestContaDeCartaoAlheiaEInexistenteSaoOMesmo404(t *testing.T) {
	t.Parallel()
	i := montarIsolamento(t)
	alheia := i.ambiente.conta(t, i.alheia.ID, "Conta alheia", account.KindChecking, account.InstitutionOther)
	cartaoAlheio := i.ambiente.conta(t, i.alheia.ID, "Cartão alheio", account.KindCreditCard, account.InstitutionOther)

	for _, caminho := range []string{
		"/transactions" + doMes + "&accountId=%s",
		"/transfers" + doMes + "&accountId=%s",
		"/transfers" + doMes + "&accountId=" + i.conta.ID + "&counterpartAccountId=%s",
	} {
		pedir := func(id string) string {
			rec := i.pedir(t, http.MethodGet, fmt.Sprintf(caminho, id), "")
			require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
			return rec.Body.String()
		}
		inexistente := pedir("00000000-0000-7000-b000-999999999999")
		for _, id := range []string{i.cartao.ID, alheia.ID, cartaoAlheio.ID} {
			assert.Equal(t, inexistente, pedir(id), caminho)
		}
		rec := i.pedir(t, http.MethodGet, fmt.Sprintf(caminho, i.poupanca.ID), "")
		assert.Equal(t, http.StatusOK, rec.Code, "a poupança é conta da movimentação")
	}
}

// Conta órfã: o lançamento aponta uma conta que a casa não tem. A API não
// produz isso (DELETE /accounts recusa conta em uso); um restore parcial produz.
//
// Ela some das listas e dos totais dos dois lados. A `income` órfã AINDA é lida
// como candidata pelo repositório, porque o corte de lá só tira `expense`; o que
// este teste fixa é que isso não vira dano: o serviço só pareia conta ativa.
func TestContaOrfaSomeEAReceitaDelaNuncaPareia(t *testing.T) {
	t.Parallel()
	i := montarIsolamento(t)
	const contaQueNaoExiste = "00000000-0000-7000-b000-0000000000ff"
	orfanar := func(contaID string) {
		t.Helper()
		require.NoError(t, i.db.Gorm().Exec("UPDATE transactions SET account_id = ? WHERE account_id = ?",
			contaQueNaoExiste, contaID).Error)
	}

	// Só o cartão órfão, no pior caso: a receita dele ("Pagamento recebido")
	// aponta a conta pela palavra-chave, e lá está o espelho perfeito — mesmo
	// valor, mesmo dia. Só a exigência de conta ativa impede o par.
	i.palavrasNaConta(t, i.conta.ID, "pagamento recebido")
	orfanar(i.cartao.ID)
	candidatas, err := i.repoTx.ListTransferCandidates(t.Context(), i.casa.ID, mesIsolado, 100)
	require.NoError(t, err)
	receitas, despesas := 0, 0
	for _, c := range candidatas {
		if c.AccountID == contaQueNaoExiste {
			if c.Kind == transaction.KindIncome {
				receitas++
			} else {
				despesas++
			}
		}
	}
	assert.Equal(t, 2, receitas, "estorno e pagamento recebido: lidos, e só isso")
	assert.Zero(t, despesas)

	previa, corpo := i.detectar(t, true)
	assert.Zero(t, previa.Paired+previa.CardPaymentsPaired)
	assert.EqualValues(t, 2, previa.Unpaired, "a quitação e a reserva; nenhuma linha órfã")
	assert.NotContains(t, corpo, contaQueNaoExiste)
	assert.NotContains(t, corpo, marcaCartao)
	real, _ := i.detectar(t, false)
	assert.Zero(t, real.Paired+real.CardPaymentsPaired)
	var convertidas int64
	require.NoError(t, i.db.Gorm().Raw("SELECT COUNT(*) FROM transactions WHERE transfer_group_id IS NOT NULL").Scan(&convertidas).Error)
	assert.Zero(t, convertidas, "nada foi gravado")

	vazio := lerDe[report.CardCategoryReportView](t, i, "/card/reports/by-category"+doMes)
	assert.Zero(t, vazio.TotalCents+vazio.Credits.TotalCents)
	assert.Equal(t, transaction.CardTotalsView{}, lerDe[transaction.CardListView](t, i, "/card/transactions"+doMes).Summary)
	assert.EqualValues(t, 860_00, lerDe[dashboard.SummaryView](t, i, "/dashboard"+doMes).ExpenseCents,
		"compra órfã não cai na movimentação")

	// E a conta também: nenhum número sobra.
	orfanar(i.conta.ID)
	assert.Equal(t, dashboard.SummaryView{Month: mesIsolado, InvestmentCategoryCount: 1},
		lerDe[dashboard.SummaryView](t, i, "/dashboard"+doMes))
	lista := lerDe[transaction.ListView](t, i, "/transactions"+doMes)
	assert.Empty(t, lista.Items)
	assert.Equal(t, transaction.SummaryView{}, lista.Summary)
	assert.Zero(t, lerDe[report.CategoryReportView](t, i, "/reports/by-category"+doMes+"&kind=expense").TotalCents)
	assert.Zero(t, lerDe[investment.OverviewView](t, i, "/investments"+doMes).Monthly.ContributionsCents)
	previa, _ = i.detectar(t, true)
	assert.Zero(t, previa.Paired+previa.CardPaymentsPaired+previa.Unpaired)
}
