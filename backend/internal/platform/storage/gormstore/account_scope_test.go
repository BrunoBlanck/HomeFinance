package gormstore_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/brunorblanck/homefinance/backend/internal/account"
	"github.com/brunorblanck/homefinance/backend/internal/category"
	"github.com/brunorblanck/homefinance/backend/internal/civil"
	"github.com/brunorblanck/homefinance/backend/internal/dashboard"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Movimentação e cartão contra banco real (spec 0011). As asserções são por
// CONJUNTO de ids, e não por contagem: uma linha a mais no lugar de uma linha
// a menos passaria numa contagem.

const mesDosLados = "2026-09"

// casaComCartao é uma casa com todas as combinações que o recorte separa. Os
// nomes dizem o que a linha é; tudo está em 2026-09, salvo a perna do cartão
// do pagamento, que cai na competência da fatura seguinte.
type casaComCartao struct {
	id string

	corrente, poupanca, cartao, segundoCartao, cartaoArquivado string
	marcadas                                                   []string

	// Movimentação.
	despesa, despesaSemCategoria, aporte, receita string
	entrePropriasSai, entrePropriasEntra          string // corrente → poupança
	pagamento, pagamentoDoArquivado               string // conta → cartão
	saqueEntra                                    string // cartão → conta
	saidaDePernaApagada                           string // a perna do cartão foi excluída

	// Cartão.
	compra, compraSemCategoria, compraNoArquivado, estorno string
	pagamentoRecebidoNoArquivado                           string
	pagamentoRecebidoEmOutubro                             string
	saqueSai                                               string
	entreCartoesSai, entreCartoesEntra                     string

	grupoEntreProprias string
}

func (s *store) montarCasaComCartao(t *testing.T, casa string) casaComCartao {
	t.Helper()
	ctx := t.Context()
	dia := civil.MustNew(2026, 9, 10)

	c := casaComCartao{
		id:              casa,
		corrente:        s.makeAccountKind(t, ctx, casa, "Corrente", account.KindChecking, false).ID,
		poupanca:        s.makeAccountKind(t, ctx, casa, "Poupanca", account.KindSavings, false).ID,
		cartao:          s.makeAccountKind(t, ctx, casa, "Cartao", account.KindCreditCard, false).ID,
		segundoCartao:   s.makeAccountKind(t, ctx, casa, "Cartao Dois", account.KindCreditCard, false).ID,
		cartaoArquivado: s.makeAccountKind(t, ctx, casa, "Cartao Velho", account.KindCreditCard, true).ID,
	}
	mercado := s.makeCategory(t, ctx, casa, "Mercado", category.KindExpense, nil).ID
	cdb := s.makeCategory(t, ctx, casa, "CDB", category.KindInvestment, nil).ID
	c.marcadas = []string{cdb}

	tx := func(conta, kind string, cents int64, cat, grupo *string, mes string) string {
		return s.makeTransaction(t, ctx, casa, conta, txSpec{
			Kind: kind, AmountCents: cents, OccurredOn: dia, CategoryID: cat,
			TransferGroupID: grupo, CompetenceMonth: mes,
		}).ID
	}
	par := func(de, para string, cents int64, mesDaEntrada string) (sai, entra, grupo string) {
		grupo = s.nextID("grp")
		return tx(de, transaction.KindTransferOut, cents, nil, &grupo, mesDosLados),
			tx(para, transaction.KindTransferIn, cents, nil, &grupo, mesDaEntrada), grupo
	}

	c.despesa = tx(c.corrente, transaction.KindExpense, 100_00, &mercado, nil, mesDosLados)
	c.despesaSemCategoria = tx(c.corrente, transaction.KindExpense, 10_00, nil, nil, mesDosLados)
	c.aporte = tx(c.corrente, transaction.KindExpense, 500_00, &cdb, nil, mesDosLados)
	c.receita = tx(c.corrente, transaction.KindIncome, 1_000_00, nil, nil, mesDosLados)

	c.compra = tx(c.cartao, transaction.KindExpense, 200_00, &mercado, nil, mesDosLados)
	c.compraSemCategoria = tx(c.cartao, transaction.KindExpense, 33_00, nil, nil, mesDosLados)
	c.compraNoArquivado = tx(c.cartaoArquivado, transaction.KindExpense, 7_00, &mercado, nil, mesDosLados)
	c.estorno = tx(c.cartao, transaction.KindIncome, 15_00, nil, nil, mesDosLados)

	c.entrePropriasSai, c.entrePropriasEntra, c.grupoEntreProprias = par(c.corrente, c.poupanca, 50_00, mesDosLados)
	c.pagamento, c.pagamentoRecebidoEmOutubro, _ = par(c.corrente, c.cartao, 300_00, "2026-10")
	c.pagamentoDoArquivado, c.pagamentoRecebidoNoArquivado, _ = par(c.poupanca, c.cartaoArquivado, 70_00, mesDosLados)
	c.saqueSai, c.saqueEntra, _ = par(c.cartao, c.corrente, 40_00, mesDosLados)
	c.entreCartoesSai, c.entreCartoesEntra, _ = par(c.cartao, c.segundoCartao, 25_00, mesDosLados)

	saida, apagada, _ := par(c.corrente, c.cartao, 5_00, mesDosLados)
	require.NoError(t, s.transactions.SoftDelete(ctx, casa, apagada, now()))
	c.saidaDePernaApagada = saida
	return c
}

