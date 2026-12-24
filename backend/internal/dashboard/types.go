// Package dashboard responde a primeira pergunta de quem abre o app — "como
// foi este mês?" — numa faixa de três números: investido (líquido), receita e
// despesa. Leitura pura (spec 0008, ADR-031), só sobre a MOVIMENTAÇÃO (spec
// 0011): compra no cartão não entra em número nenhum; o que pesa é o pagamento
// da fatura.
//
// # Por que um pacote próprio, no molde do internal/report
//
// Como o relatório (ADR-027a) e o investimento (ADR-029), o painel é
// CONSUMIDOR de outros domínios — lançamento e categoria — e não pertence a
// nenhum deles. Pôr as rotas em `transaction` faria aquele serviço, que já
// conhece conta, fatura, deduplicação, transferência e importação, aprender
// também a árvore de categorias e, na E4 completa, as contas fixas; pôr em
// `report` arrastaria conta fixa para dentro do relatório; pôr em `investment`
// colocaria receita e despesa num pacote que, além disso, ESCREVE.
//
// Por isso este pacote declara as interfaces de que precisa (Ledger e
// Categories) e os repositórios que já existem as satisfazem, sem
// uma linha nova neles — a consulta agregada mora em arquivo próprio do
// gormstore, como o SumByCategory do relatório, que é método do
// TransactionRepository e NÃO está na interface transaction.Repository.
//
// O painel cresce por AQUI (PLANOS.md §7.4): saldo por conta, próximos
// vencimentos, top categorias e comparação com o mês anterior entram como
// campos novos no MESMO schema e métodos novos nas interfaces DESTE pacote —
// uma rota, um pedido de rede, uma tela.
//
// # Leitura pura
//
// Nenhuma escrita, nenhum UnitOfWork, nenhuma auditoria: não há o que desfazer
// nem o que rastrear. É também por isso que Actor não tem IP — auditoria é que
// precisa dele, e aqui não há auditoria.
//
// # Regras que o pacote sustenta
//
//   - toda consulta é escopada pelo household_id do TOKEN (docs/SEGURANCA.md
//     §2; BOLA é o risco nº 1). `month` é o único parâmetro lido da
//     requisição, e um `householdId=` na query é ignorado sem efeito. Os ids
//     de categoria que o serviço usa saíram da lista da PRÓPRIA casa — id de
//     outra casa não tem como chegar ao WHERE;
//   - dinheiro é int64 em CENTAVOS (ADR-003) — nenhum float em nenhuma camada,
//     e nenhuma subtração feita no cliente (ADR-027c): o número nasce no
//     servidor, o cliente formata;
//   - o "mês" é COMPETÊNCIA (ADR-023c), nunca caixa, e nada é normalizado: um
//     mês malformado é recusado como veio;
//   - das transferências só entra o pagamento de fatura, como despesa (spec
//     0011). As demais não entram em número nenhum (ADR-016), e isso é
//     ESTRUTURAL: a consulta não as lê;
//   - quem separa movimentação de cartão é o SQL. Este pacote não conhece conta;
//   - conjunto de categorias VAZIO nunca vira consulta com `IN ()` (ADR-029f):
//     sem categoria de investimento, as colunas condicionais simplesmente não
//     entram na projeção;
//   - o predicado de investimento é UM só — transaction.MarcadaComoInvestimento
//     (ADR-029d), sobre a taxonomia da casa com as ARQUIVADAS INCLUÍDAS. Este
//     pacote não escreve a sua própria versão dele: duas definições divergem.
//
// # investmentNetCents é o ÚNICO número com sinal, e isso é deliberado
//
// Todo campo de dinheiro do contrato declara `minimum: 0`. O líquido do painel
// não (ADR-031c): ele é aportes − resgates da competência, e o mês em que se
// resgatou mais do que se aportou tem líquido NEGATIVO — essa é a resposta
// certa, não um erro a consertar.
//
// Ele é também a única subtração do pacote que pode dar negativo, e é sempre
// representável: com `a ≥ 0` e `b ≥ 0`, `a − b ∈ [−b, a] ⊂ int64`. As outras
// subtrações (receita sem os resgates, despesa sem os aportes e as duas
// contagens correspondentes) são `total − marcado` e só acontecem DEPOIS de o
// serviço VERIFICAR que `0 ≤ marcado ≤ total` — verificar, nunca confiar
// (ADR-029 j.1). Violação dessa desigualdade falha FECHADA: erro genérico,
// contagens no log, nenhum número inventado.
//
// ⚠️ O schema InvestmentTotals de GET /investments continua SEM líquido (spec
// 0006 §2.2, ADR-031d): lá a pergunta é "quanto entrou e quanto saiu", aqui é
// "quanto ficou investido neste mês". Duas perguntas, dois números, nenhum dos
// dois calculado no cliente.
package dashboard

