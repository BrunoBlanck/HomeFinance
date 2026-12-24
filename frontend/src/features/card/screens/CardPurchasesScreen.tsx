import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate, useRouterState } from '@tanstack/react-router'
import { useEffect, useRef, useState } from 'react'
import { ApiError } from '@/api/client'
import type { Transaction } from '@/api/types'
import { aplicarNaBusca, validarBusca } from '@/app/search'
import { Alert } from '@/components/Alert/Alert'
import {
  BotaoDeCategoria,
  EditorDeCategoria,
  focarAtalho,
  type GravacaoConcluida,
  type InstanciaDoAtalho,
  proximaLacuna,
  proximoAtalho,
} from '@/components/AtalhoDeCategoria/AtalhoDeCategoria'
import { AutoCategorizeDialog } from '@/components/AutoCategorizeDialog/AutoCategorizeDialog'
import { Button } from '@/components/Button/Button'
import { type Column, DataTable, type RowGroup } from '@/components/DataTable/DataTable'
import { EmptyState } from '@/components/EmptyState/EmptyState'
import { ExcluirLancamentoDialog } from '@/components/ExcluirLancamentoDialog/ExcluirLancamentoDialog'
import { TrashIcon } from '@/components/icons/TrashIcon'
import { MoneyText } from '@/components/MoneyText/MoneyText'
import { Panel } from '@/components/Panel/Panel'
import { Select } from '@/components/Select/Select'
import { Skeleton } from '@/components/Skeleton/Skeleton'
import { TextLink } from '@/components/TextLink/TextLink'
import { useToast } from '@/components/Toast/Toast'
import { categoriaPorId, categoriasQueryOptions } from '@/lib/categories'
import { diaPorExtenso } from '@/lib/civil'
import { messageForError } from '@/lib/errors'
import { useFocoNoTitulo } from '@/lib/focus'
import { FUSO_PADRAO, mesDaURL, nomeDoMes } from '@/lib/month'
import { sessionQueryOptions } from '@/lib/session'
import { deleteTransaction, rotuloDaLinha } from '@/lib/transactions'
import { autoCategorizeCard, cardPurchasesInfiniteQueryOptions, POR_PAGINA } from '../api/card'
import { contagemDeCompras } from '../contagem'
import { opcoesDoFiltro, SEM_CATEGORIA } from '../filtroDeCategoria'
import { focoSePerdeu, useFocoQuandoSome } from '../foco'
import styles from './CardPurchasesScreen.module.css'

/** Tela `/cartao/compras` — a lista por trás de cada linha de `/cartao`
 *  (docs/DESIGN.md, spec 0011 (c)).
 *
 *  Só compras: créditos e pagamentos de fatura não entram. O filtro é inteiro do
 *  servidor, e o total também — nada é somado nem filtrado aqui. */