func (c casaComCartao) movimentacao() []string {
	return []string{
		c.despesa, c.despesaSemCategoria, c.aporte, c.receita, c.entrePropriasSai, c.entrePropriasEntra,
		c.pagamento, c.pagamentoDoArquivado, c.saqueEntra, c.saidaDePernaApagada,
	}
}

func (c casaComCartao) doCartao() []string {
	return []string{
		c.compra, c.compraSemCategoria, c.compraNoArquivado, c.estorno,
		c.pagamentoRecebidoNoArquivado, c.saqueSai, c.entreCartoesSai, c.entreCartoesEntra,
	}
}

func (s *store) duasCasasComCartao(t *testing.T) []casaComCartao {
	t.Helper()
	minha, alheia := s.duasCasas(t, t.Context())
	return []casaComCartao{s.montarCasaComCartao(t, minha.ID), s.montarCasaComCartao(t, alheia.ID)}
}

// As duas casas são idênticas: qualquer consulta que perdesse o household_id
// traria ids da vizinha.
func TestListSeparaOsDoisLadosEmCadaGrupoDeTipo(t *testing.T) {
	t.Parallel()

	eachBackend(t, func(t *testing.T, s *store) {
		ctx := t.Context()
		for _, c := range s.duasCasasComCartao(t) {
			listar := func(f transaction.ListFilter) []transaction.Transaction {
				f.CompetenceMonth, f.InvestmentCategoryIDs = mesDosLados, c.marcadas
				rows, err := s.transactions.List(ctx, c.id, f)
				require.NoError(t, err)
				return rows
			}

			ledger := map[string][]string{
				"": c.movimentacao(),
				transaction.KindGroupExpense: {
					c.despesa, c.despesaSemCategoria, c.pagamento, c.pagamentoDoArquivado,
				},
				transaction.KindGroupCardPayment: {c.pagamento, c.pagamentoDoArquivado},
				transaction.KindGroupIncome:      {c.receita},
				transaction.KindGroupInvestment:  {c.aporte},
				transaction.KindGroupTransfer: {
					c.entrePropriasSai, c.entrePropriasEntra, c.saqueEntra, c.saidaDePernaApagada,
				},
			}
			for grupo, esperado := range ledger {
				rows := listar(transaction.ListFilter{Scope: transaction.ScopeLedger, KindGroup: grupo})
				assert.ElementsMatch(t, esperado, idsDe(rows), "movimentação, grupo %q", grupo)
				for _, r := range rows {
					ehPagamento := r.ID == c.pagamento || r.ID == c.pagamentoDoArquivado
					assert.Equal(t, ehPagamento, r.CardPayment, "projeção de %s no grupo %q", r.ID, grupo)
				}
			}

			cartao := map[string][]string{
				"":                              c.doCartao(),
				transaction.KindGroupExpense:    {c.compra, c.compraSemCategoria, c.compraNoArquivado},
				transaction.KindGroupIncome:     {c.estorno},
				transaction.KindGroupInvestment: {},
				transaction.KindGroupTransfer: {
					c.pagamentoRecebidoNoArquivado, c.saqueSai, c.entreCartoesSai, c.entreCartoesEntra,
				},
			}
			for grupo, esperado := range cartao {
				rows := listar(transaction.ListFilter{Scope: transaction.ScopeCard, KindGroup: grupo})
				assert.ElementsMatch(t, esperado, idsDe(rows), "cartão, grupo %q", grupo)
				for _, r := range rows {
					assert.False(t, r.CardPayment, "nenhuma linha do cartão é pagamento, nem cartão → cartão")
				}
			}

			assert.ElementsMatch(t, []string{c.despesaSemCategoria, c.receita},
				idsDe(listar(transaction.ListFilter{Scope: transaction.ScopeLedger, Uncategorized: true})),
				"pagamento e transferência não são pendência de categoria")
			assert.ElementsMatch(t, []string{c.compraSemCategoria, c.estorno},
				idsDe(listar(transaction.ListFilter{Scope: transaction.ScopeCard, Uncategorized: true})))

			// Conta do lado errado não vaza o outro lado.
			assert.Empty(t, listar(transaction.ListFilter{Scope: transaction.ScopeLedger, AccountID: c.cartao}))
			assert.Empty(t, listar(transaction.ListFilter{Scope: transaction.ScopeCard, AccountID: c.corrente}))

			// Só o que está sem categoria E no lado certo vai à categorização.
			for lado, esperado := range map[transaction.AccountScope][]string{
				transaction.ScopeLedger: {c.despesaSemCategoria, c.receita},
				transaction.ScopeCard:   {c.compraSemCategoria, c.estorno},
			} {
				rows, err := s.transactions.ListUncategorized(ctx, c.id, mesDosLados, lado, 100)
				require.NoError(t, err)
				ids := make([]string, 0, len(rows))
				for _, r := range rows {
					ids = append(ids, r.ID)
				}
				assert.ElementsMatch(t, esperado, ids, "lado %s", lado)
			}
		}
	})
}

