package transaction

import (
	"context"
	"errors"
	"fmt"
)

// O lado do CARTÃO (spec 0011): GET /card/transactions e
// POST /card/transactions/auto-categorize.
//
// Tudo aqui é ScopeCard, fixo no código. As rotas de movimentação não têm
// parâmetro que traga cartão, e estas não têm parâmetro que traga conta: o lado
// é da rota, nunca do cliente. Corrigir a categoria e excluir uma compra são
// PATCH e DELETE /transactions/{id}, que tratam um recurso por id e servem aos
// dois lados com as mesmas regras.

var (
	// ErrInvalidCardKind — o `kind` pedido não é `expense` nem `income`. O erro
	// não carrega o valor recebido.
	ErrInvalidCardKind = errors.New("tipo inválido na listagem do cartão")

	// ErrUncategorizedWithCategory — pediram "sem categoria" E uma categoria. Os
	// dois se contradizem; responder lista vazia esconderia o engano.
	ErrUncategorizedWithCategory = errors.New("sem categoria e categoria no mesmo filtro")
)

// CardListInput é a janela pedida em GET /card/transactions.
type CardListInput struct {
	// Month é "AAAA-MM", competência, obrigatório.
	Month string

	// Kind é `expense` (as compras) ou `income` (os créditos: estornos e
	// "pagamento recebido" ainda não pareado). Vazio é `expense`.
	// Transferência não é valor aceito e nunca aparece.
	Kind string

	// CategoryID inclui as subcategorias, arquivadas inclusive — o conjunto que
	// a linha do grupo soma em GET /card/reports/by-category. De outra casa é
	// 404. Não combina com Uncategorized.
	CategoryID string

	// Uncategorized restringe ao que ainda não tem categoria.
	Uncategorized bool

	// Cursor e Limit são os mesmos de ListInput.
	Cursor string
	Limit  int
}

// CardTotalsView é a soma e a contagem de um conjunto de linhas do cartão
// (schema CardTotals). Em módulo: o sinal está no kind do conjunto.
type CardTotalsView struct {
	TotalCents int64 `json:"totalCents"`
	Count      int64 `json:"count"`
}

// CardListView é a resposta — schema CardTransactionList. NextCursor está
// sempre presente, nulo quando acabou.
type CardListView struct {
	Items      []View         `json:"items"`
	NextCursor *string        `json:"nextCursor"`
	Summary    CardTotalsView `json:"summary"`
}

// ListCard devolve a página de lançamentos dos cartões da casa — todos,
// arquivados inclusive — e o total do MESMO filtro.
//
// Aporte feito no cartão APARECE aqui, como despesa comum: /investments só fala
// de movimentação, e descontá-lo o faria sumir do produto inteiro. Por isso o
// conjunto de categorias marcadas NÃO vai no filtro — sem ele, o repositório lê
// `expense` e `income` como os kinds crus.
func (s *Service) ListCard(ctx context.Context, ator Actor, in CardListInput) (CardListView, error) {
	householdID := ator.HouseholdID
	if householdID == "" {
		return CardListView{}, ErrNotFound
	}
	if _, err := ParseMonth(in.Month); err != nil {
		return CardListView{}, err
	}
	kind, grupo, err := tipoDoCartao(in.Kind)
	if err != nil {
		return CardListView{}, err
	}
	if in.Uncategorized && in.CategoryID != "" {
		return CardListView{}, ErrUncategorizedWithCategory
	}
	cursor, err := ParseCursor(in.Cursor)
	if err != nil {
		return CardListView{}, err
	}

	// A mesma porta de GET /transactions: categoria de outra casa é 404, e o que
	// desce são os ids canônicos do grupo e das filhas.
	categorias, err := s.recorteDeCategoria(ctx, householdID, in.CategoryID)
	if err != nil {
		return CardListView{}, err
	}

	filtro := ListFilter{
		Scope:           ScopeCard,
		CompetenceMonth: in.Month,
		KindGroup:       grupo,
		CategoryIDs:     categorias,
		Uncategorized:   in.Uncategorized,
	}
	if !cursor.OccurredOn.IsZero() {
		filtro.Cursor = &cursor
	}
	itens, proximo, err := s.pagina(ctx, householdID, filtro, in.Limit)
	if err != nil {
		return CardListView{}, err
	}

	resumo, err := s.repo.Summary(ctx, householdID, SummaryFilter{
		Scope:           ScopeCard,
		CompetenceMonth: in.Month,
		KindGroup:       grupo,
		CategoryIDs:     categorias,
		Uncategorized:   in.Uncategorized,
	})
	if err != nil {
		return CardListView{}, fmt.Errorf("resumindo lançamentos do cartão: %w", err)
	}
	// A conferência de GET /transactions, sobre o resumo inteiro da janela:
	// parcela negativa é dado corrompido, e falha fechada em vez de ser
	// publicada contra um contrato que declara `minimum: 0`.
	if err := conferirResumo(resumo, "", 0); err != nil {
		return CardListView{}, err
	}

	return CardListView{Items: itens, NextCursor: proximo, Summary: totaisDoKind(resumo, kind)}, nil
}

// tipoDoCartao valida o `kind` pedido e devolve o par (kind da linha, grupo do
// filtro). Falha FECHADA: valor desconhecido nunca vira "tudo".
func tipoDoCartao(pedido string) (kind, grupo string, err error) {
	switch pedido {
	case "", KindExpense:
		return KindExpense, KindGroupExpense, nil
	case KindIncome:
		return KindIncome, KindGroupIncome, nil
	default:
		return "", "", ErrInvalidCardKind
	}
}

// totaisDoKind tira do resumo a linha de UM kind. O resumo não filtra por tipo
// no SQL (ver SummaryFilter.KindGroup), então a escolha é feita aqui. Kind que
// não veio é zero: a janela não tem linha dele.
func totaisDoKind(s Summary, kind string) CardTotalsView {
	for _, k := range s.ByKind {
		if k.Kind == kind {
			return CardTotalsView{TotalCents: k.TotalCents, Count: k.Count}
		}
	}
	return CardTotalsView{}
}

// AutoCategorizeCard é AutoCategorize sobre os lançamentos do CARTÃO: mesmas
// regras, tetos, prazo e auditoria, e nenhuma linha de movimentação é lida ou
// alterada.
func (s *Service) AutoCategorizeCard(ctx context.Context, ator Actor, in AutoCategorizeInput) (AutoCategorizeView, error) {
	return s.autoCategorizar(ctx, ator, in, ScopeCard)
}
