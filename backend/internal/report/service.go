package report

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/brunorblanck/homefinance/backend/internal/category"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
)

// Service monta os relatórios. Só leitura: não há UnitOfWork nem auditoria.
type Service struct {
	ledger     Ledger
	categories Categories
	lg         *slog.Logger
}

// NewService monta o serviço. O logger é usado APENAS para o aviso AGREGADO
// de anomalias de dado (categoria que o lançamento aponta e a casa não tem;
// folha cujo pai sumiu; fluxo que a consulta não deveria devolver) — um por
// requisição, com contagens e uma amostra curta de ids, nunca centavos nem
// nome.
func NewService(ledger Ledger, categories Categories, lg *slog.Logger) *Service {
	if lg == nil {
		lg = slog.Default()
	}
	return &Service{ledger: ledger, categories: categories, lg: lg}
}

// Tetos ESTRUTURAIS de linhas das duas agregações, que são `GROUP BY
// category_id, kind`. O teto de categorias é real — categoria com lançamento
// não pode ser excluída (UsageChecker responde 422) —, então mais linhas do que
// isso é banco em estado que a aplicação não produz.
const (
	// Movimentação: as categorias da casa, a linha sem categoria e a linha do
	// pagamento de fatura.
	maxLinhasMovimentacao = category.MaxPerHousehold + 2

	// Cartão: as categorias e a linha sem categoria, em dois fluxos (compras e
	// créditos).
	maxLinhasCartao = 2 * (category.MaxPerHousehold + 1)
)

// chaveGrupo identifica um item de nível 1 durante a dobra. O balde faz parte
// da chave porque "Sem categoria" e "Pagamento de fatura" têm ambos id vazio.
type chaveGrupo struct {
	bucket string
	id     string
}

// grupo é o acumulador de UM item de nível 1 durante a dobra.
type grupo struct {
	chaveGrupo
	nome       string
	nomeNorm   string
	archivedAt *time.Time

	directCents int64
	directCount int64
	filhos      map[string]*filho
	// ordemFilhos guarda a ordem de chegada para a ordenação final ser
	// determinística mesmo em empate total (map não tem ordem).
	ordemFilhos []string
}

type filho struct {
	id         string
	nome       string
	nomeNorm   string
	archivedAt *time.Time
	totalCents int64
	count      int64
}

// ByCategory responde "quanto da MOVIMENTAÇÃO foi para cada categoria neste
// mês" (ADR-027, spec 0011). Compra no cartão não entra: o relatório dela é
// CardByCategory.
//
// Ordem das guardas: casa → forma do mês → allowlist da natureza → só então o
// banco. Nada é consultado com entrada não validada, e o kind é comparado
// contra o conjunto fechado antes de virar placeholder. Uma falha por resposta:
// a primeira guarda que recusa é a que responde.
//
// O enum de `kind` continua `income|expense` (ADR-029h): investimento não é
// uma natureza a mais do relatório, é tela própria, e as linhas cuja CATEGORIA
// é de natureza `investment`/`redemption` são descartadas na dobra.
//
// Em `expense`, os pagamentos de fatura do mês viram UM item
// BucketCardPayment, que entra no total, na ordenação e no rateio como qualquer
// outro.
func (s *Service) ByCategory(ctx context.Context, ator Actor, in ByCategoryInput) (CategoryReportView, error) {
	householdID := ator.HouseholdID
	if householdID == "" {
		return CategoryReportView{}, ErrUnauthenticated
	}
	if _, err := transaction.ParseMonth(in.Month); err != nil {
		return CategoryReportView{}, err
	}
	kind := in.Kind
	if kind == "" {
		kind = transaction.KindExpense
	}
	// Allowlist FECHADA e exata: "EXPENSE", "expense,income" e
	// "transfer_out" são todos recusados com o mesmo erro. Transferência não
	// é natureza de relatório (ADR-016).
	if kind != transaction.KindExpense && kind != transaction.KindIncome {
		return CategoryReportView{}, ErrInvalidKind
	}

	rows, err := s.ledger.SumByCategory(ctx, householdID, in.Month, kind)
	if err != nil {
		return CategoryReportView{}, fmt.Errorf("somando lançamentos por categoria: %w", err)
	}
	if err := conferirTeto(len(rows), maxLinhasMovimentacao); err != nil {
		return CategoryReportView{}, err
	}

	res, err := s.apurar(ctx, householdID, rows, regras{
		fluxo:                kind,
		aceitaPagamento:      kind == transaction.KindExpense,
		descartaInvestimento: true,
	})
	if err != nil {
		return CategoryReportView{}, err
	}
	return CategoryReportView{
		Month:      in.Month,
		Kind:       kind,
		TotalCents: res.totalCents,
		Count:      res.count,
		Items:      res.items,
	}, nil
}