// Lista, resumo, painel e relatório contam a mesma história do mês.
func TestResumoPainelERelatorioConcordamSobreODinheiro(t *testing.T) {
	t.Parallel()

	eachBackend(t, func(t *testing.T, s *store) {
		ctx := t.Context()
		for _, c := range s.duasCasasComCartao(t) {
			resumo, err := s.transactions.Summary(ctx, c.id, transaction.SummaryFilter{
				Scope: transaction.ScopeLedger, CompetenceMonth: mesDosLados, InvestmentCategoryIDs: c.marcadas,
			})
			require.NoError(t, err)

			const pagamentos, despesas = 370_00, 110_00
			assert.EqualValues(t, 1_000_00, resumo.IncomeCents, "o estorno do cartão não é receita")
			assert.EqualValues(t, despesas+pagamentos, resumo.ExpenseCents)
			assert.EqualValues(t, 1_000_00-480_00, resumo.NetCents)
			assert.EqualValues(t, 500_00, resumo.InvestedCents)
			assert.EqualValues(t, len(c.movimentacao()), resumo.Count)
			assert.EqualValues(t, 2, resumo.Uncategorized)

			porKind := map[string]transaction.SummaryKindTotals{}
			var linhas int64
			for _, k := range resumo.ByKind {
				porKind[k.Kind] = k
				linhas += k.Count
			}
			assert.Equal(t, resumo.Count, linhas, "os fluxos particionam a janela")
			assert.EqualValues(t, pagamentos, porKind[transaction.FlowCardPayment].TotalCents)
			assert.EqualValues(t, 2, porKind[transaction.FlowCardPayment].Count)
			assert.EqualValues(t, 2, porKind[transaction.KindTransferOut].Count,
				"a saída entre próprias e a de perna apagada; os pagamentos saíram daqui")

			painel, err := s.transactions.SumMonthByFlow(ctx, c.id, mesDosLados, c.marcadas)
			require.NoError(t, err)
			for fluxo, linha := range porFluxo(t, painel) {
				k := porKind[fluxo]
				assert.Equal(t, dashboard.FlowTotals{
					Flow: fluxo, Count: k.Count, TotalCents: k.TotalCents,
					MarkedCount: k.MarkedCount, MarkedTotalCents: k.MarkedTotalCents,
				}, linha, "painel e resumo discordam em %q", fluxo)
			}
			require.Len(t, painel, 3)

			relatorio, err := s.transactions.SumByCategory(ctx, c.id, mesDosLados, transaction.KindExpense)
			require.NoError(t, err)
			var bruto int64
			for _, r := range relatorio {
				bruto += r.TotalCents
			}
			assert.Equal(t, resumo.ExpenseCents+resumo.InvestedCents, bruto)

			// --- o lado do cartão ------------------------------------------------
			doCartao, err := s.transactions.Summary(ctx, c.id, transaction.SummaryFilter{
				Scope: transaction.ScopeCard, CompetenceMonth: mesDosLados, InvestmentCategoryIDs: c.marcadas,
			})
			require.NoError(t, err)
			assert.EqualValues(t, 240_00, doCartao.ExpenseCents)
			assert.EqualValues(t, 15_00, doCartao.IncomeCents)
			assert.EqualValues(t, len(c.doCartao()), doCartao.Count)
			assert.EqualValues(t, 2, doCartao.Uncategorized)
			for _, k := range doCartao.ByKind {
				assert.NotEqual(t, transaction.FlowCardPayment, k.Kind)
			}
		}
	})
}

