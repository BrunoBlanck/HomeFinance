package dashboard

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"slices"

	"github.com/brunorblanck/homefinance/backend/internal/transaction"
)

// Service monta a faixa de resumo do painel. Só leitura: não há UnitOfWork
// nem auditoria (ADR-031a).
type Service struct {
	ledger     Ledger
	categories Categories
	lg         *slog.Logger
}

// NewService monta o serviço. O logger é usado APENAS para o aviso AGREGADO
// de anomalia de dado (fluxo que a consulta não deveria devolver) — um por
// requisição, só com a contagem (docs/SEGURANCA.md §4).
func NewService(ledger Ledger, categories Categories, lg *slog.Logger) *Service {
	if lg == nil {
		lg = slog.Default()
	}
	return &Service{ledger: ledger, categories: categories, lg: lg}
}

// Summary responde GET /api/v1/dashboard: os três números do mês numa chamada
// só (spec 0008, ADR-031), todos da movimentação (spec 0011).
//
// Ordem das guardas — nada vai ao banco com entrada não validada:
//
//  1. casa do TOKEN (vazia é ErrUnauthenticated, defesa em profundidade: o
//     handler já barrou, e uma consulta com household_id vazio devolveria o
//     mês zerado em silêncio ou, pior, dado que não é de ninguém);
//  2. forma do mês, por transaction.ParseMonth — o MESMO validador de
//     GET /transactions e de GET /reports/by-category, para as três telas
//     recusarem exatamente as mesmas strings. Nada é normalizado;
//  3. taxonomia da casa (as categorias que marcam investimento);
//  4. só então a agregação.
//
// O passo 3 vem ANTES da consulta porque é dele que sai o conjunto que entra
// no `IN (?)` — e esse conjunto é SEMPRE da casa do token, que é o que impede
// um id de outra casa de chegar ao WHERE (docs/SEGURANCA.md §2).
func (s *Service) Summary(ctx context.Context, ator Actor, in SummaryInput) (SummaryView, error) {
	householdID := ator.HouseholdID
	if householdID == "" {
		return SummaryView{}, ErrUnauthenticated
	}
	if _, err := transaction.ParseMonth(in.Month); err != nil {
		return SummaryView{}, err
	}

	marcadas, err := s.categoriasMarcadas(ctx, householdID)
	if err != nil {
		return SummaryView{}, err
	}

	// UMA consulta para os três números. Conjunto VAZIO não é erro: a casa que
	// ainda não marca investimento recebe a consulta sem as colunas
	// condicionais, e `IN ()` nunca é emitido (ADR-029f).
	rows, err := s.ledger.SumMonthByFlow(ctx, householdID, in.Month, marcadas)
	if err != nil {
		return SummaryView{}, fmt.Errorf("resumindo o mês do painel: %w", err)
	}

	// O teto é ESTRUTURAL: são três fluxos. Mais linhas do que isso é a
	// consulta em estado que a aplicação não produz — falha FECHADA, com a
	// CONTAGEM no log e nada mais.
	if len(rows) > maxFluxos {
		return SummaryView{}, fmt.Errorf("%w: %d linhas (teto %d)",
			errTooManyRows, len(rows), maxFluxos)
	}

	acumulado, anom, err := dobrar(rows)
	// UM aviso por requisição, depois da dobra — inclusive quando ela falhou,
	// porque a anomalia que a antecedeu é parte do diagnóstico. Avisar por
	// LINHA seria amplificação de log: quem tem o token recarrega a home e
	// multiplica o volume sem custo.
	anom.avisar(s.lg)
	if err != nil {
		return SummaryView{}, err
	}

	// A contagem de estado vazio nasce de `len()` de uma lista com teto de
	// domínio (≤ 200 categorias): a conversão para int64 — que o DTO usa para
	// ter UM só tipo inteiro — não tem como estourar.
	return acumulado.publicar(in.Month, int64(len(marcadas)))
}

// maxFluxos é quantas linhas a agregação por fluxo pode ter: receita, despesa e
// pagamento de fatura.
const maxFluxos = 3

