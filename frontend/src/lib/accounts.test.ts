import { describe, expect, it } from 'vitest'
import { type Account, cartoesDeCredito, contasDeMovimentacao, TIPOS_DE_CONTA } from './accounts'

describe('os dois lados das contas (spec 0011)', () => {
  it('todo tipo cai em exatamente um lado, na ordem recebida', () => {
    const contas = TIPOS_DE_CONTA.map((kind) => ({ id: kind, kind })) as unknown as Account[]
    expect(cartoesDeCredito(contas).map((conta) => conta.id)).toEqual(['credit_card'])
    expect(contasDeMovimentacao(contas).map((conta) => conta.id)).toEqual(
      TIPOS_DE_CONTA.filter((kind) => kind !== 'credit_card'),
    )
  })
})
