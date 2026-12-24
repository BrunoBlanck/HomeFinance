package investment_test

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brunorblanck/homefinance/backend/internal/account"
	"github.com/brunorblanck/homefinance/backend/internal/category"
	"github.com/brunorblanck/homefinance/backend/internal/civil"
	"github.com/brunorblanck/homefinance/backend/internal/classify"
	"github.com/brunorblanck/homefinance/backend/internal/investment"
	"github.com/brunorblanck/homefinance/backend/internal/platform/logging"
	"github.com/brunorblanck/homefinance/backend/internal/platform/storage"
	"github.com/brunorblanck/homefinance/backend/internal/platform/storage/gormstore"
	"github.com/brunorblanck/homefinance/backend/internal/textnorm"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
)

// O corte do cartão (spec 0011) mora no SQL, então estes testes rodam contra
// SQLite e os repositórios reais. Cada casa tem conta, cartão e um cartão
// arquivado, todos com a MESMA descrição e a mesma categoria: escopo caído
// aparece como soma inflada.

// casaReal é uma casa povoada; os ids dos lançamentos ficam por conta.
type casaReal struct {
	id, corrente, cartao, cartaoVelho string
	mercado, aportes                  string
}

type bancoReal struct {
	razao *gormstore.TransactionRepository
	svc   *investment.Service
	a, b  casaReal
	seq   int
}

func (d *bancoReal) id() string { d.seq++; return uuidDe(d.seq) }

func montarBancoReal(t *testing.T) *bancoReal {
	t.Helper()
	ctx := t.Context()
	db, err := storage.Open(ctx, storage.Options{
		Driver: storage.DriverSQLite, DSN: filepath.Join(t.TempDir(), "investment-test.db"),
		MaxOpenConns: 1, MaxIdleConns: 1,
	}, logging.Discard())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, storage.Migrate(ctx, db, nil, gormstore.Models()...))

	contas := gormstore.NewAccountRepository(db)
	categorias := gormstore.NewCategoryRepository(db)
	d := &bancoReal{razao: gormstore.NewTransactionRepository(db)}

	criarCasa := func() casaReal {
		c := casaReal{id: d.id()}
		conta := func(nome, kind string, arquivadaEm *time.Time) string {
			id := d.id()
			require.NoError(t, contas.Create(ctx, &account.Account{
				ID: id, HouseholdID: c.id, Name: nome, NameNorm: textnorm.Normalize(nome), Kind: kind,
				Institution: account.InstitutionOther, OpeningDate: civil.MustNew(2026, 1, 1),
				ArchivedAt: arquivadaEm, CreatedAt: relogioFixo, UpdatedAt: relogioFixo,
			}))
			return id
		}
		categoria := func(nome, kind, palavra string) string {
			id := d.id()
			require.NoError(t, categorias.Create(ctx, &category.Category{
				ID: id, HouseholdID: c.id, Name: nome, NameNorm: textnorm.Normalize(nome), Kind: kind,
				CreatedAt: relogioFixo, UpdatedAt: relogioFixo,
			}))
			require.NoError(t, categorias.ReplaceKeywords(ctx, c.id, id, []category.Keyword{{
				ID: d.id(), HouseholdID: c.id, CategoryID: id, Keyword: palavra, Norm: palavra,
				CreatedAt: relogioFixo,
			}}))
			return id
		}
		c.corrente = conta("Corrente", account.KindChecking, nil)
		c.cartao = conta("Cartão", account.KindCreditCard, nil)
		c.cartaoVelho = conta("Cartão antigo", account.KindCreditCard, &relogioFixo)
		c.mercado = categoria("Mercado", category.KindExpense, "zaffari")
		c.aportes = categoria("Aportes", category.KindInvestment, "tesouro direto")
		return c
	}
	d.a, d.b = criarCasa(), criarCasa()

	d.svc = investment.NewService(d.razao, categorias, contas, classify.NewLoader(categorias, contas),
		gormstore.NewUnitOfWork(db), logging.Discard(),
		investment.WithClock(func() time.Time { return relogioFixo }))
	return d
}

// lancar grava uma linha de setembro e devolve o id. Categoria vazia é "sem
// categoria".
func (d *bancoReal) lancar(t *testing.T, casa, conta, kind string, cents int64, categoria string) string {
	t.Helper()
	tx := lanc(casa, d.id(), kind, "Tesouro Direto", cents, 10, "2026-09", categoria)
	tx.AccountID = conta
	tx.DedupKey, tx.DedupOrdinal = fmt.Sprintf("%064d", d.seq), 1
	tx.CreatedBy = "user-1"
	tx.CreatedAt, tx.UpdatedAt = relogioFixo, relogioFixo
	require.NoError(t, d.razao.CreateBatch(t.Context(), casa, []transaction.Transaction{tx}))
	return tx.ID
}

