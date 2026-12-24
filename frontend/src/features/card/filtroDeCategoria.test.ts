import { describe, expect, it } from 'vitest'
import type { Category, CategoryTree } from '@/api/types'
import { opcoesDoFiltro, SEM_CATEGORIA } from './filtroDeCategoria'

function categoria(id: string, name: string, extra: Partial<Category> = {}): Category {
  return { id, name, archivedAt: null, keywords: [], children: [], ...extra } as Category
}

const ARVORE = {
  expense: [
    categoria('ali', 'Alimentação', {
      children: [
        categoria('mer', 'Mercado'),
        categoria('fei', 'Feira', { archivedAt: '2026-08-01T00:00:00Z' }),
      ],
    }),
    categoria('laz', 'Lazer', { archivedAt: '2026-08-01T00:00:00Z' }),
  ],
  income: [categoria('sal', 'Salário')],
  investment: [categoria('inv', 'Investimentos')],
  redemption: [categoria('res', 'Resgates')],
} as unknown as CategoryTree

describe('opcoesDoFiltro', () => {
  it('sem categoria primeiro, depois despesa e investimento, com grupo inteiro e arquivadas', () => {
    expect(opcoesDoFiltro(ARVORE, undefined)).toEqual([
      { value: SEM_CATEGORIA, label: 'Sem categoria' },
      { value: 'ali', label: 'Alimentação (grupo inteiro)', group: 'Alimentação' },
      { value: 'mer', label: 'Mercado', group: 'Alimentação' },
      { value: 'fei', label: 'Feira (arquivada)', group: 'Alimentação' },
      { value: 'laz', label: 'Lazer (arquivada)' },
      { value: 'inv', label: 'Investimentos' },
    ])
  })

  it('a categoria da URL que a árvore não tem continua selecionável', () => {
    expect(opcoesDoFiltro(undefined, 'x').at(-1)).toEqual({
      value: 'x',
      label: 'Categoria selecionada',
    })
    expect(opcoesDoFiltro(ARVORE, 'mer').some((o) => o.label === 'Categoria selecionada')).toBe(
      false,
    )
  })
})
