package report

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/brunorblanck/homefinance/backend/internal/platform/httpserver"
	"github.com/brunorblanck/homefinance/backend/internal/session"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
)

// Redações do 400 de chave REPETIDA na query — uma por parâmetro, no molde
// de `kindGroup` em GET /transactions ("Informe o tipo uma única vez.", spec
// 0004 §12.5.5) e de `month` em GET /dashboard: cada uma aponta a AÇÃO e só
// isso — não ecoa nenhum dos valores recebidos nem diz quantas ocorrências
// chegaram, porque contar para o cliente o que ele mandou é devolver a
// entrada dele pela porta do erro.
//
// Não são as redações do valor MALFORMADO ("Informe o mês no formato
// AAAA-MM.", "Informe expense ou income."): quem
// mandou dois valores VÁLIDOS precisa da ação certa, e não de uma instrução
// sobre um formato que já estava certo.
const (
	msgMonthRepetido = "Informe o mês uma única vez."
	msgKindRepetido  = "Informe a natureza uma única vez."
)

// Handler expõe os relatórios.
type Handler struct {
	svc *Service
	lg  *slog.Logger
}

// NewHandler monta o handler. Sem trustedProxyCount: relatório não audita e
// não tem limitador próprio, então o IP do cliente não é lido aqui.
func NewHandler(svc *Service, lg *slog.Logger) *Handler {
	if lg == nil {
		lg = slog.Default()
	}
	return &Handler{svc: svc, lg: lg}
}

// ByCategory responde GET /api/v1/reports/by-category (ADR-027, spec 0011): só
// movimentação.
//
// Dois parâmetros são lidos: `month` e `kind`. Qualquer outro (`householdId=`,
// `accountId=`, `categoryId=`, e o antigo `accountGroup=`) é ignorado sem
// efeito — a casa vem do token, e nenhum parâmetro traz linha de cartão para
// esta rota. Nada é normalizado: " 2026-09" e "EXPENSE" são recusados como
// vieram, para o cliente não aprender nada sobre o servidor pela recusa.
// `Cache-Control: no-store` é global (httpserver.SecurityHeaders).
func (h *Handler) ByCategory(w http.ResponseWriter, r *http.Request) {
	ator, ok := h.ator(w, r)
	if !ok {
		return
	}

	// Os dois são lidos por httpserver.SoleQueryValue, e não por
	// `Query().Get`. `Get` devolve o PRIMEIRO valor e descarta o resto em
	// silêncio, então `?kind=expense&kind=income` respondia 200 com uma
	// natureza que proxy, WAF e log podiam ler como outra (HTTP Parameter
	// Pollution). Chave repetida é URL ambígua: 400 no campo repetido, sem
	// olhar se os valores concordam e sem consultar nada.
	//
	// Uma falha por resposta, na ordem month → kind. A recusa NÃO é do valor
	// malformado — essa continua no serviço, e ausente continua chegando lá
	// como "" (mês obrigatório; natureza `expense`).
	q := r.URL.Query()
	month, ok := h.mes(w, q)
	if !ok {
		return
	}
	kind, err := httpserver.SoleQueryValue(q, "kind")
	if err != nil {
		httpserver.WriteValidationError(w, map[string]string{"kind": msgKindRepetido})
		return
	}

	view, err := h.svc.ByCategory(r.Context(), ator, ByCategoryInput{Month: month, Kind: kind})
	if err != nil {
		h.fail(w, r, err, "relatório por categoria")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, view)
}

// CardByCategory responde GET /api/v1/card/reports/by-category (spec 0011): só
// compras do cartão, com os créditos à parte.
//
// UM parâmetro é lido: `month`, sob as mesmas regras de ByCategory. Não há
// filtro por cartão, e `accountId=` é ignorado como qualquer chave
// desconhecida.
func (h *Handler) CardByCategory(w http.ResponseWriter, r *http.Request) {
	ator, ok := h.ator(w, r)
	if !ok {
		return
	}
	month, ok := h.mes(w, r.URL.Query())
	if !ok {
		return
	}

	view, err := h.svc.CardByCategory(r.Context(), ator, CardByCategoryInput{Month: month})
	if err != nil {
		h.fail(w, r, err, "relatório do cartão por categoria")
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, view)
}

// mes lê `month` e responde 400 quando a chave veio repetida. A forma do valor
// é conferida no serviço.
func (h *Handler) mes(w http.ResponseWriter, q url.Values) (string, bool) {
	month, err := httpserver.SoleQueryValue(q, "month")
	if err != nil {
		httpserver.WriteValidationError(w, map[string]string{"month": msgMonthRepetido})
		return "", false
	}
	return month, true
}

// ator monta quem está pedindo: casa e usuário saem do contexto publicado
// pelo RequireAuth (ou seja, do token assinado). O household NUNCA vem de
// corpo, query ou path (docs/SEGURANCA.md §2).
func (h *Handler) ator(w http.ResponseWriter, r *http.Request) (Actor, bool) {
	ident, ok := session.FromContext(r.Context())
	if !ok || ident.HouseholdID == "" {
		httpserver.WriteError(w, http.StatusUnauthorized, httpserver.CodeUnauthenticated, httpserver.MsgUnauthenticated)
		return Actor{}, false
	}
	return Actor{HouseholdID: ident.HouseholdID, UserID: ident.UserID}, true
}

// fail traduz erro de domínio para HTTP.
//
// Só os erros conhecidos viram resposta específica; qualquer outro é 500 com
// mensagem genérica e o detalhe apenas no log (docs/SEGURANCA.md §4). O log
// do 500 leva request_id, operação e a razão — NUNCA centavos, nome de
// categoria ou a query (S8).
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error, contexto string) {
	switch {
	case errors.Is(err, ErrUnauthenticated):
		httpserver.WriteError(w, http.StatusUnauthorized, httpserver.CodeUnauthenticated, httpserver.MsgUnauthenticated)

	case errors.Is(err, transaction.ErrInvalidMonth):
		httpserver.WriteValidationError(w, map[string]string{
			"month": "Informe o mês no formato AAAA-MM.",
		})

	case errors.Is(err, ErrInvalidKind):
		httpserver.WriteValidationError(w, map[string]string{
			"kind": "Informe expense ou income.",
		})

	default:
		h.lg.ErrorContext(r.Context(), "falha em relatório",
			slog.String("request_id", httpserver.RequestIDFromContext(r.Context())),
			slog.String("operacao", contexto),
			slog.String("reason", err.Error()),
		)
		httpserver.WriteError(w, http.StatusInternalServerError, httpserver.CodeInternalError, httpserver.MsgInternalError)
	}
}