export function CardPurchasesScreen() {
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const toast = useToast()
  const tituloRef = useFocoNoTitulo()
  const carregarMaisRef = useRef<HTMLDivElement>(null)
  const contagemRef = useRef<HTMLParagraphElement>(null)

  const buscaBruta = useRouterState({ select: (estado) => estado.location.search })
  const busca = validarBusca(buscaBruta as Record<string, unknown>)
  const session = useQuery(sessionQueryOptions)
  const mes = mesDaURL(busca.mes, session.data?.household.timezone ?? FUSO_PADRAO)
  const nomeDoMesAtual = nomeDoMes(mes)
  // `validarBusca` garante que os dois não coexistem.
  const categoriaId = busca.categoria
  const soSemCategoria = busca.semCategoria === 1
  const chaveDaBusca = `${mes}|${categoriaId ?? ''}|${soSemCategoria ? 1 : 0}`

  // Com as arquivadas: o relatório leva a elas.
  const categorias = useQuery(categoriasQueryOptions(true))
  const nomeDaCategoria = categoriaPorId(categorias.data, categoriaId)?.name
  const lista = useInfiniteQuery(
    cardPurchasesInfiniteQueryOptions({ mes, categoriaId, semCategoria: soSemCategoria }),
  )
  const { hasNextPage, isFetching, isFetchingNextPage, isPending, fetchNextPage } = lista

  const paginas = lista.data?.pages ?? []
  const compras = paginas.flatMap((pagina) => pagina.items)
  const resumo = paginas[0]?.summary
  const total = resumo?.count ?? 0

  // Falhar ao carregar MAIS também deixa a query em erro, e não pode tirar da
  // tela as compras já lidas. O refetch depois dessa falha idem.
  const erroDaLista =
    lista.isError && !lista.isFetchNextPageError && !(isFetching && compras.length > 0)
  const categoriaInexistente =
    categoriaId !== undefined && lista.error instanceof ApiError && lista.error.status === 404

  const [categorizando, setCategorizando] = useState(false)
  const [anuncio, setAnuncio] = useState('')
  const [alvoDaExclusao, setAlvoDaExclusao] = useState<Transaction | null>(null)
  const [erroDaExclusao, setErroDaExclusao] = useState<string | undefined>(undefined)

  // Um editor por vez. Guarda a busca em que abriu: trocar mês ou filtro o fecha.
  const [editando, setEditando] = useState<{ id: string; busca: string } | null>(null)
  const editandoId = editando?.busca === chaveDaBusca ? editando.id : null

  const [gravacao, setGravacao] = useState<GravacaoConcluida | null>(null)
  const [vizinhosDaExcluida, setVizinhosDaExcluida] = useState<readonly string[] | null>(null)

  const podeCategorizar = soSemCategoria && !erroDaLista && total > 0

  useFocoQuandoSome(podeCategorizar, chaveDaBusca, tituloRef)

  useEffect(() => {
    document.title = 'Compras no cartão · HomeFinance'
  }, [])

  // Depois de gravar, o foco se perde até duas vezes: quando o editor fecha e
  // quando o refetch tira da lista a linha que deixou o filtro. O destino é
  // escolhido nas duas, sempre sobre a foto de antes; se a pessoa já foi para
  // outro lugar, nada se move.
  useEffect(() => {
    if (!gravacao) return
    if (focoSePerdeu()) {
      const destino = gravacao.eraLacuna
        ? proximaLacuna(gravacao.id, gravacao.lacunasAntes)
        : focarAtalho(gravacao.id)
          ? null
          : proximoAtalho(gravacao.id, gravacao.atalhosAntes)
      if (destino) destino.focus()
      else if (focoSePerdeu()) {
        const carregarMais = carregarMaisRef.current?.querySelector<HTMLElement>('button')
        ;(carregarMais ?? tituloRef.current)?.focus()
      }
    }
    if (!isFetching) setGravacao(null)
  }, [gravacao, isFetching])

  // `Carregar mais` e `Tentar de novo` se trocam quando a página falha ou chega, e
  // na última página não sobra nenhum: aí o foco fica na contagem, no mesmo lugar.
  const [paginaResolvida, setPaginaResolvida] = useState(false)
  useEffect(() => {
    if (!paginaResolvida) return
    setPaginaResolvida(false)
    if (!focoSePerdeu()) return
    const botao = carregarMaisRef.current?.querySelector<HTMLElement>('button')
    ;(botao ?? contagemRef.current)?.focus()
  }, [paginaResolvida])

  // Roda depois do efeito do diálogo, que já fechou e não achou quem o abriu.
  useEffect(() => {
    if (!vizinhosDaExcluida) return
    setVizinhosDaExcluida(null)
    if (!focoSePerdeu()) return
    const vizinho = vizinhosDaExcluida
      .map((id) => document.getElementById(idDoExcluir(id)))
      .find((botao) => botao !== null)
    ;(vizinho ?? tituloRef.current)?.focus()
  }, [vizinhosDaExcluida])

  const excluir = useMutation({
    mutationFn: (compra: Transaction) => deleteTransaction(compra.id),
    onSuccess: async (_resultado, compra) => {
      const ids = compras.map((linha) => linha.id)
      const indice = ids.indexOf(compra.id)
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['transactions'] }),
        // A dívida do cartão mudou.
        queryClient.invalidateQueries({ queryKey: ['accounts'] }),
      ])
      // Só fecha o diálogo DESTA compra: quem cancelou no meio pode ter aberto outro.
      setAlvoDaExclusao((atual) => (atual?.id === compra.id ? null : atual))
      // As seguintes primeiro, depois as anteriores, da mais próxima.
      setVizinhosDaExcluida([
        ...ids.slice(indice + 1),
        ...ids.slice(0, Math.max(indice, 0)).reverse(),
      ])
      toast.sucesso('Compra excluída.')
    },
    onError: (erro, compra) => {
      // Com o diálogo já fechado, o erro dentro dele ninguém veria.
      if (alvoDaExclusao?.id === compra.id) setErroDaExclusao(messageForError(erro))
      else toast.erro(messageForError(erro))
    },
  })

  function filtrar(valor: string) {
    void navigate({
      to: '/cartao/compras',
      // Só `mes` sobrevive: as outras chaves são de outras telas.
      search: (anterior) =>
        aplicarNaBusca(anterior.mes ? { mes: anterior.mes } : {}, {
          categoria: valor === '' || valor === SEM_CATEGORIA ? undefined : valor,
          semCategoria: valor === SEM_CATEGORIA ? 1 : undefined,
        }),
      replace: true,
    })
  }

  /** O botão que chama isto some junto com o vazio ou o erro. */
  function mostrarTodas() {
    filtrar('')
    tituloRef.current?.focus()
  }

  function alternarEditor(id: string) {
    setEditando(editandoId === id ? null : { id, busca: chaveDaBusca })
  }

  function fecharExclusao() {
    setAlvoDaExclusao(null)
    setErroDaExclusao(undefined)
  }

  async function carregarMais() {
    const resultado = await fetchNextPage()
    setPaginaResolvida(true)
    // O alerta anuncia a falha; "Mais 0 carregadas" diria outra coisa.
    if (resultado.isError) return
    const depois = resultado.data?.pages.flatMap((pagina) => pagina.items).length ?? 0
    const novas = depois - compras.length
    const quantas = novas === 1 ? 'Mais 1 compra carregada' : `Mais ${novas} compras carregadas`
    setAnuncio(`${quantas}. ${depois} de ${resultado.data?.pages[0]?.summary.count ?? depois}.`)
  }

  function atalho(linha: Transaction, instancia: InstanciaDoAtalho) {
    return (
      <BotaoDeCategoria
        linha={linha}
        alvo="compra"
        instancia={instancia}
        aberto={editandoId === linha.id}
        onToggle={() => alternarEditor(linha.id)}
      />
    )
  }

  const colunas: readonly Column<Transaction>[] = [
    {
      key: 'cartao',
      header: 'Cartão',
      width: 'min',
      hideBelow: 'sm',
      render: (linha) => <span className={styles.cartao}>{linha.accountName}</span>,
    },
    {
      key: 'categoria',
      header: 'Categoria',
      width: 'min',
      hideBelow: 'sm',
      render: (linha) => atalho(linha, 'coluna'),
    },
    {
      key: 'descricao',
      header: 'Descrição',
      render: (linha) => {
        const descricao = linha.description.trim()
        return (
          <>
            <span className={styles.descricao} title={descricao || undefined}>
              {descricao || <span className={styles.semDescricao}>Sem descrição</span>}
            </span>
            {/* Abaixo de 40rem, onde as colunas Cartão e Categoria somem. */}
            <span className={styles.secundaria}>
              {linha.accountName} · {atalho(linha, 'secundaria')}
            </span>
          </>
        )
      },
    },
    {
      key: 'valor',
      header: 'Valor',
      align: 'end',
      width: 'min',
      // Neutro e sem sinal: a tela inteira é de compras.
      render: (linha) => <MoneyText cents={linha.amountCents} />,
    },
    {
      key: 'acoes',
      header: 'Ações',
      headerHidden: true,
      align: 'end',
      width: 'min',
      render: (linha) => (
        <Button
          id={idDoExcluir(linha.id)}
          variant="quiet"
          size="sm"
          onClick={() => {
            setErroDaExclusao(undefined)
            setAlvoDaExclusao(linha)
          }}
          aria-label={`Excluir ${rotuloDaLinha(linha, 'compra')}`}
          iconStart={<TrashIcon size={16} />}
        >
          {''}
        </Button>
      ),
    },
  ]

  /** "em Alimentação", com saída para o nome que ainda não chegou. */
  const naCategoria = nomeDaCategoria ? `em ${nomeDaCategoria}` : 'na categoria escolhida'
  const caption = soSemCategoria
    ? `Compras sem categoria em ${nomeDoMesAtual}, agrupadas por dia`
    : categoriaId
      ? `Compras ${naCategoria} em ${nomeDoMesAtual}, agrupadas por dia`
      : `Compras no cartão em ${nomeDoMesAtual}, agrupadas por dia`

  return (
    <div className={styles.pagina}>
      <div className={styles.cabecalho}>
        <div>
          <h1 className={styles.titulo} ref={tituloRef} tabIndex={-1}>
            Compras no cartão
          </h1>
          <p className={styles.apoio}>O que foi comprado no cartão em {nomeDoMesAtual}.</p>
        </div>
        <div className={styles.acoesDoTopo}>
          <TextLink to="/cartao" search={{ mes }}>
            Ver por categoria
          </TextLink>
          {podeCategorizar ? (
            <Button variant="secondary" onClick={() => setCategorizando(true)}>
              Categorizar automaticamente
            </Button>
          ) : null}
        </div>
      </div>

      {erroDaLista ? (
        categoriaInexistente ? (
          <Alert
            tone="error"
            title="Não encontramos esta categoria."
            action={<Button onClick={mostrarTodas}>Mostrar todas as compras</Button>}
          >
            Ela pode ter sido excluída.
          </Alert>
        ) : (
          <Alert
            tone="error"
            title="Não foi possível carregar as compras."
            action={
              <Button onClick={() => void lista.refetch()} loading={isFetching}>
                Tentar de novo
              </Button>
            }
          >
            {messageForError(lista.error)}
          </Alert>
        )
      ) : (
        <Panel padding="none">
          <div className={styles.faixa}>
            <Select
              label="Categoria"
              density="compact"
              placeholder={
                categorias.isPending && (categoriaId || soSemCategoria)
                  ? 'Carregando categorias…'
                  : 'Todas as categorias'
              }
              options={categorias.isPending ? [] : opcoesDoFiltro(categorias.data, categoriaId)}
              value={soSemCategoria ? SEM_CATEGORIA : (categoriaId ?? '')}
              onChange={(evento) => filtrar(evento.target.value)}
            />
            {isPending ? (
              <Skeleton width="9rem" height="1rem" />
            ) : resumo && total > 0 ? (
              <p className={styles.resumo}>
                <MoneyText cents={resumo.totalCents} format="currency" />
                <span> em {contagemDeCompras(total)}</span>
              </p>
            ) : null}
          </div>

          <DataTable
            caption={caption}
            columns={colunas}
            groups={agruparPorDia(compras)}
            rowKey={(linha) => linha.id}
            loading={isPending}
            detail={(linha) =>
              linha.id === editandoId ? (
                <EditorDeCategoria
                  linha={linha}
                  mes={mes}
                  alvo="compra"
                  autoCategorizar={autoCategorizeCard}
                  onCancelar={() => setEditando(null)}
                  onGravado={(concluida) => {
                    setEditando(null)
                    setGravacao(concluida)
                  }}
                />
              ) : null
            }
            empty={
              soSemCategoria || categoriaId ? (
                <EmptyState
                  title={
                    soSemCategoria
                      ? `Nenhuma compra sem categoria em ${nomeDoMesAtual}.`
                      : `Nenhuma compra ${naCategoria} em ${nomeDoMesAtual}.`
                  }
                  description={
                    soSemCategoria
                      ? 'As compras deste mês não esperam nenhuma decisão sua.'
                      : 'Troque a categoria no filtro ou volte para todas.'
                  }
                  action={
                    <Button variant="primary" onClick={mostrarTodas}>
                      Mostrar todas as compras
                    </Button>
                  }
                />
              ) : (
                <EmptyState
                  title={`Nenhuma compra no cartão em ${nomeDoMesAtual}.`}
                  description="As compras aparecem aqui quando a fatura do mês é importada."
                  action={
                    <Button
                      variant="primary"
                      onClick={() =>
                        void navigate({ to: '/importar', state: { origemDaImportacao: 'fatura' } })
                      }
                    >
                      Importar fatura
                    </Button>
                  }
                />
              )
            }
          />

          {compras.length > 0 ? (
            <div className={styles.rodape}>
              <p className={styles.contagem} ref={contagemRef} tabIndex={-1}>
                {hasNextPage
                  ? `Mostrando ${compras.length} de ${contagemDeCompras(total)}`
                  : `${contagemDeCompras(total)} — é tudo o que existe no filtro.`}
              </p>
              {lista.isFetchNextPageError || hasNextPage ? (
                <div ref={carregarMaisRef}>
                  {lista.isFetchNextPageError ? (
                    <Alert
                      tone="error"
                      action={
                        <Button
                          size="sm"
                          onClick={() => void carregarMais()}
                          loading={isFetchingNextPage}
                        >
                          Tentar de novo
                        </Button>
                      }
                    >
                      Não foi possível carregar mais compras.
                    </Alert>
                  ) : (
                    <Button
                      variant="secondary"
                      onClick={() => void carregarMais()}
                      loading={isFetchingNextPage}
                    >
                      Carregar mais {Math.min(POR_PAGINA, Math.max(total - compras.length, 1))}
                    </Button>
                  )}
                </div>
              ) : null}
            </div>
          ) : null}
        </Panel>
      )}

      <p className="sr-only" role="status">
        {anuncio}
      </p>

      <ExcluirLancamentoDialog
        lancamento={alvoDaExclusao}
        alvo="compra"
        onCancel={fecharExclusao}
        onConfirm={() => {
          if (alvoDaExclusao) excluir.mutate(alvoDaExclusao)
        }}
        excluindo={excluir.isPending}
        erro={erroDaExclusao}
      />

      <AutoCategorizeDialog
        open={categorizando}
        mes={mes}
        alvo="compra"
        autoCategorizar={autoCategorizeCard}
        onClose={() => setCategorizando(false)}
      />
    </div>
  )
}

function idDoExcluir(id: string): string {
  return `excluir-compra-${id}`
}

/** Um grupo por data, na ordem do servidor. `Map`, e não comparação com a linha
 *  anterior: o dia partido entre duas páginas continua um grupo só. */
function agruparPorDia(compras: readonly Transaction[]): RowGroup<Transaction>[] {
  const porDia = new Map<string, Transaction[]>()
  for (const compra of compras) {
    const dia = porDia.get(compra.occurredOn)
    if (dia) dia.push(compra)
    else porDia.set(compra.occurredOn, [compra])
  }
  return [...porDia].map(([data, rows]) => ({ key: data, label: diaPorExtenso(data), rows }))
}