// Um grupo que toque um cartão, em qualquer sentido, não é transferência entre
// contas.
func TestTransferenciasNaoMostramGrupoQueTocaCartao(t *testing.T) {
	t.Parallel()

	eachBackend(t, func(t *testing.T, s *store) {
		ctx := t.Context()
		for _, c := range s.duasCasasComCartao(t) {
			todas, err := s.transactions.ListTransferLegs(ctx, c.id, transaction.TransferFilter{CompetenceMonth: mesDosLados})
			require.NoError(t, err)
			assert.ElementsMatch(t, []string{c.entrePropriasSai, c.saidaDePernaApagada}, idsDe(todas))

			daConta, err := s.transactions.ListTransferLegs(ctx, c.id, transaction.TransferFilter{
				CompetenceMonth: mesDosLados, AccountID: c.poupanca,
			})
			require.NoError(t, err)
			assert.Equal(t, []string{c.entrePropriasEntra}, idsDe(daConta), "sem o pagamento feito pela poupança")

			doCartao, err := s.transactions.ListTransferLegs(ctx, c.id, transaction.TransferFilter{
				CompetenceMonth: mesDosLados, AccountID: c.cartao,
			})
			require.NoError(t, err)
			assert.Empty(t, doCartao)

			pernas, err := s.transactions.TransferLegsOfMonth(ctx, c.id, mesDosLados, 100)
			require.NoError(t, err)
			require.Len(t, pernas, 3)
			for _, p := range pernas {
				assert.Contains(t, []string{c.corrente, c.poupanca}, p.AccountID)
			}
		}
	})
}

