package importer_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/brunorblanck/homefinance/backend/internal/account"
	"github.com/brunorblanck/homefinance/backend/internal/audit"
	"github.com/brunorblanck/homefinance/backend/internal/cardstatement"
	"github.com/brunorblanck/homefinance/backend/internal/importer"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Spec 0011 §15: `transfer` cuja perna a outra conta já tem.

const mesDaTransferencia = "2026-09"

// camposDaRecusa exige o código próprio e devolve `fields`.
func camposDaRecusa(t *testing.T, rec *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	var corpo struct {
		Error struct {
			Code   string            `json:"code"`
			Fields map[string]string `json:"fields"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &corpo))
	require.Equal(t, "IMPORT_TRANSFER_ALREADY_RECORDED", corpo.Error.Code)
	return corpo.Error.Fields
}

// importarExtrato grava um extrato inteiro na conta, linha a linha com `import`.
func importarExtrato(t *testing.T, a *ambiente, contaID string, linhas ...linhaExtrato) {
	t.Helper()
	lote := loteDaResposta(t, enviarPelaAPI(t, a, contaID, "extrato.csv", csvExtratoNoMes(9, linhas...)))
	var decisoes []string
	for _, l := range revisarPelaAPI(t, a, lote.ID).Items {
		decisoes = append(decisoes, fmt.Sprintf(`{"rowId":%q,"action":"import"}`, l.ID))
	}
	res := resultadoDaResposta(t, confirmarPelaAPI(t, a, lote.ID, `{"decisions":[`+strings.Join(decisoes, ",")+`]}`))
	require.Equal(t, len(linhas), res.Imported)
}

// enviarFatura faz a fase 1 e devolve o lote e as linhas da revisão.
func enviarFatura(t *testing.T, a *ambiente, cartaoID string, linhas ...linhaFatura) (string, []importer.RowView) {
	t.Helper()
	lote := loteDaResposta(t, enviarPelaAPI(t, a, cartaoID, "fatura.csv", csvFaturaAPI(linhas...)))
	return lote.ID, revisarPelaAPI(t, a, lote.ID).Items
}

func decidirTransferir(linhaID, contaID, extra string) string {
	return fmt.Sprintf(`{"rowId":%q,"action":"transfer","counterpartAccountId":%q%s}`, linhaID, contaID, extra)
}

func corpoDeFatura(decisoes ...string) string {
	return `{"decisions":[` + strings.Join(decisoes, ",") + `],` + confirmacaoDeFatura + `}`
}

const liberar = `,"allowDuplicate":true`

// A recusa é do lote INTEIRO: nem a compra que vinha junto, nem a fatura, nem a
// auditoria ficam, e o lote segue pendente para a liberação.
func TestRecusaNaoGravaNadaELiberacaoRegistraMesmoAssim(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	conta, cartao := a.contaCorrente(t), a.contaCartao(t)
	importarExtrato(t, a, conta.ID, linhaExtrato{10, "-450.00", "01", "Pagamento de fatura"})

	lote, linhas := enviarFatura(t, a, cartao.ID,
		linhaFatura{"2026-09-10", "Pagamento recebido", "-450,00"},
		linhaFatura{"2026-09-02", "Mercado Exemplo", "30,00"})
	pago := linhaComDescricao(t, linhas, "Pagamento recebido")
	antes, saldos := a.lancamentosDa(t, a.casa.ID, mesDaTransferencia), a.saldos(t)

	rec := confirmarPelaAPI(t, a, lote, corpoDeFatura(decidirTransferir(pago.ID, conta.ID, "")))
	assert.Len(t, camposDaRecusa(t, rec), 3)
	assert.NotContains(t, rec.Body.String(), "Pagamento de fatura", "a descrição do existente não sai")

	assert.Equal(t, antes, a.lancamentosDa(t, a.casa.ID, mesDaTransferencia))
	assert.Equal(t, saldos, a.saldos(t))
	assert.Equal(t, importer.BatchStatusPending, revisarPelaAPI(t, a, lote).Batch.Status)
	faturas, err := a.stmtSvc.List(t.Context(), cardstatement.Actor{HouseholdID: a.casa.ID, UserID: a.usuario.ID},
		cardstatement.ListInput{AccountID: cartao.ID})
	require.NoError(t, err)
	assert.Empty(t, faturas.Items, "a fatura criada na mesma transação também volta")

	// `false` explícito é o padrão: continua barrado.
	camposDaRecusa(t, confirmarPelaAPI(t, a, lote,
		corpoDeFatura(decidirTransferir(pago.ID, conta.ID, `,"allowDuplicate":false`))))

	res := resultadoDaResposta(t, confirmarPelaAPI(t, a, lote, corpoDeFatura(decidirTransferir(pago.ID, conta.ID, liberar))))
	assert.Equal(t, 2, res.Imported)
	assert.Equal(t, 1, res.TransfersCreated)
	assert.Equal(t, saldos[conta.ID]-450_00, a.saldos(t)[conta.ID])
	assert.Contains(t, a.auditoria.acoes(), audit.ActionImportDuplicateAllowed)

	// Reimportar a fatura depois da liberação: tudo já está lançado.
	re := loteDaResposta(t, enviarPelaAPI(t, a, cartao.ID, "de-novo.csv", csvFaturaAPI(
		linhaFatura{"2026-09-10", "Pagamento recebido", "-450,00"}, linhaFatura{"2026-09-02", "Mercado Exemplo", "30,00"})))
	assert.Equal(t, 2, re.Counts.DuplicateExact)
}

func TestLiberacaoForaDeTransferEh400(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	lote, linhas := enviarFatura(t, a, a.contaCartao(t).ID, linhaFatura{"2026-09-02", "Mercado Exemplo", "30,00"})
	for _, acao := range []string{"import", "skip", "link"} {
		for _, valor := range []string{"true", "false"} {
			rec := confirmarPelaAPI(t, a, lote, corpoDeFatura(
				fmt.Sprintf(`{"rowId":%q,"action":%q,"allowDuplicate":%s}`, linhas[0].ID, acao, valor)))
			assert.Equal(t, http.StatusBadRequest, rec.Code, "%s %s", acao, valor)
			assert.Contains(t, rec.Body.String(), `"allowDuplicate"`)
		}
	}
	assert.Empty(t, a.lancamentosDa(t, a.casa.ID, mesDaTransferencia))
}

// Liberar sem nada a passar por cima não vira auditoria de liberação.
func TestLiberacaoSemDuplicataNaoContaComoLiberacao(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	conta, cartao := a.contaCorrente(t), a.contaCartao(t)
	lote, linhas := enviarFatura(t, a, cartao.ID, linhaFatura{"2026-09-10", "Pagamento recebido", "-450,00"})
	resultadoDaResposta(t, confirmarPelaAPI(t, a, lote, corpoDeFatura(decidirTransferir(linhas[0].ID, conta.ID, liberar))))
	assert.NotContains(t, a.auditoria.acoes(), audit.ActionImportDuplicateAllowed)
}

// Ordem inversa: a fatura entrou antes, e é o extrato que registra de novo.
func TestPagamentoJaNaFaturaNaoERegistradoDeNovoPeloExtrato(t *testing.T) {
	t.Parallel()
	for _, pareado := range []bool{false, true} {
		t.Run(fmt.Sprintf("pareado=%t", pareado), func(t *testing.T) {
			t.Parallel()
			a := novoAmbiente(t)
			conta, cartao := a.contaCorrente(t), a.contaCartao(t)

			lote, linhas := enviarFatura(t, a, cartao.ID, linhaFatura{"2026-09-10", "Pagamento recebido", "-450,00"})
			decisao, motivo := fmt.Sprintf(`{"rowId":%q,"action":"import"}`, linhas[0].ID), importer.DuplicateReasonTransaction
			if pareado {
				decisao, motivo = decidirTransferir(linhas[0].ID, conta.ID, ""), importer.DuplicateReasonTransfer
			}
			require.Equal(t, 1, resultadoDaResposta(t, confirmarPelaAPI(t, a, lote, corpoDeFatura(decisao))).Imported)
			saldos, despesas := a.saldos(t), despesasDoMes(t, a)

			extrato := loteDaResposta(t, enviarPelaAPI(t, a, conta.ID, "e.csv",
				csvExtratoNoMes(9, linhaExtrato{11, "-450.00", "01", "Pagamento de fatura"})))
			linha := revisarPelaAPI(t, a, extrato.ID).Items[0]
			campos := camposDaRecusa(t, confirmarPelaAPI(t, a, extrato.ID,
				`{"decisions":[`+decidirTransferir(linha.ID, cartao.ID, "")+`]}`))
			assert.Equal(t, motivo, campos[linha.ID+".reason"])
			assert.Equal(t, "2026-09-10", campos[linha.ID+".occurredOn"], "a data é a do existente")
			assert.Equal(t, saldos, a.saldos(t))
			assert.Equal(t, despesas, despesasDoMes(t, a))
		})
	}
}

// Conta↔conta, com a contraparte vinda da SUGESTÃO da análise.
func TestTransferenciaEntreContasJaLancadaEhBarrada(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	origem := a.conta(t, a.casa.ID, "Origem", account.KindChecking, account.InstitutionOther)
	destino := a.conta(t, a.casa.ID, "Destino", account.KindChecking, account.InstitutionOther)
	importarExtrato(t, a, destino.ID, linhaExtrato{10, "250.00", "01", "Pix recebido"})
	a.palavrasNaConta(t, destino.ID, "quorbix")

	lote := loteDaResposta(t, enviarPelaAPI(t, a, origem.ID, "o.csv",
		csvExtratoNoMes(9, linhaExtrato{10, "-250.00", "02", "Pix enviado QUORBIX"})))
	linha := revisarPelaAPI(t, a, lote.ID).Items[0]
	require.NotNil(t, linha.SuggestedCounterpartAccountID)
	saldos := a.saldos(t)

	campos := camposDaRecusa(t, confirmarPelaAPI(t, a, lote.ID,
		fmt.Sprintf(`{"decisions":[{"rowId":%q,"action":"transfer"}]}`, linha.ID)))
	assert.Equal(t, importer.DuplicateReasonTransaction, campos[linha.ID+".reason"])
	assert.Equal(t, saldos, a.saldos(t))
}

// O que NÃO barra: fora da janela, lado oposto, outro valor, apagado, outra casa
// e outra conta da casa.
func TestTransferenciaNaoEhBarradaPorLancamentoQueNaoAExplica(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		nome    string
		preparo func(t *testing.T, a *ambiente, contaID string)
	}{
		{"quatro dias antes", func(t *testing.T, a *ambiente, id string) {
			importarExtrato(t, a, id, linhaExtrato{6, "-450.00", "01", "Boleto"})
		}},
		{"quatro dias depois", func(t *testing.T, a *ambiente, id string) {
			importarExtrato(t, a, id, linhaExtrato{14, "-450.00", "01", "Boleto"})
		}},
		{"lado oposto do dinheiro", func(t *testing.T, a *ambiente, id string) {
			importarExtrato(t, a, id, linhaExtrato{10, "450.00", "01", "Pix recebido"})
		}},
		{"um centavo a mais", func(t *testing.T, a *ambiente, id string) {
			importarExtrato(t, a, id, linhaExtrato{10, "-450.01", "01", "Boleto"})
		}},
		{"lançamento apagado", func(t *testing.T, a *ambiente, id string) {
			importarExtrato(t, a, id, linhaExtrato{10, "-450.00", "01", "Boleto"})
			l := a.lancamentosDa(t, a.casa.ID, mesDaTransferencia)
			require.Len(t, l, 1)
			r := requisicao(t, http.MethodDelete, "/api/v1/transactions/"+l[0].ID, nil, identidade(a.casa.ID, a.usuario.ID))
			r.SetPathValue("id", l[0].ID)
			rec := httptest.NewRecorder()
			a.handlerLancamento().Delete(rec, r)
			require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
		}},
		{"outra conta da casa", func(t *testing.T, a *ambiente, _ string) {
			importarExtrato(t, a, a.conta(t, a.casa.ID, "Terceira", account.KindChecking, account.InstitutionOther).ID,
				linhaExtrato{10, "-450.00", "01", "Boleto"})
		}},
		{"outra casa", func(t *testing.T, a *ambiente, _ string) {
			alheia := a.conta(t, a.alheia.ID, "Conta alheia", account.KindChecking, account.InstitutionOther)
			lote, err := a.svc.Analyze(t.Context(), a.atorAlheio(), importer.AnalyzeInput{
				AccountID: alheia.ID, FileName: "alheio.csv", Content: csvExtratoNoMes(9, linhaExtrato{10, "-450.00", "01", "Boleto"}),
			})
			require.NoError(t, err)
			res, err := a.svc.Confirm(t.Context(), a.atorAlheio(), lote.ID, importer.ConfirmInput{})
			require.NoError(t, err)
			require.Equal(t, 1, res.Imported)
		}},
	} {
		t.Run(c.nome, func(t *testing.T) {
			t.Parallel()
			a := novoAmbiente(t)
			conta, cartao := a.contaCorrente(t), a.contaCartao(t)
			c.preparo(t, a, conta.ID)
			antes := a.saldos(t)[conta.ID]

			lote, linhas := enviarFatura(t, a, cartao.ID, linhaFatura{"2026-09-10", "Pagamento recebido", "-450,00"})
			res := resultadoDaResposta(t, confirmarPelaAPI(t, a, lote, corpoDeFatura(decidirTransferir(linhas[0].ID, conta.ID, ""))))
			assert.Equal(t, 1, res.TransfersCreated)
			assert.Equal(t, antes-450_00, a.saldos(t)[conta.ID])
		})
	}
}

// Dois pagamentos iguais e reais no mesmo dia: com UM já lançado, só um é
// barrado; liberado esse, o outro entra sem nova recusa.
func TestDoisPagamentosIguaisUmLancamentoBarraUmaLinhaSo(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	conta, cartao := a.contaCorrente(t), a.contaCartao(t)
	importarExtrato(t, a, conta.ID, linhaExtrato{10, "-450.00", "01", "Pagamento de fatura"})

	pagamento := linhaFatura{"2026-09-10", "Pagamento recebido", "-450,00"}
	lote, linhas := enviarFatura(t, a, cartao.ID, pagamento, pagamento)
	require.Len(t, linhas, 2)

	campos := camposDaRecusa(t, confirmarPelaAPI(t, a, lote, corpoDeFatura(
		decidirTransferir(linhas[0].ID, conta.ID, ""), decidirTransferir(linhas[1].ID, conta.ID, ""))))
	assert.Len(t, campos, 3, "uma linha só")
	assert.Contains(t, campos, linhas[0].ID+".reason", "empate segue a ordem do arquivo")

	res := resultadoDaResposta(t, confirmarPelaAPI(t, a, lote, corpoDeFatura(
		decidirTransferir(linhas[0].ID, conta.ID, liberar), decidirTransferir(linhas[1].ID, conta.ID, ""))))
	assert.Equal(t, 2, res.TransfersCreated)
}

// Com os DOIS já lançados, as duas linhas são barradas, cada uma pelo seu.
func TestDoisPagamentosIguaisJaLancadosBarramAsDuasLinhas(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	conta, cartao := a.contaCorrente(t), a.contaCartao(t)
	importarExtrato(t, a, conta.ID,
		linhaExtrato{10, "-450.00", "01", "Pagamento de fatura"}, linhaExtrato{12, "-450.00", "02", "Pagamento de fatura"})

	lote, linhas := enviarFatura(t, a, cartao.ID,
		linhaFatura{"2026-09-10", "Pagamento recebido", "-450,00"}, linhaFatura{"2026-09-11", "Pagamento recebido", "-450,00"})
	campos := camposDaRecusa(t, confirmarPelaAPI(t, a, lote, corpoDeFatura(
		decidirTransferir(linhas[0].ID, conta.ID, ""), decidirTransferir(linhas[1].ID, conta.ID, ""))))
	assert.Len(t, campos, 6)
	assert.Equal(t, "2026-09-10", campos[linhas[0].ID+".occurredOn"])
	assert.Equal(t, "2026-09-12", campos[linhas[1].ID+".occurredOn"])
}

// Critério 17: a conferência não atrapalha reimportação nem `link`. O arquivo
// repete a transferência já registrada e traz uma segunda, real e igual: a
// primeira é vinculada e OCUPA a perna da origem, então a segunda entra.
func TestReimportacaoELinkSeguemIguais(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	origem := a.conta(t, a.casa.ID, "Origem", account.KindChecking, account.InstitutionOther)
	destino := a.conta(t, a.casa.ID, "Destino", account.KindChecking, account.InstitutionOther)
	a.palavrasNaConta(t, destino.ID, "quorbix")
	a.palavrasNaConta(t, origem.ID, "trelnav")

	saida := csvExtratoNoMes(9, linhaExtrato{10, "-250.00", "01", "Pix enviado QUORBIX"})
	loteO := loteDaResposta(t, enviarPelaAPI(t, a, origem.ID, "o.csv", saida))
	linhaO := revisarPelaAPI(t, a, loteO.ID).Items[0]
	require.Equal(t, 1, resultadoDaResposta(t, confirmarPelaAPI(t, a, loteO.ID,
		`{"decisions":[`+decidirTransferir(linhaO.ID, destino.ID, "")+`]}`)).TransfersCreated)

	re := loteDaResposta(t, enviarPelaAPI(t, a, origem.ID, "o2.csv", saida))
	assert.Equal(t, 1, re.Counts.DuplicateExact)

	entrada := csvExtratoNoMes(9, linhaExtrato{10, "250.00", "02", "Pix recebido TRELNAV"},
		linhaExtrato{10, "250.00", "03", "Pix recebido TRELNAV"})
	loteD := loteDaResposta(t, enviarPelaAPI(t, a, destino.ID, "d.csv", entrada))
	itens := revisarPelaAPI(t, a, loteD.ID).Items
	require.Equal(t, "transferencia_ja_registrada", itens[0].Status)
	require.Equal(t, "transferencia_interna", itens[1].Status)
	res := resultadoDaResposta(t, confirmarPelaAPI(t, a, loteD.ID,
		`{"decisions":[`+decidirTransferir(itens[1].ID, origem.ID, "")+`]}`))
	assert.Equal(t, 1, res.Linked)
	assert.Equal(t, 1, res.TransfersCreated)

	saldos := a.saldos(t)
	assert.Equal(t, int64(-500_00), saldos[origem.ID])
	assert.Equal(t, int64(500_00), saldos[destino.ID])
	pernas := 0
	for _, l := range a.lancamentosDa(t, a.casa.ID, mesDaTransferencia) {
		if l.Kind == transaction.KindTransferIn || l.Kind == transaction.KindTransferOut {
			pernas++
		}
	}
	assert.Equal(t, 4, pernas)

	re = loteDaResposta(t, enviarPelaAPI(t, a, destino.ID, "d2.csv", entrada))
	assert.Equal(t, 2, re.Counts.DuplicateExact)
}

// O log leva a CONTAGEM de liberações que valeram, nunca descrição nem valor.
func TestLiberacaoVaiParaOLogSoComAContagem(t *testing.T) {
	t.Parallel()
	a := novoAmbiente(t)
	conta, cartao := a.contaCorrente(t), a.contaCartao(t)
	importarExtrato(t, a, conta.ID, linhaExtrato{10, "-450.00", "01", "Pagamento de fatura"})
	pagamento := linhaFatura{"2026-09-10", "Pagamento recebido", "-450,00"}
	lote, linhas := enviarFatura(t, a, cartao.ID, pagamento, pagamento)

	var log bytes.Buffer
	handler := importer.NewHandler(a.svc, slog.New(slog.NewJSONHandler(&log, nil)), 0)
	r := requisicao(t, http.MethodPost, "/api/v1/imports/"+lote+"/confirm", strings.NewReader(corpoDeFatura(
		decidirTransferir(linhas[0].ID, conta.ID, liberar), decidirTransferir(linhas[1].ID, conta.ID, liberar))),
		identidade(a.casa.ID, a.usuario.ID))
	r.Header.Set("Content-Type", "application/json")
	r.SetPathValue("id", lote)
	rec := httptest.NewRecorder()
	handler.Confirm(rec, r)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	assert.Contains(t, log.String(), `"allowed":1`, "duas liberadas, mas só uma tinha lançamento a repetir")
	assert.NotContains(t, log.String(), "45000")
	assert.NotContains(t, log.String(), "Pagamento")
}
