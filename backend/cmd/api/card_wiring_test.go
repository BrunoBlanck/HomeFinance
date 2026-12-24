package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brunorblanck/homefinance/backend/internal/account"
	"github.com/brunorblanck/homefinance/backend/internal/category"
	"github.com/brunorblanck/homefinance/backend/internal/civil"
	"github.com/brunorblanck/homefinance/backend/internal/classify"
	"github.com/brunorblanck/homefinance/backend/internal/household"
	"github.com/brunorblanck/homefinance/backend/internal/platform/config"
	"github.com/brunorblanck/homefinance/backend/internal/platform/httpserver"
	"github.com/brunorblanck/homefinance/backend/internal/platform/logging"
	"github.com/brunorblanck/homefinance/backend/internal/platform/storage"
	"github.com/brunorblanck/homefinance/backend/internal/platform/storage/gormstore"
	"github.com/brunorblanck/homefinance/backend/internal/report"
	"github.com/brunorblanck/homefinance/backend/internal/session"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// As três rotas do cartão (spec 0011) com a fiação REAL: a tabela de
// buildRoutes, o ServeMux de newMux, o RequireAuth de produção e serviços sobre
// SQLite. Contar middlewares não veria o handler da movimentação registrado no
// caminho do cartão — a resposta teria até a mesma forma no auto-categorize.

const (
	rotaCategorizarMovimentacao = "/api/v1/transactions/auto-categorize"
	rotaCategorizarCartao       = "/api/v1/card/transactions/auto-categorize"
)

// autenticadorDeTeste faz as vezes da sessão: a casa vem de um cabeçalho que só
// este teste conhece, e sem ele a requisição é anônima.
type autenticadorDeTeste struct{}

func (autenticadorDeTeste) Authenticate(r *http.Request) (session.Identity, error) {
	casa := r.Header.Get("X-Casa-De-Teste")
	if casa == "" {
		return session.Identity{}, errors.New("sem sessão")
	}
	return session.Identity{UserID: "u-1", HouseholdID: casa, Role: session.RoleOwner, SessionID: "s-1"}, nil
}

type apiDoCartao struct {
	handler http.Handler
	casa    string
}

// novaAPIDoCartao grava uma compra de 50,00 no cartão e uma de 20,00 na conta,
// com a MESMA descrição, que a palavra-chave de uma categoria reconhece.
func novaAPIDoCartao(t *testing.T) apiDoCartao {
	t.Helper()
	ctx := t.Context()

	db, err := storage.Open(ctx, storage.Options{
		Driver: storage.DriverSQLite, DSN: filepath.Join(t.TempDir(), "card-wiring.db"),
		MaxOpenConns: 1, MaxIdleConns: 1,
	}, logging.Discard())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, storage.Migrate(ctx, db, nil, gormstore.Models()...))

	uow := gormstore.NewUnitOfWork(db)
	contas := gormstore.NewAccountRepository(db)
	categorias := gormstore.NewCategoryRepository(db)
	razao := gormstore.NewTransactionRepository(db)
	casas := gormstore.NewHouseholdRepository(db)

	const casa = "00000000-0000-7000-9000-000000000001"
	agora := time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)
	require.NoError(t, casas.Create(ctx, &household.Household{
		ID: casa, Name: "Casa", Timezone: household.DefaultTimezone, Currency: household.DefaultCurrency,
		CreatedAt: agora, UpdatedAt: agora,
	}))
	_, err = category.NewService(categorias, uow).Create(ctx, category.Actor{HouseholdID: casa, UserID: "u-1"},
		category.CreateInput{Name: "Mercado", Kind: category.KindExpense, Keywords: []string{"zaffari"}})
	require.NoError(t, err)

	svc := transaction.NewService(razao, contas, categorias, gormstore.NewCardStatementRepository(db), uow,
		classify.NewLoader(categorias, contas))
	for i, c := range []struct {
		nome, kind string
		valor      int64
	}{{"Conta", account.KindChecking, 2_000}, {"Cartao", account.KindCreditCard, 5_000}} {
		id := "00000000-0000-7000-b000-00000000000" + string(rune('1'+i))
		require.NoError(t, contas.Create(ctx, &account.Account{
			ID: id, HouseholdID: casa, Name: c.nome, NameNorm: strings.ToLower(c.nome), Kind: c.kind,
			Institution: account.InstitutionOther, OpeningDate: civil.MustNew(2026, 1, 1),
			CreatedAt: agora, UpdatedAt: agora,
		}))
		chave := sha256.Sum256([]byte(c.nome))
		_, err := svc.CreateBatch(ctx, transaction.Actor{HouseholdID: casa, UserID: "u-1"}, transaction.CreateBatchInput{
			Source: transaction.SourceManual,
			Rows: []transaction.NewTransaction{{
				Kind: transaction.KindExpense, AccountID: id, AmountCents: c.valor,
				Description: "Zaffari", OccurredOn: civil.MustNew(2026, 9, 10), DedupKey: hex.EncodeToString(chave[:]),
			}},
		})
		require.NoError(t, err)
	}

	deps := depsComLimitadoresReais()
	deps.requireAuth = httpserver.RequireAuth(autenticadorDeTeste{})
	deps.transaction = transaction.NewHandler(svc, logging.Discard(), 0)
	deps.report = report.NewHandler(report.NewService(razao, categorias, logging.Discard()), logging.Discard())
	return apiDoCartao{handler: httpserver.ErrorShim(newMux(buildRoutes(deps))), casa: casa}
}