// GET por id serve aos dois lados, e a projeção confere a conta da própria
// linha: cartão → cartão tem entrada em cartão, mas não é pagamento.
func TestByIDServeOsDoisLadosEProjetaOPagamento(t *testing.T) {
	t.Parallel()

	eachBackend(t, func(t *testing.T, s *store) {
		ctx := t.Context()
		casas := s.duasCasasComCartao(t)
		c, outra := casas[0], casas[1]
		for _, id := range slices.Concat(c.movimentacao(), c.doCartao(), []string{c.pagamentoRecebidoEmOutubro}) {
			tx, err := s.transactions.ByID(ctx, c.id, id)
			require.NoError(t, err)
			assert.Equal(t, id, tx.ID)
			assert.Equal(t, id == c.pagamento || id == c.pagamentoDoArquivado, tx.CardPayment)

			_, err = s.transactions.ByID(ctx, outra.id, id)
			require.ErrorIs(t, err, transaction.ErrNotFound)
		}
	})
}

// BOLA na SUBCONSULTA: uma perna de cartão da casa B com o id de grupo da casa
// A não pode transformar a transferência de A em pagamento, nem tirá-la da
// tela de transferências.
func TestPernaDeOutraCasaNaoFazPagamentoNesta(t *testing.T) {
	t.Parallel()

	eachBackend(t, func(t *testing.T, s *store) {
		ctx := t.Context()
		casas := s.duasCasasComCartao(t)
		a, b := casas[0], casas[1]
		// Escrita DIRETA: a API nunca produziria grupo repetido entre casas.
		//
		// São dois casos, um para cada filtro de casa da subconsulta. Com a
		// perna de B no cartão DE B, `accounts.household_id` já a recusa; no
		// cartão DE A, só `perna.household_id` a recusa.
		for _, caso := range []struct{ nome, cartao string }{
			{"perna de B no cartão de A", a.cartao},
			{"perna de B no cartão de B", b.cartaoArquivado},
		} {
			nome, cartao := caso.nome, caso.cartao
			res := s.db.Gorm().WithContext(ctx).Table("transactions").
				Where("id = ? AND household_id = ?", b.pagamentoRecebidoNoArquivado, b.id).
				Updates(map[string]any{"transfer_group_id": a.grupoEntreProprias, "account_id": cartao})
			require.NoError(t, res.Error, nome)
			require.EqualValues(t, 1, res.RowsAffected, nome)

			rows, err := s.transactions.List(ctx, a.id, transaction.ListFilter{
				Scope: transaction.ScopeLedger, CompetenceMonth: mesDosLados, KindGroup: transaction.KindGroupCardPayment,
			})
			require.NoError(t, err, nome)
			assert.ElementsMatch(t, []string{a.pagamento, a.pagamentoDoArquivado}, idsDe(rows), nome)

			legs, err := s.transactions.ListTransferLegs(ctx, a.id, transaction.TransferFilter{CompetenceMonth: mesDosLados})
			require.NoError(t, err, nome)
			assert.Contains(t, idsDe(legs), a.entrePropriasSai, nome)

			tx, err := s.transactions.ByID(ctx, a.id, a.entrePropriasSai)
			require.NoError(t, err, nome)
			assert.False(t, tx.CardPayment, nome)
		}

		// E a mesma perna, dentro de um cartão que virou "da casa A" só na
		// coluna de conta: o tipo é lido entre as contas da própria casa.
		require.NoError(t, s.db.Gorm().WithContext(ctx).Table("transactions").
			Where("id = ?", a.entrePropriasEntra).Update("account_id", b.cartao).Error)
		tx, err := s.transactions.ByID(ctx, a.id, a.entrePropriasSai)
		require.NoError(t, err)
		assert.False(t, tx.CardPayment)
	})
}