// categoriasMarcadas devolve os ids das categorias da casa que MARCAM um
// lançamento como aporte ou resgate.
//
// Três disciplinas, e nenhuma é decorativa:
//
//   - o predicado é transaction.MarcadaComoInvestimento — IMPORTADO, nunca
//     reescrito (ADR-031f). Uma segunda cópia divergiria da do `summary` de
//     GET /transactions, e aí o mesmo dinheiro sairia da receita de uma tela e
//     continuaria na outra;
//   - includeArchived é TRUE, como em transaction.rotulos, no relatório e no
//     investimento: arquivar uma categoria não desfaz a marcação do passado
//     (PLANOS.md §4.4), e o conjunto que marca os lançamentos tem de ser o
//     MESMO nas três agregações;
//   - a casa é reconferida em Go. O repositório já filtra, e reconferir custa
//     uma comparação por categoria: categoria de outra casa jamais entra num
//     conjunto que vira `IN (...)`.
//
// O conjunto devolvido é o MESMO que vira `investmentCategoryCount` — nunca
// uma segunda definição, que contaria um conjunto e filtraria outro. A ordem é
// determinística (ids ordenados) para o rastro de consultas não depender da
// iteração de um mapa: o resultado não muda com ela, mas teste que passa por
// acaso não é teste.
func (s *Service) categoriasMarcadas(ctx context.Context, householdID string) ([]string, error) {
	cats, err := s.categories.List(ctx, householdID, true)
	if err != nil {
		return nil, fmt.Errorf("carregando categorias da casa: %w", err)
	}
	conjunto := make(map[string]struct{}, len(cats))
	for i := range cats {
		c := cats[i]
		if c.HouseholdID != householdID || c.ID == "" {
			continue
		}
		if transaction.MarcadaComoInvestimento(c.Kind) {
			conjunto[c.ID] = struct{}{}
		}
	}
	return ordenados(conjunto), nil
}

// --- a dobra ---------------------------------------------------------------

// acumulador guarda os números do mês enquanto as linhas agregadas são
// percorridas. Tudo aqui é BRUTO: nenhuma subtração acontece durante a dobra.
type acumulador struct {
	receitaBruta, receitaCnt  int64
	resgates, resgatesCnt     int64
	despesaBruta, despesaCnt  int64
	aportes, aportesCnt       int64
	pagamentos, pagamentosCnt int64
}

// dobrar transforma as linhas por fluxo nos acumuladores do mês.
//
// # A desigualdade é VERIFICADA linha a linha, nunca confiada
//
// `0 ≤ marcado ≤ total`, nos centavos e nas contagens. Ela vale porque
// `amount_cents ≥ 0` é invariante do caminho de ESCRITA (ValidateAmount) e
// porque `COUNT(*)` não é negativo — duas propriedades que ESTE código não
// controla. Violá-la é banco adulterado, e o painel publica `minimum: 0` em
// todos os seus números menos o líquido: falha FECHADA (500 genérico, contagens
// no log, nenhum número inventado). Clampar em silêncio esconderia a corrupção
// E ainda publicaria um número errado (ADR-029 j.1).
//
// # Aporte ou resgate vem do KIND DO LANÇAMENTO, nunca da natureza da categoria
//
// `expense` marcado é APORTE (saiu da conta) e `income` marcado é RESGATE
// (entrou) — que é o que o extrato diz (ADR-029d).
func dobrar(rows []FlowTotals) (acumulador, anomalias, error) {
	var acc acumulador
	var anom anomalias

	for i := range rows {
		row := rows[i]
		if row.TotalCents < 0 || row.Count < 0 ||
			row.MarkedTotalCents < 0 || row.MarkedCount < 0 ||
			row.MarkedTotalCents > row.TotalCents || row.MarkedCount > row.Count {
			// Nem centavos nem contagem da linha no erro: só a POSIÇÃO. O
			// valor é dado da casa, e este erro termina no log do 500.
			return acumulador{}, anom, fmt.Errorf("%w: linha %d de %d",
				errTotalsOutOfRange, i+1, len(rows))
		}

		var ok bool
		switch row.Flow {
		case transaction.KindIncome:
			ok = acumular(&acc.receitaBruta, row.TotalCents) &&
				acumular(&acc.receitaCnt, row.Count) &&
				acumular(&acc.resgates, row.MarkedTotalCents) &&
				acumular(&acc.resgatesCnt, row.MarkedCount)

		case transaction.KindExpense:
			ok = acumular(&acc.despesaBruta, row.TotalCents) &&
				acumular(&acc.despesaCnt, row.Count) &&
				acumular(&acc.aportes, row.MarkedTotalCents) &&
				acumular(&acc.aportesCnt, row.MarkedCount)

		case transaction.FlowCardPayment:
			// Entra inteiro na despesa, e a parte marcada é ignorada de
			// propósito: pagamento não tem categoria, então não é aporte. O
			// relatório decide igual — olha o fluxo antes da categoria.
			ok = acumular(&acc.pagamentos, row.TotalCents) &&
				acumular(&acc.pagamentosCnt, row.Count)

		default:
			// Não pode acontecer: a consulta só lê receita, despesa e
			// pagamento de fatura, e é isso que torna ESTRUTURAL o corte das
			// demais transferências (ADR-016). Se acontecesse, ficar de fora
			// de todo número é o comportamento seguro. Entra no aviso
			// agregado, só como contagem.
			anom.fluxoInesperado++
			ok = true
		}
		if !ok {
			return acumulador{}, anom, fmt.Errorf("%w: soma estourou na linha %d de %d",
				errTotalsOutOfRange, i+1, len(rows))
		}
	}
	return acc, anom, nil
}

