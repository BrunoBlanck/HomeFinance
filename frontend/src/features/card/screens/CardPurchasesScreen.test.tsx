import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, RouterProvider } from '@tanstack/react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createAppRouter } from '@/app/router'
import { ALIMENTACAO, ApiFalsa, compra, json, LAZER, MERCADO } from '../fixtures'

function montar(api: ApiFalsa, busca = '') {
  vi.stubGlobal('fetch', api.fetch)
  const router = createAppRouter(
    createMemoryHistory({ initialEntries: [`/cartao/compras?mes=2026-09${busca}`] }),
  )
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: 30_000 } },
  })
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  return { router, queryClient }
}

const mercado = { categoryId: MERCADO, categoryName: 'Mercado' }
const LISTA = '/card/transactions'

const botaoExcluir = (id: string) =>
  screen.getByRole('button', { name: new RegExp(`^Excluir Compra ${id},`) })
/** A instância da coluna; a do celular vem depois no DOM. */
const botaoCategoria = (id: string) =>
  screen.getAllByRole('button', {
    name: new RegExp(`(Categorizar|Trocar categoria de) Compra ${id},`),
  })[0] as HTMLElement

async function escolherCategoria(id: string, categoria: string, confirmar: string) {
  await userEvent.click(botaoCategoria(id))
  const seletor = screen.getByLabelText(new RegExp(`^Categoria de Compra ${id}`))
  await within(seletor).findByRole('option', { name: 'Lazer' })
  await userEvent.selectOptions(seletor, categoria)
  await userEvent.click(screen.getByRole('button', { name: confirmar }))
}

afterEach(() => vi.unstubAllGlobals())

