import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { Transaction } from '@/api/types'
import type { AlvoDoLancamento } from '@/lib/alvo'
import { ExcluirLancamentoDialog } from './ExcluirLancamentoDialog'

const COMPRA = {
  id: 'tx-1',
  kind: 'expense',
  cardPayment: false,
  accountName: 'Cartão Nubank',
  description: 'Mercado Central',
  amountCents: 8490,
  occurredOn: '2026-09-12',
} as Transaction

function abrir(linha: Transaction, alvo: AlvoDoLancamento) {
  render(
    <ExcluirLancamentoDialog
      lancamento={linha}
      alvo={alvo}
      onCancel={() => {}}
      onConfirm={() => {}}
      excluindo={false}
    />,
  )
  return screen.getByRole('dialog')
}

/** Texto ratificado em docs/DESIGN.md, spec 0011 (c) e (f). */
describe('ExcluirLancamentoDialog', () => {
  it('no cartão fala em compra e na dívida', () => {
    const dialogo = abrir(COMPRA, 'compra')
    expect(dialogo).toHaveAccessibleName('Excluir esta compra?')
    expect(dialogo).toHaveAccessibleDescription(
      /^Mercado Central · 12\/09\/2026 · R\$\s84,90 · Cartão Nubank A compra sai da lista e dos gastos do mês, e a dívida do cartão é recalculada\.$/,
    )
    expect(screen.getByRole('button', { name: 'Excluir compra' })).toBeInTheDocument()
  })

  it('no pagamento de fatura, a volta da dívida faz parte da descrição do diálogo', () => {
    const dialogo = abrir(
      {
        ...COMPRA,
        kind: 'transfer_out',
        cardPayment: true,
        accountName: 'Nubank',
        amountCents: 285_982,
      },
      'lancamento',
    )
    expect(dialogo).toHaveAccessibleName('Excluir este pagamento de fatura?')
    expect(dialogo).toHaveAccessibleDescription(
      /A entrada no cartão também é apagada: a dívida do cartão volta a subir R\$\s2\.859,82\.$/,
    )
    expect(screen.getByRole('button', { name: 'Excluir pagamento' })).toBeInTheDocument()
  })

  it('a transferência comum continua dizendo que apaga as duas pernas', () => {
    abrir({ ...COMPRA, kind: 'transfer_out' }, 'lancamento')
    expect(screen.getByRole('button', { name: 'Excluir as duas pernas' })).toBeInTheDocument()
  })
})
