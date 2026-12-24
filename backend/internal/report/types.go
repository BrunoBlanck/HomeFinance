// Package report produz os relatórios do mês — leitura pura (ADR-027).
//
// Relatório é CONSUMIDOR de dois domínios (lançamento e categoria) e não
// pertence a nenhum deles: colocá-lo em `transaction` faria aquele serviço
// conhecer a árvore de categorias e crescer sem fim. Por isso este pacote
// declara as interfaces que precisa (Ledger e Categories) e os repositórios já
// existentes as satisfazem. Nenhuma escrita, nenhuma
// auditoria, nenhum UnitOfWork.
//
// Regras que o pacote sustenta:
//   - toda consulta é escopada pelo household_id do TOKEN (docs/SEGURANCA.md
//     §2); o id de uma categoria de outra casa nunca é sequer consultado;
//   - dinheiro é int64 em centavos (ADR-003) e o percentual trafega como
//     inteiro em pontos-base, apurado AQUI (ADR-027c) — o cliente formata,
//     nunca calcula;
//   - o "mês" é COMPETÊNCIA (ADR-023c) e transferência nunca entra (ADR-016),
//     com uma exceção: o pagamento de fatura, que é despesa da movimentação;
//   - movimentação e cartão não se misturam (spec 0011). São dois relatórios,
//     cada um com a sua consulta, e quem separa os lados é o SQL — este pacote
//     não conhece conta nem recebe parâmetro que escolha o lado.
package report

import (
	"context"
	"errors"

	"github.com/brunorblanck/homefinance/backend/internal/category"
)

// BasisPointsTotal é o inteiro que representa 100 % (1 bp = 0,01 %).
const BasisPointsTotal = 10_000

// O que um item de nível 1 é (schema CategoryReportBucket). Conjunto FECHADO.
// Dois deles têm categoryId nulo, e é por isto — nunca pelo nulo — que o cliente
// os distingue.
const (
	// BucketCategory é um grupo de categoria da casa.
	BucketCategory = "category"
	// BucketUncategorized é "Sem categoria".
	BucketUncategorized = "uncategorized"
	// BucketCardPayment é "Pagamento de fatura". Só em ByCategory com `expense`,
	// no máximo um, e só quando há pagamento no mês.
	BucketCardPayment = "card_payment"
)

// Erros de domínio. Nenhum carrega detalhe interno nem dado de outra casa.
var (
	// ErrUnauthenticated — ator sem casa. O handler já barrou antes; a guarda
	// no serviço é defesa em profundidade, para que nenhuma consulta rode com
	// household_id vazio (que devolveria vazio em silêncio, ou pior).
	ErrUnauthenticated = errors.New("autenticação necessária")

	// ErrInvalidKind — natureza fora da allowlist {expense, income}. É 400 em
	// `fields.kind`, conferido ANTES de qualquer consulta.
	ErrInvalidKind = errors.New("natureza inválida")

	// errTooManyRows — a agregação devolveu mais linhas do que a estrutura
	// permite (maxLinhasMovimentacao, maxLinhasCartao). Não é entrada do
	// usuário: é banco em estado inesperado, e a resposta é 500 genérico com a
	// CONTAGEM no log — nunca os valores.
	errTooManyRows = errors.New("linhas demais na agregação por categoria")

	// errTotalOverflow — a soma dos totais não é representável: ou não cabe
	// em int64, ou uma das parcelas é negativa (centavos e COUNT(*) nunca
	// são). Só um banco adulterado chega aqui — cada lançamento respeita
	// MaxAmountCents —, mas o relatório publica totalCents como int64 e não
	// pode mentir: 500, e nenhum número inventado (ADR-027f).
	errTotalOverflow = errors.New("total do mês fora da faixa representável")
)

// CategoryTotal é UMA linha da agregação `GROUP BY category_id, kind` (spec
// 0011). É projeção de consulta, não conceito de negócio.
type CategoryTotal struct {
	// CategoryID nulo é "sem categoria" — EXCETO quando Flow é
	// transaction.FlowCardPayment: pagamento de fatura não tem categoria por
	// desenho e não é pendência. Olhe Flow antes de CategoryID.
	CategoryID *string

	// Flow é `expense`, `income` ou transaction.FlowCardPayment. É ele, e não
	// CategoryID, que separa o pagamento de fatura do balde "Sem categoria".
	Flow string

	TotalCents int64
	Count      int64
}

