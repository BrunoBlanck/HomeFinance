package gormstore

import (
	"context"

	"github.com/brunorblanck/homefinance/backend/internal/account"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
	"gorm.io/gorm"
)

// Este arquivo é a ÚNICA definição de "movimentação", "cartão" e "pagamento de
// fatura" no SQL (spec 0011). Toda consulta que separa os lados passa por aqui.
//
// Regras que valem para todas as subconsultas abaixo:
//
//   - `household_id` entra em CADA uma, e não só na consulta externa: uma
//     subconsulta sem casa deixaria a conta ou o grupo de outra casa decidir o
//     que aparece nesta (BOLA — docs/SEGURANCA.md §2);
//   - são `IN (SELECT …)` e `EXISTS (SELECT …)` montados pelo GORM com
//     placeholders: ANSI, iguais nos quatro dialetos, e gastam um punhado fixo
//     de parâmetros — nunca um por conta;
//   - `accounts` é lida SEM filtro de `deleted_at` nem de `archived_at`. Conta
//     arquivada continua do lado dela, e conta excluída com histórico não pode
//     fazer o histórico sumir. Só a conta que não existe na casa falha fechada.

// contasDoLado devolve a subconsulta com os ids das contas do lado pedido.
// Escopo vazio ou desconhecido é ErrMissingAccountScope, antes de qualquer SQL.
func (r *TransactionRepository) contasDoLado(ctx context.Context, householdID string, lado transaction.AccountScope) (*gorm.DB, error) {
	q := r.conn(ctx).
		Model(&Account{}).
		Select("id").
		Where("household_id = ?", householdID)

	switch lado {
	case transaction.ScopeLedger:
		return q.Where("kind <> ?", account.KindCreditCard), nil
	case transaction.ScopeCard:
		return q.Where("kind = ?", account.KindCreditCard), nil
	default:
		return nil, transaction.ErrMissingAccountScope
	}
}

// scopeDoLado é scope (casa + linha viva) restrito às contas de um lado.
func (r *TransactionRepository) scopeDoLado(ctx context.Context, householdID string, lado transaction.AccountScope) (*gorm.DB, error) {
	contas, err := r.contasDoLado(ctx, householdID, lado)
	if err != nil {
		return nil, err
	}
	return r.scope(ctx, householdID).Where("account_id IN (?)", contas), nil
}

// pernaNoCartao devolve a subconsulta CORRELACIONADA "existe, no grupo desta
// linha, uma perna viva de um destes kinds em conta de cartão". Ela só faz
// sentido dentro de `EXISTS (?)` ou `NOT EXISTS (?)`, numa consulta externa
// sobre `transactions` sem apelido.
//
// # Por que EXISTS, e não `transfer_group_id IN (SELECT …)`
//
// A forma `IN` monta a lista de TODOS os grupos da história da casa a cada
// consulta, então o custo do mês cresce com os anos de uso. Medido em SQLite
// (docs/BANCO-DE-DADOS.md, spec 0011): numa casa de 5 anos o resumo ia de 0,5
// para 4 ms, e numa de 42 mil linhas, de 1 para 15 ms. O `EXISTS` faz uma busca
// por perna do mês em ix_transactions_group. De quebra, não tem a armadilha do
// `NOT IN` com nulo: grupo nulo não casa com nada, e `NOT EXISTS` responde
// verdadeiro.
//
// Não há filtro de competência: a perna do cartão costuma cair em outro mês (o
// da fatura), e restringi-la perderia o pagamento.
func (r *TransactionRepository) pernaNoCartao(ctx context.Context, householdID string, kinds []string) (*gorm.DB, error) {
	cartoes, err := r.contasDoLado(ctx, householdID, transaction.ScopeCard)
	if err != nil {
		return nil, err
	}
	return r.conn(ctx).
		Table("transactions AS perna").
		Select("1").
		Where("perna.household_id = ?", householdID).
		Where("perna.transfer_group_id = transactions.transfer_group_id").
		Where("perna.deleted_at IS NULL").
		Where("perna.kind IN ?", kinds).
		Where("perna.account_id IN (?)", cartoes), nil
}

// kindsQueQuitam é a perna que quita um cartão: a de ENTRADA. Cartão → conta
// (saque) tem a perna de SAÍDA no cartão e não é pagamento.
var kindsQueQuitam = []string{transaction.KindTransferIn}

// entradaNoCartao é a perna que faz da outra um pagamento de fatura. A linha é
// pagamento quando é `transfer_out`, o grupo dela tem esta perna e a conta dela
// é de movimentação — a terceira condição vem de scopeDoLado.
func (r *TransactionRepository) entradaNoCartao(ctx context.Context, householdID string) (*gorm.DB, error) {
	return r.pernaNoCartao(ctx, householdID, kindsQueQuitam)
}

// scopeSemCartao é a movimentação menos TODO grupo que toque um cartão, em
// qualquer sentido — o universo de GET /transfers. Filtrar no SQL, e não
// depois de ler, é o que mantém a página cheia e o cursor correto.
func (r *TransactionRepository) scopeSemCartao(ctx context.Context, householdID string) (*gorm.DB, error) {
	q, err := r.scopeDoLado(ctx, householdID, transaction.ScopeLedger)
	if err != nil {
		return nil, err
	}
	tocaCartao, err := r.pernaNoCartao(ctx, householdID, transferKinds)
	if err != nil {
		return nil, err
	}
	return q.Where("NOT EXISTS (?)", tocaCartao), nil
}

// Predicados do pagamento de fatura. CONSTANTES de compilação, compostas a
// partir de UMA definição; kinds, ids e subconsultas entram por placeholder.
const (
	// ehPagamentoDeFatura é a condição sobre a linha, já dentro da
	// movimentação. Os `?` são: transfer_out e entradaNoCartao.
	ehPagamentoDeFatura = "(kind = ? AND EXISTS (?))"

	// transferenciaSemPagamento tira os pagamentos das pernas de transferência.
	// Os `?` são os mesmos.
	transferenciaSemPagamento = "(kind <> ? OR NOT EXISTS (?))"

	// despesaOuPagamento é a despesa da movimentação sem descontar aporte.
	// Os `?` são: expense e os dois de ehPagamentoDeFatura.
	despesaOuPagamento = "(kind = ? OR " + ehPagamentoDeFatura + ")"

	// despesaSemAporteOuPagamento é a mesma, sem as categorias marcadas. Os `?`
	// são: expense, as marcadas e os dois de ehPagamentoDeFatura.
	despesaSemAporteOuPagamento = "((kind = ? AND (category_id IS NULL OR category_id NOT IN ?)) OR " +
		ehPagamentoDeFatura + ")"

	// receitaDespesaOuPagamento é tudo o que o painel soma. Os `?` são:
	// categorizableKinds e os dois de ehPagamentoDeFatura.
	receitaDespesaOuPagamento = "(kind IN ? OR " + ehPagamentoDeFatura + ")"
)

// despesaForaDoCartao tira do reprocessamento de transferências a `expense` de
// conta de cartão: ela é compra, e nunca vira `transfer_out` (spec 0011 §3). A
// `income` do cartão continua entrando — é o "pagamento recebido", que vira
// `transfer_in`. Os `?` são: expense e as contas de movimentação.
const despesaForaDoCartao = "(kind <> ? OR account_id IN (?))"

// transactionRow é a linha da listagem mais a projeção de pagamento de fatura.
type transactionRow struct {
	Transaction
	CardPayment int64
}

func (l *transactionRow) entidade() transaction.Transaction {
	t := toTransactionEntity(&l.Transaction)
	t.CardPayment = l.CardPayment == 1
	return *t
}
