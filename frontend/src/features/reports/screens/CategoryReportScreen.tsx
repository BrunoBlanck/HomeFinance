import { useQuery } from '@tanstack/react-query'
import { useNavigate, useRouterState } from '@tanstack/react-router'
import { useEffect } from 'react'
import type { CategoryKind } from '@/api/types'
import {
  aplicarNaBusca,
  type MudancaDeBusca,
  NATUREZAS,
  type Natureza,
  naturezaValida,
  validarBusca,
} from '@/app/search'
import { Alert } from '@/components/Alert/Alert'
import { Button } from '@/components/Button/Button'
import {
  CategoryBreakdown,
  type DestinoDaLinha,
} from '@/components/CategoryBreakdown/CategoryBreakdown'
import type { LinhaDoRelatorio } from '@/components/CategoryBreakdown/linhas'
import { EmptyState } from '@/components/EmptyState/EmptyState'
import { MoneyText } from '@/components/MoneyText/MoneyText'
import { Panel } from '@/components/Panel/Panel'
import { Select } from '@/components/Select/Select'
import { Skeleton } from '@/components/Skeleton/Skeleton'
import { messageForError } from '@/lib/errors'
import { useFocoNoTitulo } from '@/lib/focus'
import { FUSO_PADRAO, mesDaURL, mesPorExtenso, nomeDoMes } from '@/lib/month'
import { sessionQueryOptions } from '@/lib/session'
import { categoryReportQueryOptions } from '../api/categoryReport'
import styles from './CategoryReportScreen.module.css'

/** A copy de cada natureza (docs/DESIGN.md E6a (i)). `rotulo` é a opção do
 *  seletor; o resto acompanha a escolha. */
const PALAVRAS = {
  despesas: {
    rotulo: 'Despesas',
    titulo: 'Gastos por categoria',
    apoio: (mes: string) => `Para onde foi o dinheiro que saiu das contas em ${mes}.`,
    vazio: (mes: string) => `Nenhuma despesa em ${mes}.`,
    caption: (mes: string) => `Gastos por categoria em ${mes}`,
  },
  receitas: {
    rotulo: 'Receitas',
    titulo: 'Receitas por categoria',
    apoio: (mes: string) => `De onde veio o dinheiro em ${mes}.`,
    vazio: (mes: string) => `Nenhuma receita em ${mes}.`,
    caption: (mes: string) => `Receitas por categoria em ${mes}`,
  },
} as const satisfies Record<Natureza, unknown>

/** A tradução palavra da URL → `kind` da API. Existe **uma vez**, aqui.
 *
 *  `Record` exaustivo: uma palavra nova em `Natureza` é erro de compilação
 *  aqui, não uma requisição com a natureza errada sob o seletor. */
const KIND_POR_NATUREZA: Record<Natureza, CategoryKind> = {
  despesas: 'expense',
  receitas: 'income',
}

/** As opções do seletor, na ORDEM da allowlist — montadas dela, e não escritas
 *  de novo aqui, para que uma palavra nova em `search.ts` apareça no seletor
 *  sozinha (e cobre a copy dela em `PALAVRAS` pelo `Record`). */
const OPCOES_DE_NATUREZA = NATUREZAS.map((natureza) => ({
  value: natureza,
  label: PALAVRAS[natureza].rotulo,
}))

/** Tela `/relatorios/categorias` — o primeiro gráfico do produto (ADR-021,
 *  ADR-027; docs/DESIGN.md E6a).
 *
 *  Três decisões que esta tela sustenta:
 *
 *  1. **A tabela é a fonte, o anel é o resumo.** O SVG é `aria-hidden`; os
 *     números certos, todos eles, estão na `<table>` com `caption` e `<tfoot>`
 *     logo abaixo — inclusive as categorias que o anel dobrou em "Outras".
 *  2. **O cliente não calcula dinheiro nem percentual.** Total, contagem e
 *     `shareBp` vêm do servidor (ADR-027c). A única aritmética daqui é a soma
 *     **inteira** da dobra do anel.
 *  3. **Trocar mês ou natureza não pisca.** `keepPreviousData` mantém o quadro
 *     anterior a 0,6 de opacidade com `aria-busy` enquanto o novo chega;
 *     skeleton só na primeira carga. Navegar com as setas do mês é o uso
 *     comum desta tela. */