// Escopo vazio ou desconhecido é ERRO, antes de qualquer SQL — nunca "os dois
// lados".
func TestLeituraSemEscopoEErroSemTocarOBanco(t *testing.T) {
	t.Parallel()

	eachBackend(t, func(t *testing.T, s *store) {
		ctx := t.Context()
		minha, _ := s.duasCasas(t, ctx)
		spy := s.espiarSQL(t)
		spy.ligar()

		for _, lado := range []transaction.AccountScope{"", "both"} {
			_, err := s.transactions.List(ctx, minha.ID, transaction.ListFilter{Scope: lado, CompetenceMonth: mesDosLados})
			require.ErrorIs(t, err, transaction.ErrMissingAccountScope)
			_, err = s.transactions.Summary(ctx, minha.ID, transaction.SummaryFilter{Scope: lado, CompetenceMonth: mesDosLados})
			require.ErrorIs(t, err, transaction.ErrMissingAccountScope)
			_, err = s.transactions.ListUncategorized(ctx, minha.ID, mesDosLados, lado, 10)
			require.ErrorIs(t, err, transaction.ErrMissingAccountScope)
		}

		// `card_payment` não existe no lado do cartão.
		_, err := s.transactions.List(ctx, minha.ID, transaction.ListFilter{
			Scope: transaction.ScopeCard, KindGroup: transaction.KindGroupCardPayment,
		})
		require.ErrorIs(t, err, transaction.ErrUnknownKindGroup)
		_, err = s.transactions.Summary(ctx, minha.ID, transaction.SummaryFilter{
			Scope: transaction.ScopeCard, KindGroup: transaction.KindGroupCardPayment,
		})
		require.ErrorIs(t, err, transaction.ErrUnknownKindGroup)
		assert.Empty(t, spy.comandosEmitidos())
	})
}

// Paginação com linhas dos dois lados intercaladas NA MESMA DATA: página cheia
// (o lado é cortado no SQL, antes do LIMIT) e cursor sem repetir nem pular.
func TestPaginacaoComOsDoisLadosNaMesmaData(t *testing.T) {
	t.Parallel()

	eachBackend(t, func(t *testing.T, s *store) {
		ctx := t.Context()
		minha, _ := s.duasCasas(t, ctx)
		conta := s.makeAccount(t, ctx, minha.ID, "Conta").ID
		poupanca := s.makeAccount(t, ctx, minha.ID, "Poupanca").ID
		cartao := s.makeAccountKind(t, ctx, minha.ID, "Cartao", account.KindCreditCard, false).ID
		dia := civil.MustNew(2026, 9, 10)

		var ledger, card, transferencias []string
		for range 7 {
			card = append(card, s.makeTransaction(t, ctx, minha.ID, cartao, txSpec{OccurredOn: dia}).ID)
			ledger = append(ledger, s.makeTransaction(t, ctx, minha.ID, conta, txSpec{OccurredOn: dia}).ID)
			_, sai, entra := s.par(t, minha.ID, conta, cartao, 10_00, dia)
			ledger, card = append(ledger, sai.ID), append(card, entra.ID)
			_, sai, entra = s.par(t, minha.ID, conta, poupanca, 10_00, dia)
			ledger = append(ledger, sai.ID, entra.ID)
			transferencias = append(transferencias, sai.ID)
		}

		const pagina = 3
		paginar := func(t *testing.T, buscar func(*transaction.Cursor) []transaction.Transaction, esperado []string) {
			t.Helper()
			ordenado := slices.Sorted(slices.Values(esperado))
			slices.Reverse(ordenado) // mesma data: a ordem é id DESC

			var vistos []string
			var cursor *transaction.Cursor
			for {
				rows := buscar(cursor)
				if len(rows) == 0 {
					break
				}
				vistos = append(vistos, idsDe(rows)...)
				if len(vistos) < len(esperado) {
					require.Len(t, rows, pagina, "página incompleta no meio da lista")
				}
				ultima := rows[len(rows)-1]
				cursor = &transaction.Cursor{OccurredOn: ultima.OccurredOn, ID: ultima.ID}
			}
			assert.Equal(t, ordenado, vistos)
		}

		for lado, esperado := range map[transaction.AccountScope][]string{
			transaction.ScopeLedger: ledger, transaction.ScopeCard: card,
		} {
			paginar(t, func(c *transaction.Cursor) []transaction.Transaction {
				rows, err := s.transactions.List(ctx, minha.ID, transaction.ListFilter{
					Scope: lado, CompetenceMonth: mesDosLados, Cursor: c, Limit: pagina,
				})
				require.NoError(t, err)
				return rows
			}, esperado)
		}
		paginar(t, func(c *transaction.Cursor) []transaction.Transaction {
			rows, err := s.transactions.ListTransferLegs(ctx, minha.ID, transaction.TransferFilter{
				CompetenceMonth: mesDosLados, Cursor: c, Limit: pagina,
			})
			require.NoError(t, err)
			return rows
		}, transferencias)
	})
}

