package importer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/brunorblanck/homefinance/backend/internal/civil"
	"github.com/brunorblanck/homefinance/backend/internal/transaction"
)

// Transferência que a OUTRA conta já tem (spec 0011 §15).
//
// `transfer` cria as duas pernas. Se a conta indicada já traz aquela saída (o
// extrato foi importado antes da fatura, por exemplo), a perna sintética seria a
// segunda via do mesmo dinheiro: Despesas e saldo dobrariam. A deduplicação não
// pega, porque ela só olha a conta do LOTE. Aqui o confirm olha a contraparte e
// recusa o lote inteiro, com liberação manual por linha (Decision.AllowDuplicate).

// Motivos por linha (schema ImportError, `fields["<rowId>.reason"]`). Enum
// fechado: `transaction` é receita ou despesa comum; `transfer` é perna de uma
// transferência já registrada.
const (
	DuplicateReasonTransaction = "existing_transaction"
	DuplicateReasonTransfer    = "existing_transfer"
)

var (
	// ErrTransferAlreadyRecorded — ao menos um `transfer` repetiria um
	// lançamento que a conta da outra perna já tem. 422, nada gravado.
	ErrTransferAlreadyRecorded = errors.New("a conta da outra perna já tem este lançamento")

	// ErrAllowDuplicateOnlyOnTransfer — a liberação veio com outra ação. 400.
	ErrAllowDuplicateOnlyOnTransfer = errors.New("a liberação de duplicata só existe em transferência")
)

// transferAlreadyRecordedError diz quais linhas foram barradas. Error() leva só
// a contagem: é o que pode chegar ao log.
type transferAlreadyRecordedError struct {
	linhas []linhaJaLancada
}

// linhaJaLancada liga a linha do arquivo ao lançamento que a barra. Data, valor
// e motivo bastam para a pessoa reconhecê-lo; id e descrição não saem daqui.
type linhaJaLancada struct {
	rowID       string
	reason      string
	occurredOn  civil.Date
	amountCents int64
}

func (e *transferAlreadyRecordedError) Error() string {
	return fmt.Sprintf("%v (%d linhas)", ErrTransferAlreadyRecorded, len(e.linhas))
}

func (e *transferAlreadyRecordedError) Unwrap() error { return ErrTransferAlreadyRecorded }

// campos monta o `fields` da resposta: três chaves por linha barrada.
func (e *transferAlreadyRecordedError) campos() map[string]string {
	out := make(map[string]string, 3*len(e.linhas))
	for _, l := range e.linhas {
		out[l.rowID+".reason"] = l.reason
		out[l.rowID+".occurredOn"] = l.occurredOn.String()
		out[l.rowID+".amountCents"] = strconv.FormatInt(l.amountCents, 10)
	}
	return out
}

// parPlanejado é o que a conferência precisa saber de cada `transfer`.
type parPlanejado struct {
	rowID       string
	contraparte string
	// sai diz que a perna da CONTRAPARTE tira dinheiro dela.
	sai         bool
	amountCents int64
	occurredOn  civil.Date
	liberada    bool

	// vinculada é uma linha com `link`: não cria nada e nunca é barrada. Ela só
	// disputa o casamento, porque a perna da outra conta já é explicada por ela
	// e não pode barrar um segundo pagamento igual do mesmo arquivo.
	vinculada bool
}

// tiraDinheiro classifica o kind pelo lado do dinheiro na conta em que está.
func tiraDinheiro(kind string) bool {
	return kind == transaction.KindExpense || kind == transaction.KindTransferOut
}

// conferirTransferenciasJaLancadas recusa o lote quando a contraparte de um
// `transfer` já tem lançamento VIVO de mesmo valor e mesmo lado do dinheiro, a
// até transaction.DedupWindowDays dias. Devolve quantas liberações manuais de
// fato valeram, isto é, passaram por cima de um lançamento encontrado.
//
// Uma consulta por conta DISTINTA, nunca por linha. Roda depois de
// canonizarContas, então o id é o do banco e já é da casa do token.
//
// A linha LIBERADA também disputa o casamento. Se ela saísse da disputa, o
// lançamento que a pessoa já avaliou passaria a barrar o pagamento seguinte, e
// cada liberação produziria uma recusa nova.
func (s *Service) conferirTransferenciasJaLancadas(ctx context.Context, householdID string, pares []parPlanejado) (int, error) {
	type chave struct {
		conta string
		sai   bool
		cents int64
	}
	type periodo struct{ de, ate civil.Date }

	linhas := make(map[chave][]int)
	periodos := make(map[string]periodo)
	var contas []string
	for i, p := range pares {
		if p.vinculada {
			continue
		}
		k := chave{p.contraparte, p.sai, p.amountCents}
		linhas[k] = append(linhas[k], i)
		j, ok := periodos[p.contraparte]
		if !ok {
			contas = append(contas, p.contraparte)
			j = periodo{p.occurredOn, p.occurredOn}
		}
		if p.occurredOn.Before(j.de) {
			j.de = p.occurredOn
		}
		if p.occurredOn.After(j.ate) {
			j.ate = p.occurredOn
		}
		periodos[p.contraparte] = j
	}

	// Só interessa a linha vinculada que divide conta, lado e valor com um
	// `transfer`. Ela vai na frente: o vínculo é mais certo que a coincidência.
	for i, p := range pares {
		k := chave{p.contraparte, p.sai, p.amountCents}
		if p.vinculada && len(linhas[k]) > 0 {
			linhas[k] = slices.Insert(linhas[k], 0, i)
		}
	}

	existentes := make(map[chave][]transaction.DedupRow)
	for _, conta := range contas {
		j := periodos[conta]
		// A janela já vem com a folga de dias e em ordem (data, id).
		janela, err := s.ledger.WindowForDedup(ctx, householdID, conta, j.de, j.ate)
		if err != nil {
			return 0, fmt.Errorf("lendo a conta da outra perna: %w", err)
		}
		for _, e := range janela {
			k := chave{conta, tiraDinheiro(e.Kind), e.AmountCents}
			if e.DeletedAt == nil && len(linhas[k]) > 0 {
				existentes[k] = append(existentes[k], e)
			}
		}
	}

	barradaPor := make(map[int]transaction.DedupRow)
	for k, doBalde := range existentes {
		indices := linhas[k]
		datas := make([]civil.Date, len(indices))
		for n, i := range indices {
			datas[n] = pares[i].occurredOn
		}
		datasExistentes := make([]civil.Date, len(doBalde))
		for n := range doBalde {
			datasExistentes[n] = doBalde[n].OccurredOn
		}
		for n, e := range casarPorData(datas, datasExistentes) {
			barradaPor[indices[n]] = doBalde[e]
		}
	}

	liberadas := 0
	var barradas []linhaJaLancada
	for i, p := range pares {
		e, ok := barradaPor[i]
		if !ok || p.vinculada {
			continue
		}
		if p.liberada {
			liberadas++
			continue
		}
		motivo := DuplicateReasonTransaction
		if e.Kind == transaction.KindTransferOut || e.Kind == transaction.KindTransferIn {
			motivo = DuplicateReasonTransfer
		}
		barradas = append(barradas, linhaJaLancada{
			rowID: p.rowID, reason: motivo, occurredOn: e.OccurredOn, amountCents: e.AmountCents,
		})
	}
	if len(barradas) > 0 {
		return 0, &transferAlreadyRecordedError{linhas: barradas}
	}
	return liberadas, nil
}