// CardByCategory responde "quanto foi COMPRADO no cartão em cada categoria
// neste mês" (spec 0011), com todos os cartões da casa somados, arquivados
// incluídos.
//
// Duas diferenças em relação a ByCategory, ambas deliberadas:
//
//   - o gasto é BRUTO. As linhas `income` do cartão saem à parte, em Credits:
//     estorno e "pagamento recebido" ainda não pareado são indistinguíveis, e
//     abater do gasto poderia descontar um pagamento;
//   - categoria de investimento NÃO é descartada. GET /investments só fala de
//     movimentação, então o aporte no cartão sumiria do produto inteiro.
func (s *Service) CardByCategory(ctx context.Context, ator Actor, in CardByCategoryInput) (CardCategoryReportView, error) {
	householdID := ator.HouseholdID
	if householdID == "" {
		return CardCategoryReportView{}, ErrUnauthenticated
	}
	if _, err := transaction.ParseMonth(in.Month); err != nil {
		return CardCategoryReportView{}, err
	}

	rows, err := s.ledger.SumCardByCategory(ctx, householdID, in.Month)
	if err != nil {
		return CardCategoryReportView{}, fmt.Errorf("somando compras do cartão por categoria: %w", err)
	}
	if err := conferirTeto(len(rows), maxLinhasCartao); err != nil {
		return CardCategoryReportView{}, err
	}

	// Os créditos são separados ANTES da dobra: eles não têm item, não entram
	// no total nem no rateio, e a categoria deles não interessa aqui.
	compras := make([]CategoryTotal, 0, len(rows))
	var creditos CardTotalsView
	for _, row := range rows {
		if row.Flow != transaction.KindIncome {
			compras = append(compras, row)
			continue
		}
		if !acumular(&creditos.TotalCents, row.TotalCents) || !acumular(&creditos.Count, row.Count) {
			return CardCategoryReportView{}, errTotalOverflow
		}
	}

	res, err := s.apurar(ctx, householdID, compras, regras{fluxo: transaction.KindExpense})
	if err != nil {
		return CardCategoryReportView{}, err
	}
	return CardCategoryReportView{
		Month:      in.Month,
		TotalCents: res.totalCents,
		Count:      res.count,
		Items:      res.items,
		Credits:    creditos,
	}, nil
}

// conferirTeto falha FECHADO quando a agregação passa do teto da estrutura:
// 500, com a contagem no log e nada mais.
//
// Esta anomalia falha fechada e as outras (id órfão) falham ABERTAS de
// propósito: aqui o teto da própria casa foi violado e o relatório não sabe
// mais o que é a taxonomia dela; lá a referência é órfã e o dinheiro tem para
// onde ir (o balde). Regra registrada no ADR-027(f).
func conferirTeto(linhas, teto int) error {
	if linhas > teto {
		return fmt.Errorf("%w: %d linhas (teto %d)", errTooManyRows, linhas, teto)
	}
	return nil
}