// Compra de cartão nunca vira `transfer_out`, nem quando foi lançada à mão e
// não tem `statement_id`: ela não é candidata, não é espelho, e o UPDATE a
// recusa mesmo que alguém a peça. O pagamento recebido continua convertível.
func TestDeteccaoNuncaConverteCompraDeCartao(t *testing.T) {
	t.Parallel()

	eachBackend(t, func(t *testing.T, s *store) {
		ctx := t.Context()
		minha, _ := s.duasCasas(t, ctx)
		conta := s.makeAccount(t, ctx, minha.ID, "Conta").ID
		cartao := s.makeAccountKind(t, ctx, minha.ID, "Cartao", account.KindCreditCard, false).ID
		arquivado := s.makeAccountKind(t, ctx, minha.ID, "Cartao Velho", account.KindCreditCard, true).ID
		dia := civil.MustNew(2026, 9, 10)
		tx := func(conta, kind string) string {
			return s.makeTransaction(t, ctx, minha.ID, conta, txSpec{Kind: kind, AmountCents: 300_00, OccurredOn: dia}).ID
		}
		saida, entrada := tx(conta, transaction.KindExpense), tx(conta, transaction.KindIncome)
		recebido := tx(cartao, transaction.KindIncome)
		compra, compraArquivada := tx(cartao, transaction.KindExpense), tx(arquivado, transaction.KindExpense)

		convertiveis := []string{saida, entrada, recebido}
		candidatas, err := s.transactions.ListTransferCandidates(ctx, minha.ID, mesDosLados, 100)
		require.NoError(t, err)
		ids := make([]string, 0, len(candidatas))
		for _, l := range candidatas {
			ids = append(ids, l.ID)
		}
		assert.ElementsMatch(t, convertiveis, ids)

		janela, err := s.transactions.IncomeExpenseInWindow(ctx, minha.ID, dia, dia, 100)
		require.NoError(t, err)
		ids = ids[:0]
		for _, l := range janela {
			ids = append(ids, l.ID)
		}
		assert.ElementsMatch(t, convertiveis, ids)

		for id, contaDaCompra := range map[string]string{compra: cartao, compraArquivada: arquivado} {
			err := s.uow.Do(ctx, func(ctx context.Context) error {
				return s.transactions.ConvertToTransferPair(ctx, minha.ID, transaction.TransferPairConversion{
					OutID: id, OutAccountID: contaDaCompra, InID: entrada, InAccountID: conta,
					TransferGroupID: s.nextID("grp"), UpdatedAt: now(),
				})
			})
			require.ErrorIs(t, err, transaction.ErrTransferConversionConflict)
			for alvo, kind := range map[string]string{id: transaction.KindExpense, entrada: transaction.KindIncome} {
				linha, err := s.transactions.ByID(ctx, minha.ID, alvo)
				require.NoError(t, err)
				assert.Equal(t, kind, linha.Kind)
				assert.Nil(t, linha.TransferGroupID)
			}
		}

		require.NoError(t, s.transactions.ConvertToTransferPair(ctx, minha.ID, transaction.TransferPairConversion{
			OutID: saida, OutAccountID: conta, InID: recebido, InAccountID: cartao,
			TransferGroupID: s.nextID("grp"), UpdatedAt: now(),
		}))
		linha, err := s.transactions.ByID(ctx, minha.ID, saida)
		require.NoError(t, err)
		assert.True(t, linha.CardPayment, "o par convertido passa a ser pagamento de fatura, sem coluna nova")
	})
}

