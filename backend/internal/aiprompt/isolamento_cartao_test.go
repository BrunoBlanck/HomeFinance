package aiprompt_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/brunorblanck/homefinance/backend/internal/account"
	"github.com/brunorblanck/homefinance/backend/internal/aiprompt"
	"github.com/brunorblanck/homefinance/backend/internal/category"
	"github.com/brunorblanck/homefinance/backend/internal/civil"
	"github.com/brunorblanck/homefinance/backend/internal/platform/logging"
	"github.com/brunorblanck/homefinance/backend/internal/platform/storage"
	"github.com/brunorblanck/homefinance/backend/internal/platform/storage/gormstore"
	"github.com/brunorblanck/homefinance/backend/internal/textnorm"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Metade do isolamento do cartão mora no SQL (as linhas) e metade no serviço
// (as contas). Este teste junta as duas contra SQLite e os repositórios reais:
// é ele que sustenta a frase da tela /ia de que as compras do cartão não vão no
// prompt (spec 0011 §12, item 7).
func TestCartaoNaoVaiNoPromptComRepositoriosReais(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db, err := storage.Open(ctx, storage.Options{
		Driver: storage.DriverSQLite, DSN: filepath.Join(t.TempDir(), "aiprompt-test.db"),
		MaxOpenConns: 1, MaxIdleConns: 1,
	}, logging.Discard())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, storage.Migrate(ctx, db, nil, gormstore.Models()...))

	contas := gormstore.NewAccountRepository(db)
	categorias := gormstore.NewCategoryRepository(db)
	razao := gormstore.NewTransactionRepository(db)

	seq := 0
	id := func() string { seq++; return fmt.Sprintf("00000000-0000-7000-8000-%012d", seq) }
	casaA, casaB := id(), id()

	conta := func(casa, nome, kind string, arquivada bool, palavra string) string {
		c := &account.Account{
			ID: id(), HouseholdID: casa, Name: nome, NameNorm: textnorm.Normalize(nome), Kind: kind,
			Institution: account.InstitutionOther, OpeningDate: civil.MustNew(2026, 1, 1),
			CreatedAt: geradoEm, UpdatedAt: geradoEm,
		}
		if arquivada {
			c.ArchivedAt = &arquivadaEm
		}
		require.NoError(t, contas.Create(ctx, c))
		require.NoError(t, contas.ReplaceKeywords(ctx, casa, c.ID, []account.Keyword{{
			ID: id(), HouseholdID: casa, AccountID: c.ID, Keyword: palavra, Norm: palavra,
			CreatedAt: geradoEm,
		}}))
		return c.ID
	}
	lancar := func(casa, contaID, kind, desc string, cents int64, grupo, categoria *string) {
		seq++
		require.NoError(t, razao.CreateBatch(ctx, casa, []transaction.Transaction{{
			ID: id(), HouseholdID: casa, Kind: kind, AccountID: contaID, CategoryID: categoria,
			AmountCents: cents, Description: desc, DescriptionNorm: textnorm.Normalize(desc),
			OccurredOn: civil.MustNew(2026, 8, 10), CompetenceMonth: mes2, TransferGroupID: grupo,
			Source: transaction.SourceManual, DedupKey: fmt.Sprintf("%064d", seq), DedupOrdinal: 1,
			CreatedBy: usuario, CreatedAt: geradoEm, UpdatedAt: geradoEm,
		}}))
	}

	corrente := conta(casaA, "Corrente A", account.KindChecking, false, "banco da a")
	cartao := conta(casaA, "Roxinho A", account.KindCreditCard, false, "palavra cartao a")
	cartaoVelho := conta(casaA, "Dourado A", account.KindCreditCard, true, "palavra cartao velho")
	correnteB := conta(casaB, "Corrente B", account.KindChecking, false, "banco da b")
	cartaoB := conta(casaB, "Roxinho B", account.KindCreditCard, false, "palavra cartao b")

	aportes := &category.Category{
		ID: id(), HouseholdID: casaA, Name: "Aportes", NameNorm: "aportes", Kind: category.KindInvestment,
		CreatedAt: geradoEm, UpdatedAt: geradoEm,
	}
	require.NoError(t, categorias.Create(ctx, aportes))

	// A MESMA descrição nos dois lados e nas duas casas: escopo caído vira
	// contagem inflada, e não só uma linha estranha.
	lancar(casaA, corrente, transaction.KindExpense, "Mercado Comum", 10_00, nil, nil)
	lancar(casaA, cartao, transaction.KindExpense, "Mercado Comum", 20_00, nil, nil)
	lancar(casaA, cartaoVelho, transaction.KindExpense, "Mercado Comum", 40_00, nil, nil)
	lancar(casaB, correnteB, transaction.KindExpense, "Mercado Comum", 80_00, nil, nil)
	lancar(casaB, cartaoB, transaction.KindExpense, "Mercado Comum", 160_00, nil, nil)
	// Linhas que só existem no cartão, de todo tipo.
	lancar(casaA, cartao, transaction.KindExpense, "Compra So Do Cartao", 11_11, nil, nil)
	lancar(casaA, cartao, transaction.KindIncome, "Estorno Do Cartao", 22_22, nil, nil)
	lancar(casaA, cartao, transaction.KindExpense, "Aporte No Cartao", 33_33, nil, &aportes.ID)
	lancar(casaA, cartaoVelho, transaction.KindExpense, "Compra Do Arquivado", 44_44, nil, nil)
	// Pagamento de fatura: só a perna da CONTA é movimentação.
	grupo := id()
	lancar(casaA, corrente, transaction.KindTransferOut, "Pagto Fatura Saida", 55_55, &grupo, nil)
	lancar(casaA, cartao, transaction.KindTransferIn, "Pagto Recebido No Cartao", 55_55, &grupo, nil)
	lancar(casaB, correnteB, transaction.KindExpense, "Compra Da Casa B", 66_66, nil, nil)

	svc := aiprompt.NewService(razao, categorias, contas, logging.Discard())
	view, err := svc.ExportPrompt(ctx, ator(casaA), aiprompt.ExportInput{FromMonth: mes1, ToMonth: mes3})
	require.NoError(t, err)

	for _, agulha := range []string{
		"Roxinho", "Dourado", cartao, cartaoVelho, cartaoB, account.KindCreditCard,
		"palavra cartao", "Compra So Do Cartao", "Estorno Do Cartao", "Aporte No Cartao",
		"Compra Do Arquivado", "Pagto Recebido No Cartao",
		"Corrente B", correnteB, "banco da b", "Compra Da Casa B", casaA, casaB,
	} {
		assert.NotContains(t, view.Prompt, agulha)
	}

	// O outro lado: a movimentação está lá, com os valores dela e só os dela.
	assert.Equal(t, "| Mercado Comum | 1 | R$ 10,00 | despesa | Corrente A | — |",
		linhaDaTabela(t, view.Prompt, "Mercado Comum"))
	assert.Equal(t, "| Pagto Fatura Saida | 1 | R$ 55,55 | transferência | Corrente A | — |",
		linhaDaTabela(t, view.Prompt, "Pagto Fatura Saida"))
	assert.Equal(t, aiprompt.StatsView{Accounts: 1, Categories: 1, Descriptions: 2, Transactions: 2}, view.Stats)
}
