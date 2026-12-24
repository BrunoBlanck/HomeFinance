import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import type { CategoryTree, Transaction } from '@/api/types'
import { AutoCategorizeDialog } from '@/components/AutoCategorizeDialog/AutoCategorizeDialog'
import { ToastProvider } from '@/components/Toast/Toast'
import { categoriasQueryKey } from '@/lib/categories'
import { PREFIXO_DA_LISTA } from '@/lib/transactions'
import { EditorDeCategoria } from './AtalhoDeCategoria'

/** O editor e o diálogo do lado do CARTÃO, sem tela: o que se prova é o contrato
 *  das props — a rota de categorização é a que a tela deu, as palavras são de
 *  compra e a lista do cartão em cache recebe a linha nova. O comportamento comum
 *  está em `AtalhoDeCategoria.test.tsx`. */

const COMPRA = {
  id: 'tx-1',
  kind: 'expense',
  cardPayment: false,
  categoryId: null,
  categoryName: null,
  accountName: 'Cartão Nubank',
  description: 'Mercado Central',
  amountCents: 8490,
  occurredOn: '2026-09-12',
} as Transaction

const ALIMENTACAO = {
  id: 'cat-1',
  name: 'Alimentação',
  kind: 'expense',
  keywords: [],
  children: [],
}
const ARVORE = {
  expense: [ALIMENTACAO],
  income: [],
  investment: [],
  redemption: [],
} as unknown as CategoryTree

const CHAVE = [...PREFIXO_DA_LISTA.compra, { mes: '2026-09' }]

function montar(no: React.ReactNode) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
  })
  queryClient.setQueryData(categoriasQueryKey(false), ARVORE)
  queryClient.setQueryData(CHAVE, { pages: [{ items: [COMPRA] }], pageParams: [null] })
  const rota = createRootRoute({ component: () => <ToastProvider>{no}</ToastProvider> })
  const router = createRouter({ routeTree: rota, history: createMemoryHistory() })
  render(
    <QueryClientProvider client={queryClient}>
      {/* biome-ignore lint/suspicious/noExplicitAny: roteador mínimo, fora do registro do app */}
      <RouterProvider router={router as any} />
    </QueryClientProvider>,
  )
  return queryClient
}

afterEach(() => vi.unstubAllGlobals())

it('com palavra-chave, chama a rota recebida e fala em compra', async () => {
  const fetchMock = vi.fn(async (url: string) => {
    const corpo = String(url).includes('/categories/')
      ? ALIMENTACAO
      : { ...COMPRA, categoryId: 'cat-1', categoryName: 'Alimentação' }
    return new Response(JSON.stringify(corpo), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    })
  })
  vi.stubGlobal('fetch', fetchMock)
  const autoCategorizar = vi.fn(async () => ({
    month: '2026-09',
    categorized: 7,
    unmatched: 0,
    items: [],
    unmatchedItems: [],
  }))
  const onGravado = vi.fn()
  montar(
    <EditorDeCategoria
      linha={COMPRA}
      mes="2026-09"
      alvo="compra"
      autoCategorizar={autoCategorizar}
      onCancelar={() => {}}
      onGravado={onGravado}
    />,
  )
  const user = userEvent.setup()

  await user.selectOptions(await screen.findByLabelText(/^Categoria de Mercado/), 'cat-1')
  await user.click(screen.getByRole('button', { name: 'Reconhecer por «mercado»' }))
  expect(screen.getByText(/vale para as outras compras no cartão sem categoria/)).toBeVisible()
  await user.click(screen.getByRole('button', { name: /^Categorizar e reconhecer/ }))

  expect(
    await screen.findByText(
      '«mercado» adicionada a Alimentação · mais 7 compras de setembro categorizadas.',
    ),
  ).toBeInTheDocument()
  expect(autoCategorizar).toHaveBeenCalledWith({ month: '2026-09', dryRun: false })
  expect(fetchMock.mock.calls.some(([url]) => String(url).includes('auto-categorize'))).toBe(false)
  await waitFor(() => expect(onGravado).toHaveBeenCalledOnce())
})

it('só esta compra: a lista do cartão em cache recebe a linha', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn(
      async () =>
        new Response(
          JSON.stringify({ ...COMPRA, categoryId: 'cat-1', categoryName: 'Alimentação' }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        ),
    ),
  )
  const queryClient = montar(
    <EditorDeCategoria
      linha={COMPRA}
      mes="2026-09"
      alvo="compra"
      autoCategorizar={vi.fn()}
      onCancelar={() => {}}
      onGravado={() => {}}
    />,
  )
  const user = userEvent.setup()
  await user.selectOptions(await screen.findByLabelText(/^Categoria de Mercado/), 'cat-1')
  await user.click(screen.getByRole('button', { name: 'Categorizar' }))

  expect(await screen.findByText('Compra categorizada como Alimentação.')).toBeInTheDocument()
  const lista = queryClient.getQueryData<{ pages: { items: Transaction[] }[] }>(CHAVE)
  expect(lista?.pages[0]?.items[0]?.categoryName).toBe('Alimentação')
})

it('o diálogo pede a prévia à rota recebida e confirma em compras', async () => {
  const autoCategorizar = vi.fn(async () => ({
    month: '2026-09',
    categorized: 12,
    unmatched: 0,
    items: [],
    unmatchedItems: [],
  }))
  montar(
    <AutoCategorizeDialog
      open
      mes="2026-09"
      alvo="compra"
      autoCategorizar={autoCategorizar}
      onClose={() => {}}
    />,
  )
  const dialogo = await screen.findByRole('dialog')
  expect(
    await within(dialogo).findByRole('button', { name: 'Categorizar 12 compras' }),
  ).toBeInTheDocument()
  expect(dialogo).toHaveAccessibleDescription(/às compras no cartão sem categoria/)
  expect(autoCategorizar).toHaveBeenCalledWith({ month: '2026-09', dryRun: true })
})
