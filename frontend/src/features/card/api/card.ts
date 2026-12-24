import { infiniteQueryOptions, keepPreviousData, queryOptions } from '@tanstack/react-query'
import { apiRequest, EchoMismatchError } from '@/api/client'
import type {
  AutoCategorizeRequest,
  AutoCategorizeResult,
  CardCategoryReport,
  CardTransactionList,
} from '@/api/types'
import { PREFIXO_DA_LISTA } from '@/lib/transactions'

/** Chamadas do lado do cartão (spec 0011 §2.2). Corrigir e excluir uma compra
 *  são rotas por id, comuns aos dois lados, e moram em `lib/transactions.ts`. */

// ------------------------------------------------------------- relatório

/** Sob `['transactions']`, como a lista: toda mutação de lançamento já invalida
 *  esse prefixo, e o relatório se atualiza junto (ADR-027). O terceiro segmento
 *  é texto, e é o que impede `ehChaveDeLista` de tomá-lo por uma lista. */
export const cardReportQueryKey = (mes: string) =>
  [...PREFIXO_DA_LISTA.compra, 'by-category', { mes }] as const

/** `keepPreviousData`: trocar de mês mantém o quadro anterior, apagado, até o
 *  novo chegar. Skeleton só na primeira carga. */
export function cardReportQueryOptions(mes: string) {
  return queryOptions({
    queryKey: cardReportQueryKey(mes),
    queryFn: async ({ signal }) => {
      const busca = new URLSearchParams({ month: mes })
      const dados = await apiRequest<CardCategoryReport>(
        `/card/reports/by-category?${busca.toString()}`,
        { signal },
      )
      // O mês está escrito ao lado dos números: eco divergente é erro.
      if (dados.month !== mes) throw new EchoMismatchError()
      return dados
    },
    placeholderData: keepPreviousData,
    retry: false,
  })
}

// ----------------------------------------------------------------- lista

export type FiltroDeCompras = {
  /** `AAAA-MM`, mês de competência. */
  mes: string
  /** Grupo traz as subcategorias junto; quem expande é o servidor. */
  categoriaId?: string | undefined
  /** Só as compras sem categoria. Não convive com `categoriaId` (400). */
  semCategoria?: boolean | undefined
}

/** O default do contrato, escrito aqui porque o rótulo do botão o promete. */
export const POR_PAGINA = 50

/** Um único objeto depois do prefixo: é essa forma que o editor de categoria
 *  reconhece para trocar a linha no cache (`ehChaveDeLista`). O filtro inteiro
 *  está na chave, então trocá-lo descarta o cursor. */
export const cardPurchasesQueryKey = (filtro: FiltroDeCompras) =>
  [
    ...PREFIXO_DA_LISTA.compra,
    {
      mes: filtro.mes,
      categoriaId: filtro.categoriaId ?? null,
      semCategoria: filtro.semCategoria ?? false,
    },
  ] as const

/** Compras do mês, paginadas por cursor. `kind` fica de fora: ausente é
 *  `expense`, e esta entrega não lista créditos (spec 0011 §12.6). */
export function cardPurchasesInfiniteQueryOptions(filtro: FiltroDeCompras) {
  return infiniteQueryOptions({
    queryKey: cardPurchasesQueryKey(filtro),
    queryFn: ({ pageParam, signal }) => {
      const busca = new URLSearchParams({ month: filtro.mes, limit: String(POR_PAGINA) })
      if (filtro.categoriaId) busca.set('categoryId', filtro.categoriaId)
      else if (filtro.semCategoria) busca.set('uncategorized', 'true')
      if (pageParam) busca.set('cursor', pageParam)
      return apiRequest<CardTransactionList>(`/card/transactions?${busca.toString()}`, { signal })
    },
    initialPageParam: null as string | null,
    getNextPageParam: (ultima) => ultima.nextCursor,
    retry: false,
  })
}

// ------------------------------------------------------------ categorizar

/** Categorização automática do mês, só do cartão. A cota (60/h por casa) é a
 *  mesma da rota da movimentação. */
export function autoCategorizeCard(body: AutoCategorizeRequest) {
  return apiRequest<AutoCategorizeResult>('/card/transactions/auto-categorize', {
    method: 'POST',
    body,
  })
}