export function CategoryReportScreen() {
  const navigate = useNavigate()
  // Foco no <h1> na entrada da rota, igual às outras telas (docs/DESIGN.md).
  const tituloRef = useFocoNoTitulo()

  // Validada aqui, e não lida crua de `location.search`: é a fronteira entre a
  // URL (que a pessoa edita) e a query da API. `natureza` fora da allowlist
  // simplesmente some, e a tela abre em despesas.
  const buscaBruta = useRouterState({ select: (estado) => estado.location.search })
  const busca = validarBusca(buscaBruta as Record<string, unknown>)

  const session = useQuery(sessionQueryOptions)
  const fuso = session.data?.household.timezone ?? FUSO_PADRAO
  const mes = mesDaURL(busca.mes, fuso)
  const natureza: Natureza = busca.natureza ?? 'despesas'
  const palavras = PALAVRAS[natureza]

  const relatorio = useQuery(categoryReportQueryOptions({ mes, kind: KIND_POR_NATUREZA[natureza] }))

  useEffect(() => {
    document.title = `${PALAVRAS[natureza].titulo} · HomeFinance`
  }, [natureza])

  function trocarBusca(mudanca: MudancaDeBusca) {
    void navigate({
      to: '/relatorios/categorias',
      search: (anterior) => aplicarNaBusca(anterior, mudanca),
      replace: true,
    })
  }

  const nomeCurtoDoMes = nomeDoMes(mes)
  const mesCompleto = mesPorExtenso(mes)
  const dados = relatorio.data
  const itens = dados?.items ?? []
  const { isPending } = relatorio
  // Refetch com dado na tela: o quadro fica, apagado e marcado como ocupado.
  const atualizando = relatorio.isFetching && !isPending

  // Vazio é o mês SEM NADA. Um mês só com "Sem categoria" não é vazio — é o
  // mês que mais precisa do link de categorizar.
  const vazio = !isPending && dados !== undefined && dados.totalCents === 0 && itens.length === 0

  /** O link de cada linha, já filtrado: leva mês, tipo e categoria.
   *
   *  O `tipo` é escrito SEMPRE, inclusive para despesas — em `/lancamentos` a
   *  ausência da chave significa "Tudo", e misturaria receita com despesa sob um
   *  número que só fala de uma das duas. `natureza` serve de `tipo` porque as
   *  duas allowlists usam a mesma palavra para as duas coisas. */
  function destinoDaLinha(linha: LinhaDoRelatorio): DestinoDaLinha | null {
    switch (linha.bucket) {
      case 'uncategorized':
        return {
          to: '/lancamentos',
          search: { mes, tipo: natureza, semCategoria: 1 },
          texto: 'Categorizar',
          rotulo: `Categorizar os lançamentos sem categoria de ${nomeCurtoDoMes}`,
        }
      case 'card_payment':
        return {
          to: '/lancamentos',
          search: { mes, tipo: 'pagamentos-de-fatura' },
          texto: 'Ver lançamentos',
          rotulo: `Ver os pagamentos de fatura de ${nomeCurtoDoMes}`,
        }
      case 'category':
        if (linha.categoryId === null) return null
        return {
          to: '/lancamentos',
          search: { mes, tipo: natureza, categoria: linha.categoryId },
          texto: 'Ver lançamentos',
          rotulo: `Ver os lançamentos de ${linha.nome} em ${nomeCurtoDoMes}`,
        }
    }
  }

  return (
    <div className={styles.pagina}>
      <div className={styles.cabecalho}>
        <h1 className={styles.titulo} ref={tituloRef} tabIndex={-1}>
          {palavras.titulo}
        </h1>
        <p className={styles.apoio}>{palavras.apoio(nomeCurtoDoMes)}</p>
      </div>

      {relatorio.isError ? (
        <Alert
          tone="error"
          title="Não foi possível carregar o relatório."
          action={
            <Button onClick={() => void relatorio.refetch()} loading={relatorio.isFetching}>
              Tentar de novo
            </Button>
          }
        >
          {messageForError(relatorio.error)}
        </Alert>
      ) : (
        <Panel padding="none">
          <div className={styles.faixa}>
            {/* A natureza vem da URL e não espera dado nenhum: o seletor fica
                ativo inclusive durante a primeira carga. */}
            <Select
              label="Natureza"
              density="compact"
              options={OPCOES_DE_NATUREZA}
              value={natureza}
              onChange={(evento) => {
                // A MESMA allowlist do portão da URL, não um `includes` local:
                // o que passa aqui é o que a próxima leitura aceita.
                const escolhida = naturezaValida(evento.target.value)
                trocarBusca({
                  // Despesas é o padrão: a URL canônica não escreve a chave.
                  natureza: escolhida === 'despesas' ? undefined : escolhida,
                })
              }}
            />
            {isPending ? (
              <Skeleton width="11rem" height="1rem" />
            ) : vazio || dados === undefined ? null : (
              <p className={styles.resumo}>
                <MoneyText cents={dados.totalCents} format="currency" />
                <span>
                  {' em '}
                  {contagemDeLancamentos(dados.count)}
                </span>
              </p>
            )}
          </div>

          {vazio ? (
            <EmptyState
              title={palavras.vazio(mesCompleto)}
              description="O relatório aparece assim que houver lançamentos no mês — registre um em Lançamentos ou importe o extrato."
              action={
                <Button variant="primary" onClick={() => void navigate({ to: '/importar' })}>
                  Importar extrato
                </Button>
              }
            />
          ) : (
            <CategoryBreakdown
              itens={itens}
              totalCents={dados?.totalCents ?? 0}
              count={dados?.count ?? 0}
              mes={mes}
              caption={palavras.caption(mesCompleto)}
              colunaDaContagem="Lançamentos"
              contagem={contagemDeLancamentos}
              destino={destinoDaLinha}
              chaveDoQuadro={`${mes}|${natureza}`}
              carregando={isPending}
              atualizando={atualizando}
            />
          )}
        </Panel>
      )}
    </div>
  )
}

function contagemDeLancamentos(quantos: number): string {
  return quantos === 1 ? '1 lançamento' : `${quantos} lançamentos`
}
