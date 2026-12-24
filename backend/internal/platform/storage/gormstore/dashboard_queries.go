package gormstore

import (
	"context"
	"fmt"

	"github.com/brunorblanck/homefinance/backend/internal/dashboard"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
)

// Este arquivo reúne as consultas que servem o PAINEL (spec 0008, ADR-031;
// spec 0011): leitura agregada sobre lançamentos, exposta ao pacote dashboard
// pela interface que ELE declara. Nenhuma escrita.
//
// O arranjo é o mesmo de report_queries.go (ADR-027a): o método é do
// TransactionRepository e NÃO entra na interface transaction.Repository —
// quem precisa dele é o painel, e é o painel que diz do que precisa.

var _ dashboard.Ledger = (*TransactionRepository)(nil)

// flowRow é a projeção de SumMonthByFlow: uma linha por kind.
type flowRow struct {
	Kind        string
	Cnt         int64
	Total       int64
	MarkedTotal int64
	MarkedCnt   int64
}

// Projeção do painel. As duas são CONSTANTES de compilação, como as do
// Summary: a segunda é a primeira mais duas colunas, e nenhum pedaço de
// nenhuma das duas vem de fora — os ids entram por placeholder `?`, nunca no
// texto (docs/SEGURANCA.md §3, TestSemSQLMontadoNoGormstore).
//
// A segunda tem DOIS `?`, e os dois recebem o MESMO conjunto: o dinheiro
// marcado e a contagem marcada são perguntas diferentes sobre as MESMAS
// linhas, e é por saírem da mesma varredura que elas não podem discordar.
const (
	dashboardProjecao = "kind AS kind, COUNT(*) AS cnt, COALESCE(SUM(amount_cents), 0) AS total"

	dashboardProjecaoComMarcados = dashboardProjecao +
		", COALESCE(SUM(CASE WHEN category_id IN (?) THEN amount_cents ELSE 0 END), 0) AS marked_total" +
		", SUM(CASE WHEN category_id IN (?) THEN 1 ELSE 0 END) AS marked_cnt"
)

// fluxoDoKind traduz o kind da linha agregada para o vocabulário de fluxo.
//
// Só vale para consultas cujo WHERE admite `transfer_out` EXCLUSIVAMENTE como
// pagamento de fatura (ehPagamentoDeFatura) — as do painel e do relatório.
func fluxoDoKind(kind string) string {
	if kind == transaction.KindTransferOut {
		return transaction.FlowCardPayment
	}
	return kind
}

// SumMonthByFlow agrega por fluxo os lançamentos VIVOS da MOVIMENTAÇÃO da casa
// no mês de COMPETÊNCIA: `income`, `expense` e os pagamentos de fatura.
//
// UMA consulta para todos os números da faixa. Uma por número varreria o mesmo
// índice várias vezes e, pior, eles poderiam DISCORDAR entre si se uma escrita
// entrasse no meio.
//
// # O pagamento entra pelo WHERE, e não pela projeção
//
// `kind IN (income, expense) OR (kind = transfer_out AND <o grupo tem entrada em cartão>)`:
// a única `transfer_out` que passa é pagamento, então `GROUP BY kind` já o
// separa e não é preciso a tabela derivada do Summary. Toda outra perna nunca é
// LIDA (ADR-016), em vez de podada depois em Go.
//
// # O lado do cartão sai no SQL (emenda ao ADR-031b)
//
// Antes a conta ia na chave de agrupamento e o serviço separava o cartão em Go.
// Com a listagem obrigada a filtrar no SQL, manter o painel em Go criaria duas
// definições de "cartão". Id de conta continua fora do comando: é subconsulta.
//
// Tudo é ANSI, sem função de data e sem `ORDER BY`. Entra por
// ix_transactions_competence.
//
// # Conjunto de categorias vazio NÃO é erro aqui
//
// Vazio significa "esta casa não marca investimento". As duas colunas
// condicionais simplesmente NÃO entram na consulta, e `IN ()` — erro de sintaxe
// em três dialetos e `1=0` no quarto — nunca é emitido (ADR-029f).
func (r *TransactionRepository) SumMonthByFlow(
	ctx context.Context, householdID, competenceMonth string, markedCategoryIDs []string,
) ([]dashboard.FlowTotals, error) {
	// As guardas vêm ANTES de qualquer SQL: `competence_month = ''` devolveria
	// um mês inteiramente zerado em silêncio, e casa vazia é a porta do BOLA
	// (docs/SEGURANCA.md §2).
	if householdID == "" || competenceMonth == "" {
		return nil, fmt.Errorf("resumo do painel exige a casa e a competência")
	}

	ids := dedupeStrings(markedCategoryIDs)
	// Acima do teto é ERRO ALTO, e não uma consulta fatiada: fatiar uma
	// agregação obrigaria a somar fatias de dinheiro (ADR-029 j.2).
	if len(ids) > maxCategoryFilterIDs {
		return nil, fmt.Errorf("resumindo o mês do painel: %w", transaction.ErrTooManyCategories)
	}

	q, err := r.scopeDoLado(ctx, householdID, transaction.ScopeLedger)
	if err != nil {
		return nil, fmt.Errorf("resumindo o mês do painel: %w", err)
	}
	entrada, err := r.entradaNoCartao(ctx, householdID)
	if err != nil {
		return nil, fmt.Errorf("resumindo o mês do painel: %w", err)
	}
	q = q.
		Where("competence_month = ?", competenceMonth).
		Where(receitaDespesaOuPagamento, categorizableKinds, transaction.KindTransferOut, entrada)

	if len(ids) == 0 {
		q = q.Select(dashboardProjecao)
	} else {
		// O MESMO conjunto nos dois `?`: dinheiro marcado e contagem marcada
		// são duas perguntas sobre as MESMAS linhas.
		q = q.Select(dashboardProjecaoComMarcados, ids, ids)
	}

	var rows []flowRow
	if err := q.Group("kind").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("resumindo o mês do painel: %w", err)
	}

	// Os números sobem CRUS: nenhuma subtração acontece aqui. `total − marked`
	// é aritmética do SERVIÇO, e só depois de ele VERIFICAR a desigualdade
	// `0 ≤ marcado ≤ total` (ADR-029 j.1).
	out := make([]dashboard.FlowTotals, 0, len(rows))
	for i := range rows {
		out = append(out, dashboard.FlowTotals{
			Flow:             fluxoDoKind(rows[i].Kind),
			Count:            rows[i].Cnt,
			TotalCents:       rows[i].Total,
			MarkedCount:      rows[i].MarkedCnt,
			MarkedTotalCents: rows[i].MarkedTotal,
		})
	}
	return out, nil
}