// publicar fecha os oito campos da resposta.
//
// # As quatro subtrações de `total − marcado`
//
// São seguras porque a desigualdade `0 ≤ marcado ≤ total` foi VERIFICADA linha
// a linha e a soma preserva a ordem (Σ marcado ≤ Σ total, já que nenhuma das
// duas somas estourou — somaSegura garante isso). Mesmo assim elas passam por
// diferencaConferida: a propriedade está provada acima, e conferi-la custa uma
// comparação. No dia em que alguém mexer na dobra, quem avisa é o 500 — não um
// número negativo publicado contra um `minimum: 0`.
//
// # A subtração do LÍQUIDO é a única exceção, e é deliberada
//
// `aportes − resgates` é a ÚNICA subtração do painel que pode dar NEGATIVO, e
// isso é o PONTO da feature (ADR-031c): o mês em que se resgatou mais do que se
// aportou tem líquido negativo, e essa é a resposta certa, não um erro.
//
// Ela é sempre representável: com `a ≥ 0` e `b ≥ 0`, `a − b ∈ [−b, a] ⊂ int64`
// — não há estouro possível em nenhum dos dois sentidos, e por isso ela não
// precisa de guarda nenhuma. ⚠️ NÃO a "conserte" com somaSegura nem com
// diferencaConferida: as duas recusam resultado negativo, e recusar o negativo
// aqui quebraria exatamente o número que a feature existe para mostrar.
func (a acumulador) publicar(month string, categoriasMarcadas int64) (SummaryView, error) {
	receita, ok := diferencaConferida(a.receitaBruta, a.resgates)
	if !ok {
		return SummaryView{}, fmt.Errorf("%w: receita menos resgates", errTotalsOutOfRange)
	}
	receitaCnt, ok := diferencaConferida(a.receitaCnt, a.resgatesCnt)
	if !ok {
		return SummaryView{}, fmt.Errorf("%w: contagem de receita menos resgates", errTotalsOutOfRange)
	}
	despesa, ok := diferencaConferida(a.despesaBruta, a.aportes)
	if !ok {
		return SummaryView{}, fmt.Errorf("%w: despesa menos aportes", errTotalsOutOfRange)
	}
	despesaCnt, ok := diferencaConferida(a.despesaCnt, a.aportesCnt)
	if !ok {
		return SummaryView{}, fmt.Errorf("%w: contagem de despesa menos aportes", errTotalsOutOfRange)
	}
	// O pagamento de fatura é despesa da movimentação (spec 0011).
	if !acumular(&despesa, a.pagamentos) || !acumular(&despesaCnt, a.pagamentosCnt) {
		return SummaryView{}, fmt.Errorf("%w: despesa mais pagamentos de fatura", errTotalsOutOfRange)
	}
	// SOMA, e não diferença: investmentCount é quantos lançamentos formaram o
	// líquido — um aporte e um resgate são DOIS lançamentos, mesmo quando se
	// anulam em centavos.
	investimentoCnt, ok := somaSegura(a.aportesCnt, a.resgatesCnt)
	if !ok {
		return SummaryView{}, fmt.Errorf("%w: contagem de investimentos", errTotalsOutOfRange)
	}

	return SummaryView{
		Month:                   month,
		IncomeCents:             receita,
		IncomeCount:             receitaCnt,
		ExpenseCents:            despesa,
		ExpenseCount:            despesaCnt,
		InvestmentNetCents:      a.aportes - a.resgates,
		InvestmentCount:         investimentoCnt,
		InvestmentCategoryCount: categoriasMarcadas,
	}, nil
}

