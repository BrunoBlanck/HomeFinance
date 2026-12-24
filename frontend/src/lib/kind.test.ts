import { describe, expect, it } from 'vitest'
import { ehPagamentoDeFatura, ehTransferenciaNeutra } from './kind'

describe('pagamento de fatura', () => {
  it('não é transferência neutra, embora o kind seja transfer_out', () => {
    const pagamento = { kind: 'transfer_out', cardPayment: true } as const
    expect(ehPagamentoDeFatura(pagamento)).toBe(true)
    expect(ehTransferenciaNeutra(pagamento)).toBe(false)
  })

  it('a perna comum é neutra, e a despesa não é transferência', () => {
    expect(ehTransferenciaNeutra({ kind: 'transfer_out', cardPayment: false })).toBe(true)
    expect(ehTransferenciaNeutra({ kind: 'transfer_in', cardPayment: false })).toBe(true)
    expect(ehTransferenciaNeutra({ kind: 'expense', cardPayment: false })).toBe(false)
  })
})
