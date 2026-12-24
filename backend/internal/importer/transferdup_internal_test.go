package importer

import (
	"testing"
	"time"

	"github.com/brunorblanck/homefinance/backend/internal/civil"
	"github.com/brunorblanck/homefinance/backend/internal/importer/dedup"
	"github.com/stretchr/testify/assert"
)

func TestCasarPorData(t *testing.T) {
	t.Parallel()
	d := func(dias ...int) []civil.Date {
		out := make([]civil.Date, 0, len(dias))
		for _, x := range dias {
			out = append(out, civil.MustNew(2026, 9, x))
		}
		return out
	}

	for _, c := range []struct {
		nome               string
		linhas, existentes []civil.Date
		quer               map[int]int
	}{
		{"nada gravado", d(10), nil, map[int]int{}},
		{"três dias entra, quatro não", d(10, 20), d(13, 24), map[int]int{0: 0}},
		{"dois iguais, um gravado: barra só o primeiro", d(10, 10), d(10), map[int]int{0: 0}},
		{"dois iguais, dois gravados", d(10, 10), d(10, 10), map[int]int{0: 0, 1: 1}},
		{"a data exata tem prioridade sobre a ordem do arquivo", d(10, 11), d(11), map[int]int{1: 0}},
		{"empate de distância: a data mais antiga", d(10), d(9, 11), map[int]int{0: 0}},
		// O guloso casaria 13 com 13 e deixaria a linha do dia 10 sem par.
		{"casamento máximo troca o par de quem já tinha", d(10, 13), d(13, 16), map[int]int{0: 0, 1: 1}},
	} {
		t.Run(c.nome, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.quer, casarPorData(c.linhas, c.existentes))
		})
	}
}

// Arquivo hostil: o teto de linhas, todas do mesmo valor, contra o mesmo tanto
// de lançamentos em datas deslocadas. Quadrático por linha, isto levaria minutos
// com a transação aberta.
func TestCasarPorDataNaoExplodeComLinhasIguais(t *testing.T) {
	t.Parallel()
	inicio := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dia := func(i int) civil.Date {
		x := inicio.AddDate(0, 0, i)
		return civil.MustNew(x.Year(), int(x.Month()), x.Day())
	}
	const n = dedup.MaxFileRows
	linhas, existentes := make([]civil.Date, n), make([]civil.Date, n/2)
	for i := range linhas {
		linhas[i] = dia(i % 60)
	}
	for i := range existentes {
		existentes[i] = dia(i%60 + 3)
	}

	comeco := time.Now()
	casadas := casarPorData(linhas, existentes)
	assert.Less(t, time.Since(comeco), 10*time.Second)
	assert.Len(t, casadas, len(existentes), "todo lançamento existente barra uma linha")
}
