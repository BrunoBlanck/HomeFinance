import type {
  CardCategoryReport,
  CardTransactionList,
  Category,
  CategoryReportGroup,
  CategoryTree,
  Transaction,
} from '@/api/types'

/** Um servidor de mentira para os testes das telas do cartão: guarda as compras
 *  e deriva delas o relatório e a lista, como o de verdade. É isso que permite
 *  provar que corrigir, excluir e categorizar refletem nas duas telas. */

export const ALIMENTACAO = '0199a0f1-7c3e-7a2b-9f41-2f6f1c9a8d01'
export const MERCADO = '0199a0f1-7c3e-7a2b-9f41-2f6f1c9a8d02'
export const LAZER = '0199a0f1-7c3e-7a2b-9f41-2f6f1c9a8d03'

const SESSAO = {
  user: { id: 'u', name: 'Ana', email: 'ana@example.com', emailVerifiedAt: '2026-09-09T12:00:00Z' },
  household: { id: 'h', name: 'Casa', role: 'owner', timezone: 'America/Sao_Paulo' },
  households: [],
}

function categoria(id: string, name: string, children: Category[] = []): Category {
  return {
    id,
    name,
    kind: 'expense',
    parentId: null,
    keywords: [],
    archivedAt: null,
    children,
  } as unknown as Category
}

const ARVORE = {
  expense: [
    categoria(ALIMENTACAO, 'Alimentação', [categoria(MERCADO, 'Mercado')]),
    categoria(LAZER, 'Lazer'),
  ],
  income: [],
  investment: [],
  redemption: [],
} as unknown as CategoryTree

const NOMES: Record<string, string> = { [MERCADO]: 'Mercado', [LAZER]: 'Lazer' }

export function compra(id: string, extra: Partial<Transaction> = {}): Transaction {
  return {
    id,
    kind: 'expense',
    cardPayment: false,
    accountId: 'cartao',
    accountName: 'Cartão Nubank',
    categoryId: null,
    categoryName: null,
    amountCents: 1000,
    description: `Compra ${id}`,
    occurredOn: '2026-09-12',
    competenceMonth: '2026-09',
    transferGroupId: null,
    ...extra,
  } as Transaction
}

export function json(status: number, corpo: unknown): Response {
  return new Response(status === 204 ? null : JSON.stringify(corpo), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

export type Pedido = { metodo: string; caminho: string; busca: URLSearchParams; corpo: unknown }

export class ApiFalsa {
  compras: Transaction[]
  creditos = { totalCents: 0, count: 0 }
  pedidos: Pedido[] = []
  /** Responde antes do comportamento padrão; `undefined` deixa passar. */
  desvio: ((pedido: Pedido) => Response | Promise<Response> | undefined) | undefined

  constructor(compras: Transaction[] = []) {
    this.compras = compras
  }

  fetch = async (entrada: string, init?: RequestInit): Promise<Response> => {
    const url = new URL(String(entrada), 'https://app.invalido')
    const pedido: Pedido = {
      metodo: init?.method ?? 'GET',
      caminho: url.pathname.replace('/api/v1', ''),
      busca: url.searchParams,
      corpo: typeof init?.body === 'string' ? JSON.parse(init.body) : undefined,
    }
    this.pedidos.push(pedido)
    return (await this.desvio?.(pedido)) ?? this.responder(pedido)
  }

  de(metodo: string, caminho: string): Pedido[] {
    return this.pedidos.filter((p) => p.metodo === metodo && p.caminho === caminho)
  }

  private responder({ metodo, caminho, busca, corpo }: Pedido): Response {
    if (caminho === '/me') return json(200, SESSAO)
    if (caminho === '/categories') return json(200, ARVORE)
    if (caminho === '/accounts') return json(200, { items: [], totalBalanceCents: 0 })
    if (caminho === '/card/reports/by-category') {
      return json(200, this.relatorio(busca.get('month') ?? ''))
    }
    if (caminho === '/card/transactions') return json(200, this.lista(busca))
    if (caminho === '/card/transactions/auto-categorize') {
      const { month, dryRun } = corpo as { month: string; dryRun: boolean }
      const alvos = this.doMes(month).filter((c) => c.categoryId === null)
      if (!dryRun) for (const alvo of alvos) this.marcar(alvo.id, LAZER)
      return json(200, {
        month,
        categorized: alvos.length,
        unmatched: 0,
        items: [],
        unmatchedItems: [],
      })
    }
    const id = /^\/transactions\/([^/]+)$/.exec(caminho)?.[1]
    if (id && metodo === 'PATCH') {
      return json(200, this.marcar(id, (corpo as { categoryId: string }).categoryId))
    }
    if (id && metodo === 'DELETE') {
      this.compras = this.compras.filter((c) => c.id !== id)
      return json(204, null)
    }
    throw new Error(`rota não declarada no teste: ${metodo} ${caminho}`)
  }

  private doMes(mes: string): Transaction[] {
    return this.compras.filter((c) => c.competenceMonth === mes)
  }

  private marcar(id: string, categoryId: string): Transaction | undefined {
    this.compras = this.compras.map((c) =>
      c.id === id ? { ...c, categoryId, categoryName: NOMES[categoryId] ?? null } : c,
    )
    return this.compras.find((c) => c.id === id)
  }

  private lista(busca: URLSearchParams): CardTransactionList {
    const categoryId = busca.get('categoryId')
    const doFiltro = this.doMes(busca.get('month') ?? '').filter((c) => {
      if (busca.get('uncategorized') === 'true') return c.categoryId === null
      if (categoryId === ALIMENTACAO) return c.categoryId === MERCADO
      return categoryId === null || c.categoryId === categoryId
    })
    const inicio = Number(busca.get('cursor') ?? 0)
    const fim = inicio + Number(busca.get('limit'))
    return {
      items: doFiltro.slice(inicio, fim),
      nextCursor: fim < doFiltro.length ? String(fim) : null,
      summary: { totalCents: soma(doFiltro), count: doFiltro.length },
    }
  }

  private relatorio(mes: string): CardCategoryReport {
    const compras = this.doMes(mes)
    const totalCents = soma(compras)
    const items = [ALIMENTACAO, LAZER, null].flatMap((id): CategoryReportGroup[] => {
      const folha = id === ALIMENTACAO ? MERCADO : id
      const linhas = compras.filter((c) => c.categoryId === folha)
      if (linhas.length === 0) return []
      const numeros = {
        totalCents: soma(linhas),
        count: linhas.length,
        shareBp: Math.round((soma(linhas) * 10_000) / totalCents),
      }
      const comFilha = id === ALIMENTACAO
      return [
        {
          bucket: id === null ? 'uncategorized' : 'category',
          categoryId: id,
          name: id === null ? null : comFilha ? 'Alimentação' : 'Lazer',
          archivedAt: null,
          ...numeros,
          directCents: comFilha ? 0 : numeros.totalCents,
          directCount: comFilha ? 0 : numeros.count,
          directShareBp: comFilha ? 0 : numeros.shareBp,
          children: comFilha
            ? [{ categoryId: MERCADO, name: 'Mercado', archivedAt: null, ...numeros }]
            : [],
        },
      ]
    })
    return { month: mes, totalCents, count: compras.length, items, credits: this.creditos }
  }
}

function soma(compras: readonly Transaction[]): number {
  return compras.reduce((total, c) => total + c.amountCents, 0)
}