describe('CardPurchasesScreen', () => {
  it('agrupa por dia na ordem do servidor, sem subtotal, com valor neutro', async () => {
    const api = new ApiFalsa([
      compra('1', { occurredOn: '2026-09-12', amountCents: 8490 }),
      compra('2', { occurredOn: '2026-09-12', ...mercado }),
      compra('3', { occurredOn: '2026-09-10' }),
    ])
    montar(api)

    const tabela = await screen.findByRole('table', {
      name: 'Compras no cartão em setembro, agrupadas por dia',
    })
    expect(screen.getByRole('heading', { level: 1, name: 'Compras no cartão' })).toHaveFocus()
    expect(document.title).toBe('Compras no cartão · HomeFinance')
    expect(
      within(tabela)
        .getAllByRole('rowheader')
        .map((th) => th.textContent),
    ).toEqual(['sábado, 12 de setembro', 'quinta-feira, 10 de setembro'])
    expect(tabela).not.toHaveTextContent(/negativos|positivos/)
    expect(screen.getByText(/em 3 compras/)).toBeInTheDocument()
    expect(screen.getByText('3 compras — é tudo o que existe no filtro.')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Ver por categoria' })).toHaveAttribute(
      'href',
      '/cartao?mes=2026-09',
    )
    // Nada de parâmetro que o contrato não pediu.
    expect(Object.fromEntries(api.de('GET', LISTA)[0]?.busca ?? [])).toEqual({
      month: '2026-09',
      limit: '50',
    })
  })

  it('o filtro vai ao servidor, mantém o foco e descarta o cursor', async () => {
    const api = new ApiFalsa(
      Array.from({ length: 60 }, (_, i) => compra(String(i), i < 55 ? mercado : {})),
    )
    const { router } = montar(api)
    await userEvent.click(await screen.findByRole('button', { name: 'Carregar mais 10' }))
    await screen.findByText('60 compras — é tudo o que existe no filtro.')

    const seletor = screen.getByLabelText('Categoria')
    await userEvent.selectOptions(seletor, 'Alimentação (grupo inteiro)')
    await screen.findByText('Mostrando 50 de 55 compras')
    expect(router.state.location.search).toEqual({ mes: '2026-09', categoria: ALIMENTACAO })
    expect(Object.fromEntries(api.de('GET', LISTA).at(-1)?.busca ?? [])).toEqual({
      month: '2026-09',
      limit: '50',
      categoryId: ALIMENTACAO,
    })
    expect(seletor).toHaveFocus()
    expect(
      screen.getByRole('table', { name: 'Compras em Alimentação em setembro, agrupadas por dia' }),
    ).toBeInTheDocument()

    await userEvent.selectOptions(seletor, 'Sem categoria')
    await screen.findByText('5 compras — é tudo o que existe no filtro.')
    expect(router.state.location.search).toEqual({ mes: '2026-09', semCategoria: 1 })
    expect(Object.fromEntries(api.de('GET', LISTA).at(-1)?.busca ?? [])).toEqual({
      month: '2026-09',
      limit: '50',
      uncategorized: 'true',
    })

    await userEvent.selectOptions(seletor, 'Todas as categorias')
    await waitFor(() => expect(router.state.location.search).toEqual({ mes: '2026-09' }))
  })

  it('carregar mais: junta o dia partido, anuncia e usa o cursor', async () => {
    const api = new ApiFalsa(Array.from({ length: 80 }, (_, i) => compra(String(i))))
    montar(api)
    expect(await screen.findByText('Mostrando 50 de 80 compras')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Carregar mais 30' }))

    expect(await screen.findByText('Mais 30 compras carregadas. 80 de 80.')).toBeInTheDocument()
    expect(screen.getAllByRole('rowheader')).toHaveLength(1)
    expect(api.de('GET', LISTA).at(-1)?.busca.get('cursor')).toBe('50')
  })

  it('erro ao carregar mais não tira as compras da tela, e tentar de novo recupera', async () => {
    const api = new ApiFalsa(Array.from({ length: 51 }, (_, i) => compra(String(i))))
    api.desvio = (p) => (p.busca.has('cursor') ? json(500, {}) : undefined)
    montar(api)
    await userEvent.click(await screen.findByRole('button', { name: 'Carregar mais 1' }))

    expect(await screen.findByText('Não foi possível carregar mais compras.')).toBeInTheDocument()
    expect(screen.getByText('Compra 0')).toBeInTheDocument()
    expect(screen.queryByText(/carregadas?\./)).not.toBeInTheDocument()

    api.desvio = undefined
    await userEvent.click(screen.getByRole('button', { name: 'Tentar de novo' }))
    expect(await screen.findByText('Mais 1 compra carregada. 51 de 51.')).toBeInTheDocument()
  })

  it('carregar mais não perde o foco: falha, recuperação e última página', async () => {
    const api = new ApiFalsa(Array.from({ length: 120 }, (_, i) => compra(String(i))))
    api.desvio = (p) => (p.busca.has('cursor') ? json(500, {}) : undefined)
    montar(api)
    await userEvent.click(await screen.findByRole('button', { name: 'Carregar mais 50' }))
    const deNovo = await screen.findByRole('button', { name: 'Tentar de novo' })
    await waitFor(() => expect(deNovo).toHaveFocus())
    // Quem repete a falha é a pessoa: a tela não busca página sozinha.
    expect(api.de('GET', LISTA)).toHaveLength(2)

    // Falhar de novo não tira o foco dali.
    await userEvent.click(deNovo)
    await waitFor(() => expect(api.de('GET', LISTA)).toHaveLength(3))
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Tentar de novo' })).not.toHaveAttribute(
        'aria-busy',
      ),
    )
    expect(screen.getByRole('button', { name: 'Tentar de novo' })).toHaveFocus()
    expect(screen.queryByText(/carregadas?\./)).not.toBeInTheDocument()

    api.desvio = undefined
    await userEvent.click(screen.getByRole('button', { name: 'Tentar de novo' }))
    const ultima = await screen.findByRole('button', { name: 'Carregar mais 20' })
    await waitFor(() => expect(ultima).toHaveFocus())

    // Sem próxima página não há botão: o foco fica na contagem, no mesmo lugar.
    await userEvent.click(ultima)
    const contagem = await screen.findByText('120 compras — é tudo o que existe no filtro.')
    await waitFor(() => expect(contagem).toHaveFocus())
  })

  it('a falha ao carregar mais não puxa o foco de quem já foi para outro controle', async () => {
    const api = new ApiFalsa(Array.from({ length: 51 }, (_, i) => compra(String(i))))
    let falhar = () => {}
    api.desvio = (p) =>
      p.busca.has('cursor')
        ? new Promise((resolve) => {
            falhar = () => resolve(json(500, {}))
          })
        : undefined
    montar(api)
    await userEvent.click(await screen.findByRole('button', { name: 'Carregar mais 1' }))
    const seletor = screen.getByLabelText('Categoria')
    seletor.focus()
    falhar()
    await screen.findByRole('button', { name: 'Tentar de novo' })
    expect(seletor).toHaveFocus()
  })

  it('corrigir a categoria muda a linha, a lista e o relatório', async () => {
    const api = new ApiFalsa([compra('1'), compra('2')])
    // O relatório entra no cache ANTES da correção: a volta tem de relê-lo.
    const { router } = montar(api)
    await screen.findByText('Compra 1')
    await userEvent.click(screen.getByRole('link', { name: 'Ver por categoria' }))
    await screen.findByRole('link', { name: /sem categoria de setembro/ })
    void router.navigate({ to: '/cartao/compras', search: { mes: '2026-09' } })
    await screen.findByText('Compra 1')

    await escolherCategoria('1', LAZER, 'Categorizar')
    expect(await screen.findByText('Compra categorizada como Lazer.')).toBeInTheDocument()
    // Pagou uma pendência: o foco vai à próxima.
    await waitFor(() => expect(botaoCategoria('2')).toHaveFocus())

    await userEvent.click(screen.getByRole('link', { name: 'Ver por categoria' }))
    expect(
      await screen.findByRole('link', { name: 'Ver as compras de Lazer em setembro' }),
    ).toBeInTheDocument()
  })

  it('a compra que sai do filtro some, o resumo acompanha e o foco vai ao vizinho', async () => {
    const api = new ApiFalsa([compra('1', mercado), compra('2', mercado), compra('3', mercado)])
    montar(api, `&categoria=${MERCADO}`)
    await screen.findByText('Compra 2')
    await screen.findByRole('option', { name: 'Mercado' })

    await escolherCategoria('2', LAZER, 'Trocar categoria')
    await waitFor(() => expect(screen.queryByText('Compra 2')).not.toBeInTheDocument())
    expect(screen.getByText(/em 2 compras/)).toBeInTheDocument()
    await waitFor(() => expect(botaoCategoria('3')).toHaveFocus())
  })

  it('excluir confirma, relê a lista e as contas, e o foco vai à linha seguinte', async () => {
    const api = new ApiFalsa([compra('1'), compra('2'), compra('3')])
    const { queryClient } = montar(api)
    queryClient.setQueryData(['accounts'], {})
    await screen.findByText('Compra 2')

    await userEvent.click(botaoExcluir('2'))
    const dialogo = screen.getByRole('dialog', { name: 'Excluir esta compra?' })
    expect(dialogo).toHaveAccessibleDescription(/a dívida do cartão é recalculada/)
    await userEvent.click(within(dialogo).getByRole('button', { name: 'Cancelar' }))
    expect(api.de('DELETE', '/transactions/2')).toHaveLength(0)

    await userEvent.click(botaoExcluir('2'))
    await userEvent.click(screen.getByRole('button', { name: 'Excluir compra' }))
    expect(await screen.findByText('Compra excluída.')).toBeInTheDocument()
    expect(queryClient.getQueryState(['accounts'])?.isInvalidated).toBe(true)
    expect(screen.queryByText('Compra 2')).not.toBeInTheDocument()
    expect(screen.getByText(/em 2 compras/)).toBeInTheDocument()
    await waitFor(() => expect(botaoExcluir('3')).toHaveFocus())

    // A última cai na anterior; a única que sobra, no título.
    await userEvent.click(botaoExcluir('3'))
    await userEvent.click(screen.getByRole('button', { name: 'Excluir compra' }))
    await waitFor(() => expect(botaoExcluir('1')).toHaveFocus())
    await userEvent.click(botaoExcluir('1'))
    await userEvent.click(screen.getByRole('button', { name: 'Excluir compra' }))
    await waitFor(() => expect(screen.getByRole('heading', { level: 1 })).toHaveFocus())
    expect(screen.getByText('Nenhuma compra no cartão em setembro.')).toBeInTheDocument()
  })

  it('erro ao excluir fica no diálogo, que continua aberto', async () => {
    const api = new ApiFalsa([compra('1')])
    api.desvio = (p) => (p.metodo === 'DELETE' ? json(500, {}) : undefined)
    montar(api)
    await screen.findByText('Compra 1')
    await userEvent.click(botaoExcluir('1'))
    await userEvent.click(screen.getByRole('button', { name: 'Excluir compra' }))

    const dialogo = screen.getByRole('dialog', { name: 'Excluir esta compra?' })
    expect(await within(dialogo).findByText(/Algo falhou do nosso lado/)).toBeInTheDocument()
    expect(screen.getByText('Compra 1')).toBeInTheDocument()
  })

  it('sem categoria: o botão usa a rota do cartão e some com a pendência', async () => {
    const api = new ApiFalsa([compra('1'), compra('2', mercado)])
    montar(api, '&semCategoria=1')
    await userEvent.click(
      await screen.findByRole('button', { name: 'Categorizar automaticamente' }),
    )
    await userEvent.click(await screen.findByRole('button', { name: 'Categorizar 1 compra' }))

    expect(await screen.findByText('Nenhuma compra sem categoria em setembro.')).toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Categorizar automaticamente' }),
    ).not.toBeInTheDocument()
    expect(api.de('POST', '/card/transactions/auto-categorize')).toHaveLength(2)
    expect(api.de('POST', '/transactions/auto-categorize')).toHaveLength(0)
    await waitFor(() => expect(screen.getByRole('heading', { level: 1 })).toHaveFocus())

    await userEvent.click(screen.getByRole('button', { name: 'Mostrar todas as compras' }))
    expect(await screen.findByText('Compra 1')).toBeInTheDocument()
    expect(screen.getByRole('heading', { level: 1 })).toHaveFocus()
  })

  it('sem o filtro de pendência, não há botão de categorizar', async () => {
    montar(new ApiFalsa([compra('1')]))
    await screen.findByText('Compra 1')
    expect(
      screen.queryByRole('button', { name: 'Categorizar automaticamente' }),
    ).not.toBeInTheDocument()
  })

  it('cartão sem compras: leva à importação da fatura', async () => {
    const { router } = montar(new ApiFalsa())
    expect(await screen.findByText('Nenhuma compra no cartão em setembro.')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Importar fatura' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/importar'))
    expect(router.state.location.state.origemDaImportacao).toBe('fatura')
  })

  it('categoria sem compras no mês diz qual', async () => {
    montar(new ApiFalsa([compra('1', mercado)]), `&categoria=${LAZER}`)
    expect(await screen.findByText('Nenhuma compra em Lazer em setembro.')).toBeInTheDocument()
  })

  it('categoria inexistente: a saída é tirar o filtro, não tentar de novo', async () => {
    const api = new ApiFalsa([compra('1')])
    api.desvio = (p) =>
      p.busca.has('categoryId') ? json(404, { error: { code: 'NOT_FOUND' } }) : undefined
    montar(api, `&categoria=${LAZER}`)
    expect(await screen.findByText('Não encontramos esta categoria.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Tentar de novo' })).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Mostrar todas as compras' }))
    expect(await screen.findByText('Compra 1')).toBeInTheDocument()
  })

  it('erro da lista: alerta no lugar do painel, com saída', async () => {
    const api = new ApiFalsa([compra('1')])
    api.desvio = (p) => (p.caminho === LISTA ? json(500, {}) : undefined)
    montar(api)
    expect(await screen.findByText('Não foi possível carregar as compras.')).toBeInTheDocument()
    api.desvio = undefined
    await userEvent.click(screen.getByRole('button', { name: 'Tentar de novo' }))
    expect(await screen.findByText('Compra 1')).toBeInTheDocument()
  })

  it('carregando com filtro na URL: o seletor diz que as categorias estão a caminho', async () => {
    const api = new ApiFalsa()
    api.desvio = (p) => (p.caminho === '/me' ? undefined : new Promise(() => {}))
    montar(api, '&semCategoria=1')
    expect(await screen.findByLabelText('Categoria')).toHaveDisplayValue('Carregando categorias…')
    expect(screen.getByText(/^Carregando compras sem categoria/)).toBeInTheDocument()
  })

  it('trocar de mês busca o outro mês e fecha o editor aberto', async () => {
    const api = new ApiFalsa([
      compra('1'),
      compra('9', { competenceMonth: '2026-10', occurredOn: '2026-10-02' }),
    ])
    montar(api)
    await screen.findByText('Compra 1')
    await userEvent.click(botaoCategoria('1'))
    expect(screen.getByRole('group', { name: /^Categorizar Compra 1/ })).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: /^Próximo mês/ }))
    expect(await screen.findByText('Compra 9')).toBeInTheDocument()
    expect(screen.queryByText('Compra 1')).not.toBeInTheDocument()
    expect(screen.queryByRole('group', { name: /^Categorizar Compra/ })).not.toBeInTheDocument()
  })
})
