package importer_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/brunorblanck/homefinance/backend/internal/importer"
	"github.com/brunorblanck/homefinance/backend/internal/importer/dedup"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regressão do defeito que o QA achou na T9 da spec 0011 (§15).
//
// O pagamento já entrou pelo EXTRATO; depois, na revisão da FATURA, a pessoa
// escolhe "Registrar como pago com uma conta…". O par novo criaria uma SEGUNDA
// saída na conta: Despesas e saldo dobravam. Agora a confirmação é recusada.
func TestPagamentoJaNoExtratoNaoERegistradoDeNovoPelaFatura(t *testing.T) {
	t.Parallel()

	const pago = int64(450_00)
	for _, caso := range []struct {
		nome    string
		pareado bool
		// palavra é a palavra-chave da conta: é ela que faz a análise da fatura
		// sugerir a contraparte e procurar a perna já registrada.
		palavra string
		// status da linha "Pagamento recebido" na revisão da fatura.
		status dedup.Status
		// transfere diz se "registrar como pago" chega a ser oferecido.
		transfere bool
	}{
		{"(a) despesa comum", false, "", dedup.StatusCardPayment, true},
		{"(a) despesa comum, conta com palavra-chave", false, "pagamento recebido", dedup.StatusCardPayment, true},
		{"(b) pareado", true, "", dedup.StatusCardPayment, true},
		{"(b) pareado, conta com palavra-chave", true, "pagamento recebido", dedup.StatusTransferAlreadyRegistered, false},
	} {
		t.Run(caso.nome, func(t *testing.T) {
			t.Parallel()
			a := novoAmbiente(t)
			conta, cartao := a.contaCorrente(t), a.contaCartao(t)
			if caso.palavra != "" {
				a.palavrasNaConta(t, conta.ID, caso.palavra)
			}

			// 1) O extrato, com o pagamento no dia 10.
			extrato := loteDaResposta(t, enviarPelaAPI(t, a, conta.ID, "extrato.csv",
				csvExtratoNoMes(9, linhaExtrato{10, "-450.00", "01", "Pagamento de fatura"})))
			linha := linhaComDescricao(t, revisarPelaAPI(t, a, extrato.ID).Items, "Pagamento de fatura")
			decisao := fmt.Sprintf(`{"decisions":[{"rowId":%q,"action":"import"}]}`, linha.ID)
			if caso.pareado {
				decisao = fmt.Sprintf(`{"decisions":[{"rowId":%q,"action":"transfer","counterpartAccountId":%q}]}`,
					linha.ID, cartao.ID)
			}
			require.Equal(t, 1, resultadoDaResposta(t, confirmarPelaAPI(t, a, extrato.ID, decisao)).Imported)

			despesasAntes, saldosAntes := despesasDoMes(t, a), a.saldos(t)
			require.Equal(t, -pago, saldosAntes[conta.ID])

			// 2) A fatura traz o MESMO pagamento, mesmo valor e mesmo dia.
			fatura := loteDaResposta(t, enviarPelaAPI(t, a, cartao.ID, "fatura.csv",
				csvFaturaAPI(linhaFatura{"2026-09-10", "Pagamento recebido", "-450,00"})))
			recebido := linhaComDescricao(t, revisarPelaAPI(t, a, fatura.ID).Items, "Pagamento recebido")
			assert.Equal(t, string(caso.status), recebido.Status)

			rec := confirmarPelaAPI(t, a, fatura.ID, fmt.Sprintf(
				`{"decisions":[{"rowId":%q,"action":"transfer","counterpartAccountId":%q}],%s}`,
				recebido.ID, conta.ID, confirmacaoDeFatura))
			if !caso.transfere {
				// Aqui a proteção funciona: a linha só oferece vincular ou pular.
				assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
				assert.Equal(t, despesasAntes, despesasDoMes(t, a))
				assert.Equal(t, saldosAntes, a.saldos(t))
				return
			}

			motivo := importer.DuplicateReasonTransaction
			if caso.pareado {
				motivo = importer.DuplicateReasonTransfer
			}
			assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
			assert.Equal(t, map[string]string{
				recebido.ID + ".reason":      motivo,
				recebido.ID + ".occurredOn":  "2026-09-10",
				recebido.ID + ".amountCents": "45000",
			}, camposDaRecusa(t, rec))
			assert.Equal(t, despesasAntes, despesasDoMes(t, a), "Despesas não dobra")
			assert.Equal(t, saldosAntes, a.saldos(t), "nenhum saldo se move")
		})
	}
}

func despesasDoMes(t *testing.T, a *ambiente) int64 {
	t.Helper()
	rec := httptest.NewRecorder()
	a.handlerLancamento().List(rec, requisicao(t, http.MethodGet, "/api/v1/transactions?month=2026-09",
		strings.NewReader(""), identidade(a.casa.ID, a.usuario.ID)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var v transaction.ListView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &v))
	return v.Summary.ExpenseCents
}