func (a apiDoCartao) pedir(ctx context.Context, metodo, caminho, casa, corpo string) *httptest.ResponseRecorder {
	var leitor io.Reader = http.NoBody
	if corpo != "" {
		leitor = strings.NewReader(corpo)
	}
	r := httptest.NewRequestWithContext(ctx, metodo, caminho, leitor)
	if corpo != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if casa != "" {
		r.Header.Set("X-Casa-De-Teste", casa)
	}
	rec := httptest.NewRecorder()
	a.handler.ServeHTTP(rec, r)
	return rec
}

func TestRotasDoCartaoServemOLadoDoCartao(t *testing.T) {
	t.Parallel()
	a := novaAPIDoCartao(t)

	ler := func(metodo, caminho, corpo string, destino any) {
		t.Helper()
		rec := a.pedir(t.Context(), metodo, caminho, a.casa, corpo)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), destino))
	}

	var cartao transaction.CardListView
	ler(http.MethodGet, "/api/v1/card/transactions?month=2026-09", "", &cartao)
	assert.Equal(t, transaction.CardTotalsView{TotalCents: 5_000, Count: 1}, cartao.Summary)

	// O lado é da rota: nenhum parâmetro traz cartão para a movimentação.
	var movimentacao transaction.ListView
	ler(http.MethodGet, "/api/v1/transactions?month=2026-09&scope=card&accountGroup=credit", "", &movimentacao)
	assert.EqualValues(t, 2_000, movimentacao.Summary.ExpenseCents)
	assert.EqualValues(t, 1, movimentacao.Summary.Count)

	// `credits` só existe no relatório do cartão.
	var relatorio struct {
		TotalCents int64           `json:"totalCents"`
		Credits    json.RawMessage `json:"credits"`
	}
	ler(http.MethodGet, "/api/v1/card/reports/by-category?month=2026-09", "", &relatorio)
	assert.EqualValues(t, 5_000, relatorio.TotalCents)
	assert.NotEmpty(t, relatorio.Credits)

	// O auto-categorize do cartão grava na compra do cartão e só nela.
	var resultado transaction.AutoCategorizeView
	ler(http.MethodPost, rotaCategorizarCartao, `{"month":"2026-09","dryRun":false}`, &resultado)
	assert.EqualValues(t, 1, resultado.Categorized)
	ler(http.MethodGet, "/api/v1/card/transactions?month=2026-09", "", &cartao)
	require.Len(t, cartao.Items, 1)
	assert.NotNil(t, cartao.Items[0].CategoryID)
	ler(http.MethodGet, "/api/v1/transactions?month=2026-09", "", &movimentacao)
	require.Len(t, movimentacao.Items, 1)
	assert.Nil(t, movimentacao.Items[0].CategoryID, "a linha da conta não é tocada")
}

func TestRotasDoCartaoExigemSessao(t *testing.T) {
	t.Parallel()
	a := novaAPIDoCartao(t)

	for _, c := range []struct{ metodo, caminho, corpo string }{
		{http.MethodGet, "/api/v1/card/reports/by-category?month=2026-09", ""},
		{http.MethodGet, "/api/v1/card/transactions?month=2026-09", ""},
		{http.MethodPost, rotaCategorizarCartao, `{"month":"2026-09","dryRun":false}`},
	} {
		rec := a.pedir(t.Context(), c.metodo, c.caminho, "", c.corpo)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, c.caminho)
	}
}

// As duas rotas de auto-categorize dividem UM balde por casa: alternar entre
// elas não dobra a cota (spec 0011 §2.2 e §7, casos de abuso).
func TestAutoCategorizeDoCartaoDivideOBaldeComODaMovimentacao(t *testing.T) {
	t.Parallel()
	a := novaAPIDoCartao(t)
	const corpo = `{"month":"2026-09","dryRun":true}`
	rotas := []string{rotaCategorizarMovimentacao, rotaCategorizarCartao}

	cota := config.DefaultRateLimits().AutoCategorize.Requests
	for i := range cota {
		rec := a.pedir(t.Context(), http.MethodPost, rotas[i%2], a.casa, corpo)
		require.Equal(t, http.StatusOK, rec.Code, "chamada %d da cota: %s", i+1, rec.Body.String())
	}
	for _, rota := range rotas {
		rec := a.pedir(t.Context(), http.MethodPost, rota, a.casa, corpo)
		assert.Equal(t, http.StatusTooManyRequests, rec.Code, rota)
		assert.NotEmpty(t, rec.Header().Get("Retry-After"), rota)
	}

	// O teto é por casa.
	rec := a.pedir(t.Context(), http.MethodPost, rotaCategorizarCartao, "outra-casa", corpo)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}