// Ledger é o que o relatório precisa do domínio de lançamentos. Interface no
// consumidor (ADR-027a), satisfeita por gormstore.TransactionRepository.
type Ledger interface {
	// SumByCategory soma, por (categoria, fluxo), os lançamentos VIVOS da
	// MOVIMENTAÇÃO da casa no mês de competência com a natureza pedida
	// (`expense` ou `income`; outra é erro). Em `expense` inclui os pagamentos
	// de fatura, em linha própria. Nenhuma linha de conta de cartão entra.
	//
	// Nenhum dos três filtros pode ser vazio — a implementação recusa, porque
	// `competence_month = ''` devolve vazio em silêncio.
	SumByCategory(ctx context.Context, householdID, competenceMonth, kind string) ([]CategoryTotal, error)

	// SumCardByCategory soma, por (categoria, fluxo), as compras (`expense`) e
	// os créditos (`income`) VIVOS das contas de cartão da casa no mês, cartão
	// arquivado incluído. Transferência nunca aparece. Os dois fluxos vêm da
	// MESMA consulta.
	SumCardByCategory(ctx context.Context, householdID, competenceMonth string) ([]CategoryTotal, error)
}

// Categories é o que o relatório precisa do domínio de categorias. Já
// satisfeita por gormstore.CategoryRepository.
type Categories interface {
	// List devolve TODAS as categorias da casa (grupos e folhas). O relatório
	// sempre pede includeArchived = true: categoria arquivada continua
	// contando (PLANOS.md §4.4).
	List(ctx context.Context, householdID string, includeArchived bool) ([]category.Category, error)
}

// Actor é quem pede o relatório. Casa e usuário vêm do token, nunca da
// requisição. Sem IP: leitura não audita.
type Actor struct {
	HouseholdID string
	UserID      string
}

// ByCategoryInput é a entrada de GET /reports/by-category, como veio da
// query — a validação acontece no serviço, antes de qualquer consulta.
type ByCategoryInput struct {
	// Month é "YYYY-MM" (competência). Obrigatório.
	Month string
	// Kind é `expense` ou `income`. Vazio vira `expense`.
	Kind string
}

// CardByCategoryInput é a entrada de GET /card/reports/by-category, como veio
// da query.
type CardByCategoryInput struct {
	// Month é "YYYY-MM" (competência). Obrigatório.
	Month string
}

// --- DTOs de resposta (docs/SEGURANCA.md §4: nunca a entidade direto) -----

// CategoryReportView é a resposta de GET /reports/by-category (schema
// CategoryReport).
type CategoryReportView struct {
	Month string `json:"month"`
	Kind  string `json:"kind"`
	// TotalCents e Count incluem os pagamentos de fatura em `expense` e não
	// incluem aporte nem resgate.
	TotalCents int64 `json:"totalCents"`
	Count      int64 `json:"count"`
	// Items está sempre inicializado: mês vazio é `[]`, nunca `null`.
	Items []CategoryReportGroupView `json:"items"`
}

// CardCategoryReportView é a resposta de GET /card/reports/by-category (schema
// CardCategoryReport).
type CardCategoryReportView struct {
	Month string `json:"month"`
	// TotalCents e Count são as compras BRUTAS: Credits não abate.
	TotalCents int64 `json:"totalCents"`
	Count      int64 `json:"count"`
	// Items está sempre inicializado: mês vazio é `[]`, nunca `null`.
	Items []CategoryReportGroupView `json:"items"`
	// Credits são as linhas `income` do cartão: estornos e "pagamento recebido"
	// ainda não pareado.
	Credits CardTotalsView `json:"credits"`
}

// CardTotalsView é soma e contagem de um conjunto de linhas do cartão (schema
// CardTotals).
type CardTotalsView struct {
	TotalCents int64 `json:"totalCents"`
	Count      int64 `json:"count"`
}

// CategoryReportGroupView é um grupo (nível 1) ou um dos dois baldes, "Sem
// categoria" e "Pagamento de fatura" (schema CategoryReportGroup). Nos baldes,
// CategoryID e Name são nulos, Children é vazio e direct* == total*. Quem os
// distingue é Bucket.
type CategoryReportGroupView struct {
	Bucket        string  `json:"bucket"`
	CategoryID    *string `json:"categoryId"`
	Name          *string `json:"name"`
	ArchivedAt    *string `json:"archivedAt"`
	TotalCents    int64   `json:"totalCents"`
	Count         int64   `json:"count"`
	ShareBp       int64   `json:"shareBp"`
	DirectCents   int64   `json:"directCents"`
	DirectCount   int64   `json:"directCount"`
	DirectShareBp int64   `json:"directShareBp"`
	// Children está sempre inicializado: grupo sem filha é `[]`, nunca `null`.
	Children []CategoryReportChildView `json:"children"`
}

// CategoryReportChildView é uma subcategoria dentro do grupo (schema
// CategoryReportChild).
type CategoryReportChildView struct {
	CategoryID string  `json:"categoryId"`
	Name       string  `json:"name"`
	ArchivedAt *string `json:"archivedAt"`
	TotalCents int64   `json:"totalCents"`
	Count      int64   `json:"count"`
	ShareBp    int64   `json:"shareBp"`
}