// --- aritmética ------------------------------------------------------------

// acumular soma a parcela no destino e diz se coube. Existe para que TODA soma
// da dobra passe por somaSegura sem transformar o laço em trinta linhas de
// `if`: a disciplina é a mesma, a repetição é que não.
func acumular(destino *int64, parcela int64) bool {
	soma, ok := somaSegura(*destino, parcela)
	if !ok {
		return false
	}
	*destino = soma
	return true
}

// somaSegura soma dois valores NÃO NEGATIVOS e informa se coube em int64.
//
// Cópia deliberada de report.somaSegura e de investment.somaSegura (achado B3
// da revisão de segurança daquela entrega), e NÃO um import: os três pacotes
// são leitores independentes, e exportar um helper de doze linhas só para isso
// criaria uma dependência entre pacotes que não se conhecem — pior do que a
// duplicação, que vem acompanhada do mesmo teste, caso por caso.
//
// A não negatividade é VERIFICADA, não confiada: com `a < 0`, a conta
// `math.MaxInt64-a` transbordaria e a função passaria a responder "não coube"
// para quase todo `b` — errada, ainda que fechada. Nem centavos (ValidateAmount
// recusa negativo) nem `COUNT(*)` podem ser negativos aqui; se um deles for, é
// banco em estado que a aplicação não produz, e o painel prefere 500 a publicar
// um total inventado.
func somaSegura(a, b int64) (int64, bool) {
	if a < 0 || b < 0 {
		return 0, false
	}
	if b > math.MaxInt64-a {
		return 0, false
	}
	return a + b, true
}

// diferencaConferida devolve `total − parte` depois de CONFERIR
// `0 ≤ parte ≤ total`. É a forma das quatro subtrações que o contrato publica
// com `minimum: 0`.
//
// ⚠️ Não serve para investmentNetCents: lá o negativo é a resposta certa.
func diferencaConferida(total, parte int64) (int64, bool) {
	if total < 0 || parte < 0 || parte > total {
		return 0, false
	}
	return total - parte, true
}

// ordenados devolve as chaves do conjunto em ordem estável. Ordem
// determinística porque o conjunto vira `IN (...)`: o resultado não depende
// dela, mas o rastro de consultas sim.
func ordenados(conjunto map[string]struct{}) []string {
	if len(conjunto) == 0 {
		return nil
	}
	out := make([]string, 0, len(conjunto))
	for id := range conjunto {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// --- anomalias de dado -----------------------------------------------------

// anomalias acumula, durante a dobra, o que a consulta não deveria devolver.
// Guarda só CONTAGEM — nunca centavos nem a consulta.
type anomalias struct {
	// fluxoInesperado: a agregação devolveu um fluxo fora de receita, despesa e
	// pagamento de fatura. A linha não entra em número nenhum.
	fluxoInesperado int64
}

// avisar emite, no máximo, UM registro por requisição — a alternativa (um por
// linha) é amplificação de log a custo zero para quem tem o token.
func (an anomalias) avisar(lg *slog.Logger) {
	if an.fluxoInesperado == 0 {
		return
	}
	lg.Warn("resumo do painel encontrou linhas de fluxo inesperado",
		slog.Int64("fluxo_inesperado", an.fluxoInesperado))
}