// regras diz o que a dobra faz com cada linha — é só nisto que os dois
// relatórios diferem.
type regras struct {
	// fluxo é o único aceito além do pagamento de fatura.
	fluxo string
	// aceitaPagamento abre o balde BucketCardPayment.
	aceitaPagamento bool
	// descartaInvestimento tira aporte e resgate dos totais e das linhas.
	descartaInvestimento bool
}

// apurado é o miolo comum das duas respostas. items nunca é nil.
type apurado struct {
	totalCents int64
	count      int64
	items      []CategoryReportGroupView
}

// apurar dobra as linhas na árvore de dois níveis, soma, ordena e reparte.
func (s *Service) apurar(ctx context.Context, householdID string, rows []CategoryTotal, r regras) (apurado, error) {
	res := apurado{items: []CategoryReportGroupView{}}
	if len(rows) == 0 {
		return res, nil
	}

	// Arquivadas INCLUÍDAS: o lançamento de uma categoria arquivada continua
	// sendo gasto daquele mês (PLANOS.md §4.4). A lista é da CASA DO TOKEN —
	// um category_id que não esteja nela é, por construção, algo que esta
	// casa não pode ver, e cai no balde sem ser consultado.
	cats, err := s.categories.List(ctx, householdID, true)
	if err != nil {
		return apurado{}, fmt.Errorf("carregando categorias da casa: %w", err)
	}
	porID := make(map[string]category.Category, len(cats))
	for i := range cats {
		porID[cats[i].ID] = cats[i]
	}

	var anom anomalias
	grupos, err := dobrar(rows, porID, r, &anom)
	// UM aviso por requisição, depois da dobra — inclusive quando ela falhou.
	// Avisar por LINHA seria amplificação de log: quem tem o token recarrega a
	// tela e multiplica o volume sem custo. A contagem preserva o diagnóstico;
	// a amostra dá por onde começar a investigar.
	anom.avisar(s.lg)
	if err != nil {
		return apurado{}, err
	}

	// Totais do grupo e do mês, com conferência de estouro: cada parcela
	// respeita MaxAmountCents, mas a SOMA de um mês inteiro é do banco, e o
	// relatório publica int64 — se não couber, não pode fingir que coube. A
	// contagem passa pela mesma conferência dos centavos.
	type acumulado struct {
		g          *grupo
		totalCents int64
		count      int64
	}
	acum := make([]acumulado, 0, len(grupos))
	for _, g := range grupos {
		a := acumulado{g: g, totalCents: g.directCents, count: g.directCount}
		for _, fid := range g.ordemFilhos {
			f := g.filhos[fid]
			if !acumular(&a.totalCents, f.totalCents) || !acumular(&a.count, f.count) {
				return apurado{}, errTotalOverflow
			}
		}
		if !acumular(&res.totalCents, a.totalCents) || !acumular(&res.count, a.count) {
			return apurado{}, errTotalOverflow
		}
		acum = append(acum, a)
	}

	// Ordenação: valor desc, contagem desc, nome asc. Os baldes não têm nome
	// para desempatar e ficam por último, "Sem categoria" depois do pagamento.
	slices.SortStableFunc(acum, func(a, b acumulado) int {
		return cmp.Or(
			cmp.Compare(b.totalCents, a.totalCents),
			cmp.Compare(b.count, a.count),
			cmp.Compare(ordemDoBalde(a.g.bucket), ordemDoBalde(b.g.bucket)),
			strings.Compare(a.g.nomeNorm, b.g.nomeNorm),
		)
	})

	// Nível 1: 10000 pontos-base entre os grupos (Σ = 10000 exato quando o
	// mês tem valor). Nível 2: a fatia do grupo entre as filhas e o "direto",
	// de modo que grupo.shareBp == directShareBp + Σ filhas.shareBp.
	pesos := make([]int64, len(acum))
	for i := range acum {
		pesos[i] = acum[i].totalCents
	}
	shares := apportion(pesos, BasisPointsTotal)

	res.items = make([]CategoryReportGroupView, 0, len(acum))
	for i := range acum {
		res.items = append(res.items, montarGrupo(acum[i].g, acum[i].totalCents, acum[i].count, shares[i]))
	}
	return res, nil
}