import (
	"context"
	"errors"

	"github.com/brunorblanck/homefinance/backend/internal/category"
)

// Erros de domínio. Nenhum carrega detalhe interno nem dado de outra casa.
var (
	// ErrUnauthenticated — ator sem casa. O handler já barrou antes; a guarda
	// no serviço é defesa em profundidade, para que nenhuma consulta rode com
	// household_id vazio (que devolveria o mês inteiro zerado em silêncio, ou
	// pior).
	ErrUnauthenticated = errors.New("autenticação necessária")

	// errTooManyRows — a agregação devolveu mais linhas do que os fluxos que
	// existem (maxFluxos). Não é entrada do usuário. Falha FECHADA: 500
	// genérico com a CONTAGEM no log, nunca os valores.
	errTooManyRows = errors.New("linhas demais na agregação do painel")

	// errTotalsOutOfRange — uma linha agregada violou a desigualdade que o
	// serviço VERIFICA antes de publicar (`0 ≤ marcado ≤ total`, nos centavos
	// e nas contagens), ou uma soma não coube em int64.
	//
	// Só um banco adulterado chega aqui — o caminho de escrita garante
	// amount_cents ≥ 0 e COUNT(*) nunca é negativo —, mas o painel publica
	// `minimum: 0` em todos os seus números menos o líquido e não pode mentir. Falha
	// FECHADA: 500 genérico, contagens no log, nenhum número inventado.
	// Clampar em silêncio seria pior — esconderia a corrupção E ainda
	// publicaria um número errado (ADR-029 j.1).
	errTotalsOutOfRange = errors.New("totais do painel fora da faixa representável")
)

// --- Interfaces declaradas no CONSUMIDOR (ADR-027a) ------------------------

// FlowTotals é UMA linha da agregação do mês por fluxo (spec 0011) — no máximo
// três. É projeção de consulta: quem dobra os números da faixa é o serviço.
type FlowTotals struct {
	// Flow é `income`, `expense` ou transaction.FlowCardPayment. Nenhuma outra
	// transferência aparece, porque a consulta não a lê (ADR-016).
	Flow string

	// Count e TotalCents são a linha inteira: COUNT(*) e SUM(amount_cents).
	Count      int64
	TotalCents int64

	// MarkedCount e MarkedTotalCents são a PARTE de Count e TotalCents cuja
	// categoria é de natureza investment/redemption. Vêm da MESMA varredura e
	// obedecem a `0 ≤ marcado ≤ total`, que o serviço confere antes de
	// publicar. No pagamento de fatura são sempre zero: ele não tem categoria.
	MarkedCount      int64
	MarkedTotalCents int64
}

// Ledger é o que o painel precisa do domínio de lançamentos. Satisfeita por
// gormstore.TransactionRepository, sem nenhuma adição à interface
// transaction.Repository.
type Ledger interface {
	// SumMonthByFlow agrega por fluxo os lançamentos VIVOS da MOVIMENTAÇÃO da
	// casa no mês de COMPETÊNCIA: `income`, `expense` e os pagamentos de
	// fatura. Nenhuma linha de conta de cartão entra.
	//
	// householdID e competenceMonth não podem ser vazios — a implementação
	// recusa, porque `competence_month = ''` devolveria um mês zerado em
	// silêncio, e casa vazia é a porta do BOLA.
	//
	// markedCategoryIDs são as categorias de natureza investment/redemption da
	// casa. Lista VAZIA não é erro: significa "esta casa não marca
	// investimento", e então as duas colunas condicionais não entram na
	// consulta — `IN ()` nunca é emitido (ADR-029f).
	SumMonthByFlow(ctx context.Context, householdID, competenceMonth string,
		markedCategoryIDs []string) ([]FlowTotals, error)
}