// Critério 9 da spec 0011, o lado de /investments: aporte e resgate no cartão
// não entram na lista, nos totais nem na série.
func TestInvestimentoNoCartaoNaoApareceEmInvestimentos(t *testing.T) {
	t.Parallel()
	d := montarBancoReal(t)

	naConta := map[string]string{}
	for i, c := range []casaReal{d.a, d.b} {
		fator := int64(i + 1)
		naConta[c.id] = d.lancar(t, c.id, c.corrente, transaction.KindExpense, 100_00*fator, c.aportes)
		d.lancar(t, c.id, c.cartao, transaction.KindExpense, 7_00, c.aportes)
		d.lancar(t, c.id, c.cartao, transaction.KindIncome, 5_00, c.aportes)
		d.lancar(t, c.id, c.cartaoVelho, transaction.KindExpense, 3_00, c.aportes)
	}

	for i, c := range []casaReal{d.a, d.b} {
		view, err := d.svc.Overview(t.Context(), ator(c.id), investment.OverviewInput{Month: "2026-09"})
		require.NoError(t, err)

		esperado := investment.TotalsView{ContributionsCents: 100_00 * int64(i+1), ContributionCount: 1}
		assert.Equal(t, esperado, view.Monthly, "só o aporte da conta, só o desta casa")
		assert.Equal(t, esperado, view.YearToDate)
		require.Len(t, view.Items, 1)
		assert.Equal(t, naConta[c.id], view.Items[0].ID)
		assert.Equal(t, c.corrente, view.Items[0].AccountID)
		ultimo := view.Series[len(view.Series)-1]
		assert.Equal(t, esperado.ContributionsCents, ultimo.ContributionsCents)
		assert.Zero(t, ultimo.RedemptionsCents, "o resgate era do cartão")
	}
}

// O reprocessamento por palavra-chave não mostra nem altera linha de cartão,
// nem com a sobrescrita ligada, e não alcança a outra casa.
func TestDetectNaoAlcancaCartaoNemOutraCasa(t *testing.T) {
	t.Parallel()
	d := montarBancoReal(t)
	ctx := t.Context()

	vazia := d.lancar(t, d.a.id, d.a.corrente, transaction.KindExpense, 10_00, "")
	comCategoria := d.lancar(t, d.a.id, d.a.corrente, transaction.KindExpense, 20_00, d.a.mercado)

	type intocavel struct{ casa, id, categoria string }
	var intocaveis []intocavel
	for _, l := range []struct {
		c     casaReal
		conta string
	}{
		{d.a, d.a.cartao}, {d.a, d.a.cartaoVelho}, {d.b, d.b.corrente}, {d.b, d.b.cartao},
	} {
		for _, cat := range []string{"", l.c.mercado} {
			intocaveis = append(intocaveis, intocavel{l.c.id,
				d.lancar(t, l.c.id, l.conta, transaction.KindExpense, 30_00, cat), cat})
		}
	}

	previa, err := d.svc.Detect(ctx, ator(d.a.id), investment.DetectInput{Month: "2026-09", DryRun: true})
	require.NoError(t, err)
	require.Len(t, previa.Items, 1)
	assert.Equal(t, vazia, previa.Items[0].ID)
	require.Len(t, previa.AlreadyCategorizedItems, 1)
	assert.Equal(t, comCategoria, previa.AlreadyCategorizedItems[0].ID)
	assert.Empty(t, previa.UnmatchedItems)

	feito, err := d.svc.Detect(ctx, ator(d.a.id), investment.DetectInput{Month: "2026-09", OverwriteCategorized: true})
	require.NoError(t, err)
	assert.EqualValues(t, 2, feito.Marked)

	for _, id := range []string{vazia, comCategoria} {
		tx, err := d.razao.ByID(ctx, d.a.id, id)
		require.NoError(t, err)
		require.NotNil(t, tx.CategoryID)
		assert.Equal(t, d.a.aportes, *tx.CategoryID)
	}
	for _, l := range intocaveis {
		tx, err := d.razao.ByID(ctx, l.casa, l.id)
		require.NoError(t, err)
		atual := ""
		if tx.CategoryID != nil {
			atual = *tx.CategoryID
		}
		assert.Equal(t, l.categoria, atual, "linha de cartão ou de outra casa não muda de categoria")
	}
}