// casarPorData casa linhas e lançamentos existentes 1:1, com no máximo
// transaction.DedupWindowDays dias de distância, e devolve linha -> existente.
//
// Um existente responde por UMA linha: com uma saída gravada e dois pagamentos
// iguais no arquivo, um é barrado e o outro entra.
//
// O casamento é MÁXIMO, por caminho aumentante. Um guloso "o mais próximo
// primeiro" deixaria sem par uma linha que tinha par possível, e ela entraria
// dobrada em silêncio. As distâncias são liberadas em ordem (0, depois 1, ...):
// linha casada nunca perde o par, só troca de par, então quem coincide na data
// tem prioridade para ser a barrada. Empates seguem a ordem das entradas (seq do
// arquivo; data e id do banco), e o mesmo pedido dá sempre a mesma resposta.
//
// Trabalha por DATA, e não por lançamento: cada tentativa visita uma data uma
// vez só, e linha de data que já falhou não é tentada de novo na mesma
// distância. É o que mantém barato um arquivo hostil de linhas todas iguais.
func casarPorData(linhas, existentes []civil.Date) map[int]int {
	type dia struct {
		existentes []int // índices em `existentes`
		linhas     []int // linhas[i] ocupa existentes[i]
	}
	dias := make(map[civil.Date]*dia)
	var datas []civil.Date
	for i, d := range existentes {
		if dias[d] == nil {
			dias[d] = &dia{}
			datas = append(datas, d)
		}
		dias[d].existentes = append(dias[d].existentes, i)
	}
	slices.SortFunc(datas, civil.Date.Compare)

	// vizinhas devolve as datas com existente a até `max` dias, da mais próxima
	// para a mais distante; empate, a mais antiga.
	cache := make(map[civil.Date][]civil.Date)
	vizinhas := func(d civil.Date) []civil.Date {
		if v, ok := cache[d]; ok {
			return v
		}
		var v []civil.Date
		for _, e := range datas {
			if DaysBetween(e, d) <= transaction.DedupWindowDays {
				v = append(v, e)
			}
		}
		slices.SortStableFunc(v, func(a, b civil.Date) int { return DaysBetween(a, d) - DaysBetween(b, d) })
		cache[d] = v
		return v
	}

	var tentar func(linha, maximo int, visitadas map[civil.Date]bool) bool
	tentar = func(linha, maximo int, visitadas map[civil.Date]bool) bool {
		for _, d := range vizinhas(linhas[linha]) {
			if DaysBetween(d, linhas[linha]) > maximo {
				return false
			}
			if visitadas[d] {
				continue
			}
			visitadas[d] = true
			alvo := dias[d]
			if len(alvo.linhas) < len(alvo.existentes) {
				alvo.linhas = append(alvo.linhas, linha)
				return true
			}
			tentadas := make(map[civil.Date]bool)
			for i, ocupante := range alvo.linhas {
				if tentadas[linhas[ocupante]] {
					continue
				}
				tentadas[linhas[ocupante]] = true
				if tentar(ocupante, maximo, visitadas) {
					alvo.linhas[i] = linha
					return true
				}
			}
		}
		return false
	}

	casada := make([]bool, len(linhas))
	for maximo := 0; maximo <= transaction.DedupWindowDays; maximo++ {
		falhou := make(map[civil.Date]bool)
		for i, d := range linhas {
			if casada[i] || falhou[d] {
				continue
			}
			casada[i] = tentar(i, maximo, make(map[civil.Date]bool))
			falhou[d] = !casada[i]
		}
	}

	out := make(map[int]int)
	for _, d := range dias {
		for i, linha := range d.linhas {
			out[linha] = d.existentes[i]
		}
	}
	return out
}