// Categories é o que o painel precisa do domínio de categorias. Já satisfeita
// por gormstore.CategoryRepository.
type Categories interface {
	// List devolve TODAS as categorias da casa. O painel sempre pede
	// includeArchived = true, pela mesma razão do relatório e do investimento:
	// arquivar não desfaz a marcação do passado (PLANOS.md §4.4), e o conjunto
	// que marca os lançamentos tem de ser o MESMO nas três agregações.
	List(ctx context.Context, householdID string, includeArchived bool) ([]category.Category, error)
}

// --- Entradas --------------------------------------------------------------

// Actor é quem pede o painel. Casa e usuário vêm do TOKEN, nunca da
// requisição. Sem IP: leitura não audita.
type Actor struct {
	HouseholdID string
	UserID      string
}

// SummaryInput é a entrada de GET /dashboard, como veio da query — a validação
// acontece no serviço, antes de qualquer consulta.
type SummaryInput struct {
	// Month é "AAAA-MM" (competência) e é OBRIGATÓRIO. Nunca "o mês atual por
	// padrão": um default aqui faria a tela mostrar números de um mês que
	// ninguém pediu. Nada é normalizado — " 2026-09" e "2026-9" são recusados
	// como vieram, para a recusa não ensinar nada sobre o servidor.
	Month string
}

// --- DTO de resposta (docs/SEGURANCA.md §4: nunca a entidade direto) -------

// SummaryView é a resposta de GET /dashboard (schema DashboardSummary).
//
// São OITO campos, todos obrigatórios e sempre presentes: o schema é
// `additionalProperties: false` e mês sem movimento devolve zeros — nunca
// null, nunca campo ausente, porque um número que falta obriga a tela a
// inventar o que mostrar. Campo a mais aqui é divergência de contrato, não
// bônus.
//
// As contagens são int64 como os centavos: um tipo inteiro só no DTO inteiro.
// Todas nascem do mesmo COUNT(*) ou de lista com teto de domínio (≤ 200
// categorias).
type SummaryView struct {
	// Month é o mês pedido, devolvido de volta sem normalização.
	Month string `json:"month"`

	// IncomeCents são as receitas vivas da competência MENOS os resgates
	// marcados, e IncomeCount são as linhas que sobraram. Idêntico ao
	// `summary.incomeCents` de GET /transactions no mesmo mês: incluir os
	// resgates faria o mesmo dinheiro aparecer duas vezes na mesma faixa
	// (+1.000 na receita e −1.000 no investimento) e as duas telas divergirem
	// (ADR-029e).
	IncomeCents int64 `json:"incomeCents"`
	IncomeCount int64 `json:"incomeCount"`

	// ExpenseCents são as despesas vivas da competência MENOS os aportes
	// marcados MAIS os pagamentos de fatura, e ExpenseCount são as linhas que o
	// formaram. Idêntico ao `summary.expenseCents` de GET /transactions e ao
	// `totalCents` de GET /reports/by-category?kind=expense no mesmo mês.
	ExpenseCents int64 `json:"expenseCents"`
	ExpenseCount int64 `json:"expenseCount"`

	// InvestmentNetCents é aportes − resgates da competência, COM SINAL — o
	// único campo desta resposta que pode ser negativo, e um dos pouquíssimos
	// campos de dinheiro do contrato sem `minimum: 0`, ao lado do saldo de
	// conta (ADR-031c). InvestmentCount é a SOMA dos aportes e resgates que o
	// formaram, nunca a diferença.
	InvestmentNetCents int64 `json:"investmentNetCents"`
	InvestmentCount    int64 `json:"investmentCount"`

	// InvestmentCategoryCount conta as categorias de natureza
	// investment/redemption da casa COM as arquivadas. Existe para a tela
	// distinguir "não marca investimento" de "marca e não investiu neste mês"
	// sem adivinhar.
	InvestmentCategoryCount int64 `json:"investmentCategoryCount"`
}
