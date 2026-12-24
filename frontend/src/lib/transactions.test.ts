import { describe, expect, it } from 'vitest'
import type { Transaction } from '@/api/types'
import { ehChaveDeLista, PREFIXO_DA_LISTA, rotuloDaLinha } from './transactions'

describe('ehChaveDeLista', () => {
  it('reconhece a lista dos dois lados', () => {
    expect(ehChaveDeLista([...PREFIXO_DA_LISTA.lancamento, { mes: '2026-09' }])).toBe(true)
    expect(ehChaveDeLista([...PREFIXO_DA_LISTA.compra, { mes: '2026-09' }])).toBe(true)
  })

  it('recusa o que só mora sob o mesmo prefixo', () => {
    for (const chave of [
      ['transactions'],
      ['transactions', 'card'],
      ['transactions', 'dashboard', '2026-09'],
      ['transactions', 'investments', '2026-09'],
      ['transactions', 'investments', { mes: '2026-09' }],
      ['transactions', 'reports', 'by-category', { mes: '2026-09' }],
      ['transactions', 'card', 'by-category', { mes: '2026-09' }],
      ['transactions', ['2026-09']],
      ['transactions', null],
      ['accounts', { includeArchived: true }],
    ]) {
      expect(ehChaveDeLista(chave)).toBe(false)
    }
  })
})

describe('rotuloDaLinha', () => {
  it('sem descrição, diz a palavra de cada lado', () => {
    const linha = { description: ' ', occurredOn: '2026-09-12', amountCents: 8490 } as Transaction
    expect(rotuloDaLinha(linha, 'lancamento')).toMatch(/^lançamento sem descrição, 12\/09\/2026, /)
    expect(rotuloDaLinha(linha, 'compra')).toMatch(/^compra sem descrição, 12\/09\/2026, /)
  })
})
