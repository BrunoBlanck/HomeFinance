package gormstore

import (
	"context"
	"fmt"

	"github.com/brunorblanck/homefinance/backend/internal/report"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
	"gorm.io/gorm"
)

// Este arquivo reúne as consultas que servem os RELATÓRIOS (ADR-027, spec
// 0011): leituras agregadas sobre lançamentos, expostas ao pacote report pela
// interface que ele declara. Nenhuma escrita.

var _ report.Ledger = (*TransactionRepository)(nil)

// categoryTotalRow é a projeção dos dois relatórios: uma linha por (categoria,
// kind).
//
// CategoryID é ponteiro para receber a linha em que category_id IS NULL — os
// quatro dialetos agrupam os nulos numa linha só por kind.
type categoryTotalRow struct {
	CategoryID *string
	Kind       string
	Cnt        int64
	Total      int64
}

// Projeção do relatório por categoria. CONSTANTE de compilação: nenhum pedaço
// dela vem de fora (docs/SEGURANCA.md §3, TestSemSQLMontadoNoGormstore).
const reportProjecao = "category_id AS category_id, kind AS kind, " +
	"COUNT(*) AS cnt, COALESCE(SUM(amount_cents), 0) AS total"

// SumByCategory soma, por (categoria, fluxo), os lançamentos VIVOS da
// MOVIMENTAÇÃO da casa no mês de competência com a natureza pedida (ADR-027b).
// Em `expense`, inclui os pagamentos de fatura, com Flow =
// transaction.FlowCardPayment.
//
// O kind vai na CHAVE porque o pagamento e a despesa sem categoria têm ambos
// category_id nulo: agrupados só por categoria virariam uma linha só, e o
// pagamento cairia no balde "Sem categoria".
//
// A conta saiu da chave (emenda ao ADR-032b): o lado do cartão é cortado no
// SQL, por subconsulta. Sem LIMIT e sem ORDER BY: a saída é limitada pela
// ESTRUTURA (≤ category.MaxPerHousehold + 2 linhas), não pelo volume.
//
// As três guardas de vazio: competência ou natureza vazia devolveria
// conjunto vazio em silêncio, e household_id vazio é a porta do BOLA. A
// natureza é fechada também aqui: `transfer_out` pedida como natureza traria
// transferência comum rotulada de pagamento.
func (r *TransactionRepository) SumByCategory(ctx context.Context, householdID, competenceMonth, kind string) ([]report.CategoryTotal, error) {
	if householdID == "" || competenceMonth == "" || kind == "" {
		return nil, fmt.Errorf("soma por categoria exige casa, competência e natureza")
	}

	q, err := r.scopeDoLado(ctx, householdID, transaction.ScopeLedger)
	if err != nil {
		return nil, fmt.Errorf("somando lançamentos por categoria: %w", err)
	}
	q = q.Where("competence_month = ?", competenceMonth)

	switch kind {
	case transaction.KindIncome:
		q = q.Where("kind = ?", transaction.KindIncome)
	case transaction.KindExpense:
		entrada, err := r.entradaNoCartao(ctx, householdID)
		if err != nil {
			return nil, fmt.Errorf("somando lançamentos por categoria: %w", err)
		}
		q = q.Where(despesaOuPagamento,
			transaction.KindExpense, transaction.KindTransferOut, entrada)
	default:
		return nil, fmt.Errorf("soma por categoria: natureza fora de income e expense")
	}
	return somarPorCategoria(q)
}

// SumCardByCategory soma, por (categoria, fluxo), as compras (`expense`) e os
// créditos (`income`) VIVOS das contas de CARTÃO da casa no mês de competência
// — cartão arquivado incluído, transferência nunca.
//
// Os dois fluxos saem da MESMA consulta para que o gasto bruto e os créditos do
// relatório não possam discordar sob escrita concorrente.
func (r *TransactionRepository) SumCardByCategory(ctx context.Context, householdID, competenceMonth string) ([]report.CategoryTotal, error) {
	if householdID == "" || competenceMonth == "" {
		return nil, fmt.Errorf("soma do cartão por categoria exige casa e competência")
	}

	q, err := r.scopeDoLado(ctx, householdID, transaction.ScopeCard)
	if err != nil {
		return nil, fmt.Errorf("somando cartão por categoria: %w", err)
	}
	return somarPorCategoria(q.
		Where("competence_month = ?", competenceMonth).
		Where("kind IN ?", categorizableKinds))
}

// somarPorCategoria é o miolo dos dois relatórios.
func somarPorCategoria(q *gorm.DB) ([]report.CategoryTotal, error) {
	var rows []categoryTotalRow
	err := q.
		Select(reportProjecao).
		Group("category_id").
		Group("kind").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("somando lançamentos por categoria: %w", err)
	}

	out := make([]report.CategoryTotal, 0, len(rows))
	for i := range rows {
		out = append(out, report.CategoryTotal{
			CategoryID: rows[i].CategoryID,
			Flow:       fluxoDoKind(rows[i].Kind),
			TotalCents: rows[i].Total,
			Count:      rows[i].Cnt,
		})
	}
	return out, nil
}
