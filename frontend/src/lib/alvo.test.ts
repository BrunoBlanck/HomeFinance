import { describe, expect, it } from 'vitest'
import { PALAVRAS_DO_ALVO } from './alvo'

const { lancamento, compra } = PALAVRAS_DO_ALVO

describe('PALAVRAS_DO_ALVO — movimentação', () => {
  it('conta só os outros e concorda em número', () => {
    expect(lancamento.outros(0, 'setembro')).toBe(
      'nenhum outro lançamento de setembro categorizado.',
    )
    expect(lancamento.outros(1, 'setembro')).toBe('mais 1 lançamento de setembro categorizado.')
    expect(lancamento.outros(7, 'setembro')).toBe('mais 7 lançamentos de setembro categorizados.')
  })

  it('o toast do diálogo concorda com o número', () => {
    expect(lancamento.toastDoDialogo(0)).toBe(
      'Nada foi categorizado — os lançamentos já tinham categoria.',
    )
    expect(lancamento.toastDoDialogo(1)).toBe('1 lançamento categorizado.')
    expect(lancamento.toastDoDialogo(12)).toBe('12 lançamentos categorizados.')
  })
})

/** Texto ratificado em docs/DESIGN.md, spec 0011 (d). */
describe('PALAVRAS_DO_ALVO — cartão', () => {
  it('concorda no feminino, no singular e no plural', () => {
    expect(compra.rotuloDeCategorizar(1)).toBe('Categorizar 1 compra')
    expect(compra.rotuloDeCategorizar(12)).toBe('Categorizar 12 compras')
    expect(compra.verOMotivo(1)).toBe('Ver a compra e o motivo')
    expect(compra.verOMotivo(18)).toBe('Ver as 18 compras e o motivo')
    expect(compra.toastDoDialogo(0)).toBe('Nada foi categorizado — as compras já tinham categoria.')
    expect(compra.toastDoDialogo(1)).toBe('1 compra categorizada.')
    expect(compra.toastDoDialogo(12)).toBe('12 compras categorizadas.')
    expect(compra.outros(0, 'setembro')).toBe('nenhuma outra compra de setembro categorizada.')
    expect(compra.outros(1, 'setembro')).toBe('mais 1 compra de setembro categorizada.')
    expect(compra.outros(7, 'setembro')).toBe('mais 7 compras de setembro categorizadas.')
    expect(compra.descricaoDoVazio(0)).toBe('Todas as compras deste mês já têm categoria.')
    expect(compra.descricaoDoVazio(1)).toContain('desta compra. ')
    expect(compra.descricaoDoVazio(18)).toContain('destas 18 compras. ')
  })

  it('a falha parcial diz o que ficou, e manda a Gastos no cartão', () => {
    const base = { palavra: 'uber', nome: 'Lazer' }
    const nova = { ...base, trocando: false, nomeAnterior: null }
    const troca = { ...base, trocando: true, nomeAnterior: 'Transporte' }
    expect(compra.falhaNaLinha(nova)).toBe(
      '«uber» adicionada a Lazer, mas a compra não foi categorizada. Tente de novo.',
    )
    expect(compra.falhaNaLinha(troca)).toBe(
      '«uber» adicionada a Lazer, mas a compra continua em Transporte. Tente de novo.',
    )
    expect(compra.falhaNoMes(nova)).toBe(
      '«uber» adicionada e compra categorizada, mas as outras do mês não foram — use Categorizar automaticamente em Gastos no cartão.',
    )
    expect(compra.falhaNoMes(troca)).toBe(
      '«uber» adicionada e categoria trocada para Lazer, mas as outras do mês não foram categorizadas — use Categorizar automaticamente em Gastos no cartão.',
    )
  })

  it('nenhuma frase do cartão fala em lançamento', () => {
    const falha = { palavra: 'p', nome: 'N', trocando: false, nomeAnterior: null }
    const frases = [
      compra.descricaoDoDialogo('Setembro de 2026'),
      compra.tituloDoVazio,
      compra.captionSemCategoria,
      compra.dicaDaFicha('p', 'N', 'setembro'),
      compra.categorizado('N'),
      ...[0, 1, 2].flatMap((n) => [
        compra.rotuloDeCategorizar(n),
        compra.descricaoDoVazio(n),
        compra.verOMotivo(n),
        compra.toastDoDialogo(n),
        compra.outros(n, 'setembro'),
      ]),
      compra.falhaNaLinha(falha),
      compra.falhaNoMes(falha),
    ]
    for (const frase of frases) expect(frase).not.toMatch(/lançamento/i)
  })
})
