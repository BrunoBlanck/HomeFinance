import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, RouterProvider } from '@tanstack/react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createAppRouter } from '@/app/router'
import { ALIMENTACAO, ApiFalsa, compra, json, LAZER, MERCADO } from '../fixtures'

function montar(api: ApiFalsa, caminho = '/cartao?mes=2026-09') {
  vi.stubGlobal('fetch', api.fetch)
  const router = createAppRouter(createMemoryHistory({ initialEntries: [caminho] }))
  // O mesmo `staleTime` do app: sem ele, voltar a uma tela releria sozinho e
  // esconderia uma invalidação esquecida.
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: 30_000 } },
  })
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  return router
}

const COMPRAS = [
  compra('a', { categoryId: MERCADO, categoryName: 'Mercado', amountCents: 6000 }),
  compra('b', { categoryId: LAZER, categoryName: 'Lazer', amountCents: 3000 }),
  compra('c', { amountCents: 1000 }),
]

const texto = (elemento: HTMLElement) => (elemento.textContent ?? '').replace(/\u00a0/g, ' ')

afterEach(() => vi.unstubAllGlobals())

describe('CardReportScreen', () => {
  it('título, foco, resumo, caption e os destinos dos links', async () => {
    montar(new ApiFalsa(COMPRAS))

    const titulo = await screen.findByRole('heading', { level: 1, name: 'Gastos no cartão' })
    expect(titulo).toHaveFocus()
    expect(document.title).toBe('Gastos no cartão · HomeFinance')

    const tabela = await screen.findByRole('table', {
      name: 'Gastos no cartão por categoria em setembro de 2026',
    })
    expect(within(tabela).getByRole('columnheader', { name: 'Compras' })).toBeInTheDocument()
    expect(screen.getByText(/em 3 compras/)).toBeInTheDocument()

    const destino = (nome: string) => {
      const url = new URL(
        screen.getByRole('link', { name: nome }).getAttribute('href') ?? '',
        'https://app.invalido',
      )
      return [url.pathname, Object.fromEntries(url.searchParams)]
    }
    expect(destino('Ver todas as compras')).toEqual(['/cartao/compras', { mes: '2026-09' }])
    expect(destino('Ver as compras de Alimentação em setembro')).toEqual([
      '/cartao/compras',
      { mes: '2026-09', categoria: ALIMENTACAO },
    ])
    expect(destino('Categorizar as compras sem categoria de setembro')).toEqual([
      '/cartao/compras',
      { mes: '2026-09', semCategoria: '1' },
    ])
  })

  it('créditos ficam fora da tabela e não mudam o total', async () => {
    const api = new ApiFalsa(COMPRAS)
    api.creditos = { totalCents: 12_000, count: 2 }
    montar(api)

    const termo = await screen.findByText('Créditos no cartão')
    expect(termo.closest('table')).toBeNull()
    const linha = termo.closest('dl') as HTMLElement
    expect(texto(linha)).toContain(
      '2 lançamentos · estornos e pagamentos recebidos. Não diminuem o total.',
    )
    expect(texto(linha)).toContain('R$ 120,00')
    expect(texto(linha)).not.toMatch(/[+−-]R\$/)
    expect(texto(screen.getByRole('row', { name: /^Total/ }))).toContain('100,00')
  })

  it('um crédito só: a frase vai para o singular', async () => {
    const api = new ApiFalsa(COMPRAS)
    api.creditos = { totalCents: 500, count: 1 }
    montar(api)
    expect(
      await screen.findByText('1 lançamento · estorno ou pagamento recebido. Não diminui o total.'),
    ).toBeInTheDocument()
  })

  it('mês sem compras: vazio com saída para a fatura, e o crédito continua', async () => {
    const api = new ApiFalsa()
    api.creditos = { totalCents: 500, count: 1 }
    const router = montar(api)

    expect(
      await screen.findByText('Nenhuma compra no cartão em setembro de 2026.'),
    ).toBeInTheDocument()
    expect(screen.getByText('Créditos no cartão')).toBeInTheDocument()
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Ver todas as compras' })).not.toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Importar fatura' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/importar'))
    expect(router.state.location.state.origemDaImportacao).toBe('fatura')
    expect(router.state.location.searchStr).not.toContain('fatura')
  })

  it('sem crédito não há linha, e sem pendência não há botão', async () => {
    montar(new ApiFalsa(COMPRAS.slice(0, 2)))
    await screen.findByRole('table')
    expect(screen.queryByText('Créditos no cartão')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Categorizar automaticamente' }),
    ).not.toBeInTheDocument()
  })

  it('carregando: o link já funciona, sem botão nem créditos', async () => {
    const api = new ApiFalsa(COMPRAS)
    api.desvio = (p) => (p.caminho.startsWith('/card/') ? new Promise(() => {}) : undefined)
    montar(api)
    expect(await screen.findByRole('link', { name: 'Ver todas as compras' })).toBeInTheDocument()
    expect(screen.getByText(/^Carregando gastos no cartão/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Categorizar/ })).not.toBeInTheDocument()
  })

  it.each([
    ['500', () => json(500, { error: { code: 'INTERNAL' } })],
    [
      'eco de outro mês',
      () =>
        json(200, {
          month: '2026-01',
          totalCents: 0,
          count: 0,
          items: [],
          credits: { totalCents: 0, count: 0 },
        }),
    ],
  ])('erro (%s): alerta no lugar do painel, e tentar de novo recupera', async (_nome, resposta) => {
    const api = new ApiFalsa(COMPRAS)
    api.desvio = (p) => (p.caminho.startsWith('/card/') ? resposta() : undefined)
    montar(api)
    expect(
      await screen.findByText('Não foi possível carregar os gastos no cartão.'),
    ).toBeInTheDocument()
    expect(screen.queryByRole('table')).not.toBeInTheDocument()

    api.desvio = undefined
    await userEvent.click(screen.getByRole('button', { name: 'Tentar de novo' }))
    expect(await screen.findByRole('table')).toBeInTheDocument()
  })

  it('troca de mês: o quadro anterior fica, apagado e com o nome do mês DELE', async () => {
    const api = new ApiFalsa([
      ...COMPRAS,
      compra('d', { competenceMonth: '2026-10', categoryId: LAZER, categoryName: 'Lazer' }),
    ])
    const router = montar(api)
    await screen.findByRole('table')

    let liberar = () => {}
    const espera = new Promise<void>((resolve) => {
      liberar = resolve
    })
    api.desvio = (p) =>
      p.busca.get('month') === '2026-10' && p.caminho.startsWith('/card/')
        ? espera.then(() => undefined as unknown as Response)
        : undefined
    void router.navigate({ to: '/cartao', search: { mes: '2026-10' } })

    await screen.findByText(/no cartão em outubro\.$/)
    const antiga = screen.getByRole('table', { name: /em setembro de 2026$/ })
    expect(antiga.closest('[aria-busy="true"]')).not.toBeNull()

    liberar()
    expect(await screen.findByRole('table', { name: /em outubro de 2026$/ })).toBeInTheDocument()
    expect(screen.getByText(/em 1 compra$/)).toBeInTheDocument()
  })

  it('categorizar automaticamente relê o relatório, e o foco não se perde com o botão', async () => {
    const api = new ApiFalsa(COMPRAS)
    montar(api)
    await userEvent.click(
      await screen.findByRole('button', { name: 'Categorizar automaticamente' }),
    )
    await userEvent.click(await screen.findByRole('button', { name: 'Categorizar 1 compra' }))

    expect(await screen.findByText('1 compra categorizada.')).toBeInTheDocument()
    await waitFor(() =>
      expect(screen.queryByRole('link', { name: /sem categoria/ })).not.toBeInTheDocument(),
    )
    expect(api.de('POST', '/card/transactions/auto-categorize').map((p) => p.corpo)).toEqual([
      { month: '2026-09', dryRun: true },
      { month: '2026-09', dryRun: false },
    ])
    await waitFor(() => expect(screen.getByRole('heading', { level: 1 })).toHaveFocus())
  })
})
