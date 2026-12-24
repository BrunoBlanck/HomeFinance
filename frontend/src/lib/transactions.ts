import { apiRequest } from '@/api/client'
import type { Transaction, UpdateTransactionCategoryInput } from '@/api/types'
import type { AlvoDoLancamento } from './alvo'
import { dataCompleta } from './civil'
import { formatarDinheiro } from './money'

/** O que a movimentação e o cartão compartilham sobre UM lançamento.
 *
 *  Mora em `lib/` porque duas features dependem disto e import entre features é
 *  proibido (`AGENTS.md`). Só entra aqui o que trata um lançamento **por id**
 *  (`/transactions/{id}` serve aos dois lados, spec 0011 §2.1) ou o que é regra
 *  comum de apresentação e de cache. Listar, somar e categorizar em lote têm
 *  rota própria de cada lado e moram na feature de cada um. */

// --------------------------------------------------------------- rotas por id

/** Troca a categoria de UM lançamento, de qualquer lado.
 *
 *  O servidor recusa perna de transferência e pagamento de fatura (422
 *  `fields.id`), categoria arquivada ou de natureza trocada (422
 *  `fields.categoryId`) e categoria de outra casa (404, igual ao inexistente). */
export function updateTransactionCategory(id: string, input: UpdateTransactionCategoryInput) {
  return apiRequest<Transaction>(`/transactions/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: input,
  })
}

/** Exclusão lógica, de qualquer lado. Em transferência e em pagamento de fatura
 *  o backend apaga o **par inteiro** (ADR-016) — a tela precisa ter dito isso em
 *  texto antes de chamar. */
export function deleteTransaction(id: string) {
  return apiRequest<void>(`/transactions/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

// --------------------------------------------------------------------- cache

/** O começo da chave de cada LISTA de lançamentos. A fábrica de cada feature
 *  acrescenta **um** segmento, o objeto de filtro:
 *  `[...PREFIXO_DA_LISTA.compra, { mes, … }]`.
 *
 *  Tudo mora sob `['transactions']` de propósito (ADR-027): corrigir, excluir ou
 *  parear em qualquer tela invalida esse prefixo e relê os dois lados. */
export const PREFIXO_DA_LISTA = {
  lancamento: ['transactions'],
  compra: ['transactions', 'card'],
} as const satisfies Record<AlvoDoLancamento, readonly string[]>

/** `true` só para a chave de uma lista paginada de `Transaction`, de qualquer
 *  um dos dois lados.
 *
 *  O critério é a FORMA da chave: um dos prefixos acima e, por último, o
 *  **objeto** de filtro. É ele que separa a lista do painel, dos relatórios e de
 *  `/investimentos`, que penduram strings nessa posição — e a última também é
 *  `InfiniteData` com `items`, então olhar o formato do dado não bastaria.
 *
 *  Array é recusado explicitamente porque `typeof [] === 'object'`. */
export function ehChaveDeLista(chave: readonly unknown[]): boolean {
  const filtro = chave.at(-1)
  if (typeof filtro !== 'object' || filtro === null || Array.isArray(filtro)) return false
  return Object.values(PREFIXO_DA_LISTA).some(
    (prefixo) =>
      chave.length === prefixo.length + 1 &&
      prefixo.every((segmento, indice) => chave[indice] === segmento),
  )
}

// ---------------------------------------------------------------------- copy

/** Nome da linha para o leitor de tela: descrição, data e valor.
 *
 *  Nunca só "Excluir" ou "Sem categoria": numa tabela de 50 linhas, cinquenta
 *  botões com o mesmo nome deixam quem navega por lista de controles sem saber
 *  qual é qual — e aqui errar a linha apaga dinheiro. */
export function rotuloDaLinha(linha: Transaction, alvo: AlvoDoLancamento): string {
  const descricao =
    linha.description.trim() || `${alvo === 'compra' ? 'compra' : 'lançamento'} sem descrição`
  const valor = formatarDinheiro(Math.abs(linha.amountCents))
  return `${descricao}, ${dataCompleta(linha.occurredOn)}, ${valor}`
}