// As leituras "os dois lados" da §3 continuam vendo os dois: escopá-las
// quebraria deduplicação, pareamento, saldo e total da fatura.
func TestLeiturasDosDoisLadosContinuamVendoOCartao(t *testing.T) {
	t.Parallel()

	eachBackend(t, func(t *testing.T, s *store) {
		ctx := t.Context()
		c := s.duasCasasComCartao(t)[0]
		dia := civil.MustNew(2026, 9, 10)

		saldos, err := s.transactions.SumByAccount(ctx, c.id)
		require.NoError(t, err)
		esperados := map[string]int64{
			c.corrente:        1_000_00 - 100_00 - 10_00 - 500_00 - 50_00 - 300_00 + 40_00 - 5_00,
			c.poupanca:        50_00 - 70_00,
			c.cartao:          -200_00 - 33_00 + 15_00 + 300_00 - 40_00 - 25_00,
			c.segundoCartao:   25_00,
			c.cartaoArquivado: -7_00 + 70_00,
		}
		assert.Equal(t, esperados, saldos)
		ate, err := s.transactions.SumByAccountUntil(ctx, c.id, dia)
		require.NoError(t, err)
		assert.Equal(t, esperados, ate)

		janela, err := s.transactions.WindowForDedup(ctx, c.id, c.cartao, dia, dia)
		require.NoError(t, err)
		assert.Len(t, janela, 7, "as sete do cartão, a excluída inclusive")

		pernas, err := s.transactions.TransferLegsForLinking(ctx, c.id, c.cartao, dia, dia)
		require.NoError(t, err)
		assert.NotEmpty(t, pernas)

		usado, err := s.transactions.ExistsByAccount(ctx, c.id, c.cartaoArquivado)
		require.NoError(t, err)
		assert.True(t, usado)

		pagamento, err := s.transactions.ByID(ctx, c.id, c.pagamento)
		require.NoError(t, err)
		grupo, err := s.transactions.ByTransferGroup(ctx, c.id, *pagamento.TransferGroupID)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{c.pagamento, c.pagamentoRecebidoEmOutubro}, idsDe(grupo))
	})
}

// A história da casa não pode entrar no custo do mês: a perna do cartão é
// buscada pelo grupo da linha, em ix_transactions_group. Só SQLite, que é onde
// há EXPLAIN QUERY PLAN; os outros três dialetos não foram executados.
func TestPagamentoDeFaturaBuscaPeloGrupoDaLinha(t *testing.T) {
	t.Parallel()

	eachBackend(t, func(t *testing.T, s *store) {
		if s.backendIsPG {
			t.Skip("EXPLAIN QUERY PLAN é do SQLite")
		}
		ctx := t.Context()
		c := s.duasCasasComCartao(t)[0]
		spy := s.espiarSQL(t)
		spy.ligar()
		_, err := s.transactions.Summary(ctx, c.id, transaction.SummaryFilter{
			Scope: transaction.ScopeLedger, CompetenceMonth: mesDosLados,
		})
		require.NoError(t, err)
		cmds := spy.comandosEmitidos()
		require.Len(t, cmds, 1)

		args := make([]any, cmds[0].Parametros)
		for i := range args {
			args[i] = "x"
		}
		var plano []struct{ Detail string }
		require.NoError(t, s.db.Gorm().WithContext(ctx).Raw("EXPLAIN QUERY PLAN "+cmds[0].SQL, args...).Scan(&plano).Error)
		texto := fmt.Sprint(plano)
		assert.Contains(t, texto, "ix_transactions_group (household_id=? AND transfer_group_id=?)")
		assert.Contains(t, texto, "ix_transactions_competence")
	})
}