// ordemDoBalde é o desempate entre itens de mesmo valor e contagem.
func ordemDoBalde(bucket string) int {
	switch bucket {
	case BucketCategory:
		return 0
	case BucketCardPayment:
		return 1
	default:
		return 2
	}
}

// dobrar distribui as linhas planas da agregação na árvore de dois níveis e
// devolve os itens na ordem de chegada.
//
// Casos, na ordem em que aparecem no código:
//   - pagamento de fatura → balde próprio. O FLUXO é olhado ANTES da
//     categoria: o pagamento também vem com category_id nulo, e olhado depois
//     viraria pendência de categorização;
//   - fluxo que este relatório não pede → fora, com aviso. A consulta não o
//     devolve; se devolvesse, somá-lo inventaria gasto;
//   - category_id nulo → balde "Sem categoria" (direto);
//   - id que a casa não tem → balde + aviso (só o id no log). Só banco
//     adulterado ou categoria excluída com uso chega aqui — a exclusão é
//     barrada pelo UsageChecker —, e o relatório não pode sumir com dinheiro;
//   - categoria de natureza `investment`/`redemption` → DESCARTADA, dos totais
//     e das linhas (ADR-029e), quando a regra manda. Não vai para o balde: ela
//     tem categoria;
//   - grupo (ParentID nulo) → direto no grupo;
//   - folha cujo pai a casa não tem → promovida a grupo próprio + aviso;
//   - folha → soma no grupo do pai, como filha.
//
// Toda soma é conferida: parcela negativa ou estouro é errTotalOverflow. Várias
// categorias órfãs caem no MESMO balde, então a soma não é de uma linha só.
//
// Os "avisos" não saem aqui: a função só ACUMULA as anomalias no acumulador
// recebido, para o chamador emitir um único registro por requisição.
func dobrar(rows []CategoryTotal, porID map[string]category.Category, r regras, anom *anomalias) ([]*grupo, error) {
	indice := map[chaveGrupo]*grupo{}
	var ordem []*grupo
	obter := func(chave chaveGrupo) *grupo {
		g, ok := indice[chave]
		if !ok {
			g = &grupo{chaveGrupo: chave, filhos: map[string]*filho{}}
			indice[chave] = g
			ordem = append(ordem, g)
		}
		return g
	}
	obterDaCategoria := func(c *category.Category) *grupo {
		g := obter(chaveGrupo{bucket: BucketCategory, id: c.ID})
		g.nome, g.nomeNorm, g.archivedAt = c.Name, c.NameNorm, c.ArchivedAt
		return g
	}

	for _, row := range rows {
		var destino *grupo
		switch {
		case r.aceitaPagamento && row.Flow == transaction.FlowCardPayment:
			destino = obter(chaveGrupo{bucket: BucketCardPayment})
		case row.Flow != r.fluxo:
			anom.fluxoInesperado++
			continue
		case row.CategoryID == nil:
			destino = obter(chaveGrupo{bucket: BucketUncategorized})
		}
		if destino != nil {
			if !destino.somarDireto(row) {
				return nil, errTotalOverflow
			}
			continue
		}

		cat, ok := porID[*row.CategoryID]
		if !ok {
			anom.categoriaFora(*row.CategoryID)
			if !obter(chaveGrupo{bucket: BucketUncategorized}).somarDireto(row) {
				return nil, errTotalOverflow
			}
			continue
		}
		// O predicado é o do `summary` de GET /transactions, importado de
		// `transaction` — é a mesma pergunta, e ela só pode ter uma resposta:
		// duas cópias divergiriam, e a mesma despesa sairia de `expenseCents`
		// e continuaria aqui. A natureza olhada é a da PRÓPRIA categoria da
		// linha (a folha herda a do grupo — ADR-017b), nunca a do pai: é
		// assim que as duas agregações enxergam exatamente o mesmo conjunto.
		//
		// Nada é registrado em log: descartar aporte é regra de negócio, e
		// não anomalia de dado.
		if r.descartaInvestimento && transaction.MarcadaComoInvestimento(cat.Kind) {
			continue
		}
		if cat.ParentID == nil {
			if !obterDaCategoria(&cat).somarDireto(row) {
				return nil, errTotalOverflow
			}
			continue
		}
		pai, ok := porID[*cat.ParentID]
		if !ok {
			anom.paiFora(cat.ID)
			if !obterDaCategoria(&cat).somarDireto(row) {
				return nil, errTotalOverflow
			}
			continue
		}
		if !obterDaCategoria(&pai).somarNaFilha(&cat, row) {
			return nil, errTotalOverflow
		}
	}
	return ordem, nil
}

// somarDireto junta a linha ao que foi lançado no próprio item.
func (g *grupo) somarDireto(row CategoryTotal) bool {
	return acumular(&g.directCents, row.TotalCents) && acumular(&g.directCount, row.Count)
}

// somarNaFilha junta a linha à subcategoria, criando-a na primeira vez.
func (g *grupo) somarNaFilha(cat *category.Category, row CategoryTotal) bool {
	f, ok := g.filhos[cat.ID]
	if !ok {
		f = &filho{id: cat.ID, nome: cat.Name, nomeNorm: cat.NameNorm, archivedAt: cat.ArchivedAt}
		g.filhos[cat.ID] = f
		g.ordemFilhos = append(g.ordemFilhos, cat.ID)
	}
	return acumular(&f.totalCents, row.TotalCents) && acumular(&f.count, row.Count)
}

// maxAmostraAnomalia é o teto de ids DISTINTOS por tipo de anomalia no aviso.
// O aviso é um só por requisição, e uma amostra curta basta para investigar —
// a contagem já diz o tamanho do estrago.
const maxAmostraAnomalia = 5

// anomalias acumula, durante a dobra, as linhas que apontam para estado que a
// API não produz (só banco adulterado ou restauração parcial chega lá). Guarda
// contagens e ids — nunca nome de categoria, nunca centavos, nunca a consulta.
type anomalias struct {
	// categoriaDesconhecida: o lançamento aponta um category_id que não está
	// na taxonomia DESTA casa. Cai no balde "Sem categoria".
	categoriaDesconhecida int64
	// paiAusente: a folha é da casa, mas o parent_id não está na taxonomia
	// dela. A folha é promovida a grupo.
	paiAusente int64
	// fluxoInesperado: a agregação devolveu um fluxo que o WHERE da consulta
	// torna impossível. Sem amostra: a linha não entra em número nenhum.
	fluxoInesperado int64

	amostraCategoria  []string
	amostraPaiAusente []string
}

func (an *anomalias) categoriaFora(id string) {
	an.categoriaDesconhecida++
	an.amostraCategoria = amostrar(an.amostraCategoria, id)
}

func (an *anomalias) paiFora(id string) {
	an.paiAusente++
	an.amostraPaiAusente = amostrar(an.amostraPaiAusente, id)
}

// amostrar junta o id se ele ainda não estiver na amostra e houver espaço. A
// busca linear é barata de propósito: a amostra tem no máximo 5 elementos.
func amostrar(amostra []string, id string) []string {
	if len(amostra) >= maxAmostraAnomalia || slices.Contains(amostra, id) {
		return amostra
	}
	return append(amostra, id)
}

// avisar emite, no máximo, UM registro por requisição — a alternativa (um por
// linha) é amplificação de log a custo zero para quem tem o token. Os
// tipos continuam distinguíveis por campo próprio.
func (an anomalias) avisar(lg *slog.Logger) {
	total := an.categoriaDesconhecida + an.paiAusente + an.fluxoInesperado
	if total == 0 {
		return
	}
	attrs := []any{
		slog.Int64("anomalias", total),
		slog.Int64("categoria_desconhecida", an.categoriaDesconhecida),
		slog.Int64("pai_ausente", an.paiAusente),
		slog.Int64("fluxo_inesperado", an.fluxoInesperado),
	}
	if len(an.amostraCategoria) > 0 {
		attrs = append(attrs, slog.Any("amostra_categoria_desconhecida", an.amostraCategoria))
	}
	if len(an.amostraPaiAusente) > 0 {
		attrs = append(attrs, slog.Any("amostra_pai_ausente", an.amostraPaiAusente))
	}
	lg.Warn("relatório por categoria encontrou linhas com referência inconsistente", attrs...)
}

// montarGrupo fecha UM item de nível 1: ordena as filhas, reparte a fatia do
// grupo entre elas e o direto, e monta o DTO no formato do contrato.
func montarGrupo(g *grupo, totalCents, count, shareBp int64) CategoryReportGroupView {
	filhos := make([]*filho, 0, len(g.ordemFilhos))
	for _, fid := range g.ordemFilhos {
		filhos = append(filhos, g.filhos[fid])
	}
	slices.SortStableFunc(filhos, func(a, b *filho) int {
		return cmp.Or(
			cmp.Compare(b.totalCents, a.totalCents),
			cmp.Compare(b.count, a.count),
			strings.Compare(a.nomeNorm, b.nomeNorm),
		)
	})

	// A última parte é o "direto": grupo.shareBp == Σ filhas + directShareBp.
	pesos := make([]int64, 0, len(filhos)+1)
	for _, f := range filhos {
		pesos = append(pesos, f.totalCents)
	}
	pesos = append(pesos, g.directCents)
	shares := apportion(pesos, shareBp)

	out := CategoryReportGroupView{
		Bucket:        g.bucket,
		TotalCents:    totalCents,
		Count:         count,
		ShareBp:       shareBp,
		DirectCents:   g.directCents,
		DirectCount:   g.directCount,
		DirectShareBp: shares[len(shares)-1],
		Children:      make([]CategoryReportChildView, 0, len(filhos)),
	}
	if g.bucket == BucketCategory {
		id, nome := g.id, g.nome
		out.CategoryID = &id
		out.Name = &nome
		out.ArchivedAt = formatarInstante(g.archivedAt)
	}
	for i, f := range filhos {
		out.Children = append(out.Children, CategoryReportChildView{
			CategoryID: f.id,
			Name:       f.nome,
			ArchivedAt: formatarInstante(f.archivedAt),
			TotalCents: f.totalCents,
			Count:      f.count,
			ShareBp:    shares[i],
		})
	}
	return out
}

// somaSegura soma dois valores NÃO NEGATIVOS e informa se coube em int64.
//
// A não negatividade é VERIFICADA, não confiada: com `a < 0`, a conta
// `math.MaxInt64-a` transbordaria e a função passaria a responder "não coube"
// para quase todo `b` — errada, ainda que fechada. Nem centavos (ADR-003,
// `ValidateAmount` recusa negativo) nem `COUNT(*)` podem ser negativos aqui;
// se um deles for, é banco em estado que a aplicação não produz, e o
// relatório prefere 500 a publicar um total inventado.
func somaSegura(a, b int64) (int64, bool) {
	if a < 0 || b < 0 {
		return 0, false
	}
	if b > math.MaxInt64-a {
		return 0, false
	}
	return a + b, true
}

// acumular soma a parcela no destino por somaSegura e diz se coube.
func acumular(destino *int64, parcela int64) bool {
	soma, ok := somaSegura(*destino, parcela)
	if ok {
		*destino = soma
	}
	return ok
}

// formatarInstante devolve o instante em RFC 3339 UTC, como o resto da API
// (category.View.ArchivedAt), ou nulo.
func formatarInstante(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}
