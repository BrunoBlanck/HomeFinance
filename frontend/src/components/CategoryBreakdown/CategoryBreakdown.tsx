import { type ReactNode, useState } from 'react'
import type { CategoryReportGroup } from '@/api/types'
import type { BuscaDoApp } from '@/app/search'
import { formatarParticipacao } from '@/lib/format'
import { nomeDoMes } from '@/lib/month'
import { type Column, DataTable } from '../DataTable/DataTable'
import { DonutChart, dobrarParaRosca } from '../DonutChart/DonutChart'
import { ChevronDownIcon } from '../icons/ChevronDownIcon'
import { MoneyText } from '../MoneyText/MoneyText'
import { Swatch } from '../Swatch/Swatch'
import { TextLink } from '../TextLink/TextLink'
import styles from './CategoryBreakdown.module.css'
import { type LinhaDoRelatorio, linhasDoGrupo, paraFatia } from './linhas'

/** O conjunto vazio, uma vez só: um `new Set()` por renderização faria a
 *  comparação de identidade do estado de expansão nunca bater. */
const VAZIO: ReadonlySet<string> = new Set()

/** Para onde o link de uma linha leva, e o que ele diz. */
export type DestinoDaLinha = {
  to: '/lancamentos' | '/cartao/compras'
  /** A busca inteira do destino, `mes` incluído: nada é herdado da tela. */
  search: BuscaDoApp
  /** O texto visível: "Ver lançamentos", "Ver compras", "Categorizar". */
  texto: string
  /** O `aria-label`, com a categoria e o mês: o texto se repete em toda linha. */
  rotulo: string
}

type CategoryBreakdownProps = {
  /** Os itens do relatório, na ordem do servidor. */
  itens: readonly CategoryReportGroup[]
  /** Total e contagem **do servidor**: nada é somado aqui. */
  totalCents: number
  count: number
  /** `AAAA-MM`. */
  mes: string
  /** O `caption` da tabela. */
  caption: string
  /** O cabeçalho da coluna de contagem: "Lançamentos" ou "Compras". */
  colunaDaContagem: string
  /** "12 lançamentos", "1 compra" — a contagem sob o nome, no celular. */
  contagem: (quantos: number) => string
  /** O link da linha, ou `null` para não ter. Chamado para grupos e
   *  subcategorias; "Sem subcategoria" nunca tem link. */
  destino: (linha: LinhaDoRelatorio) => DestinoDaLinha | null
  /** Identifica o quadro (mês, natureza). Mudou, os grupos se recolhem. */
  chaveDoQuadro: string
  /** Primeira carga: rosca e tabela em esqueleto. */
  carregando: boolean
  /** Refetch com dado na tela: o quadro fica, apagado e ocupado. */
  atualizando: boolean
  /** O que vem depois da tabela e acompanha o quadro no refetch — a linha de
   *  créditos do cartão. */
  children?: ReactNode | undefined
}

/** O quadro de um relatório por categoria: a rosca, a legenda e a tabela com a
 *  expansão dos grupos (docs/DESIGN.md, E6a e spec 0011 (b)).
 *
 *  Serve a `/relatorios/categorias` e a `/cartao`. A tela passa palavras, linhas
 *  e destinos; cabeçalho, faixa, vazio e erro são dela.
 *
 *  **A tabela é a fonte, o anel é o resumo**: o SVG é `aria-hidden`, e todos os
 *  números estão na `<table>`, inclusive as categorias que o anel dobrou. */
export function CategoryBreakdown({
  itens,
  totalCents,
  count,
  mes,
  caption,
  colunaDaContagem,
  contagem,
  destino,
  chaveDoQuadro,
  carregando,
  atualizando,
  children,
}: CategoryBreakdownProps) {
  const { fatias, papelPorChave } = dobrarParaRosca(itens.map(paraFatia))

  // A tabela nasce MINIMIZADA: só os grupos. A pergunta é "para onde foi o
  // dinheiro", e ela se responde no nível do grupo; o detalhe é a segunda
  // pergunta, e quem a faz clica.
  //
  // O estado guarda o QUADRO em que abriu: trocar de mês ou de natureza recolhe
  // tudo sozinho, sem efeito e sem guardar chave do que não está mais na tela.
  const [expansao, setExpansao] = useState<{ quadro: string; abertos: ReadonlySet<string> }>({
    quadro: chaveDoQuadro,
    abertos: VAZIO,
  })
  const abertos = expansao.quadro === chaveDoQuadro ? expansao.abertos : VAZIO

  function alternarGrupo(chave: string) {
    setExpansao((anterior) => {
      const proximos = new Set(anterior.quadro === chaveDoQuadro ? anterior.abertos : VAZIO)
      if (!proximos.delete(chave)) proximos.add(chave)
      return { quadro: chaveDoQuadro, abertos: proximos }
    })
  }

  // As filhas só entram na tabela com o grupo aberto. O `<tfoot>` e a rosca não
  // mudam: minimizar é escolha de leitura, não recorte de dado.
  const linhas = itens
    .flatMap((grupo) => linhasDoGrupo(grupo, papelPorChave))
    .filter((linha) => linha.tipo === 'grupo' || abertos.has(linha.chaveDoGrupo))

  const colunas: readonly Column<LinhaDoRelatorio>[] = [
    {
      key: 'categoria',
      header: 'Categoria',
      render: (linha) => (
        <CelulaDeCategoria
          linha={linha}
          contagem={contagem(linha.count)}
          destino={linha.tipo === 'direta' ? null : destino(linha)}
          aberto={abertos.has(linha.chaveDoGrupo)}
          onAlternar={() => alternarGrupo(linha.chaveDoGrupo)}
        />
      ),
    },
    {
      key: 'contagem',
      header: colunaDaContagem,
      align: 'end',
      width: 'min',
      // Abaixo de 40rem a coluna some e a contagem reaparece sob o nome:
      // esconder coluna só é honesto quando o dado reaparece.
      hideBelow: 'sm',
      render: (linha) => <span className={styles.contagem}>{linha.count}</span>,
    },
    {
      key: 'participacao',
      header: 'Participação',
      align: 'end',
      width: 'min',
      // Duas casas: com `shareBp` exato do servidor, as linhas fecham em
      // 100,00% e as subcategorias somam o grupo, sem nota de arredondamento.
      render: (linha) => (
        <span className={styles.participacao}>{formatarParticipacao(linha.shareBp, 2)}</span>
      ),
    },
    {
      key: 'valor',
      header: 'Valor',
      align: 'end',
      width: 'min',
      // Neutro e **plain**: o cabeçalho já diz que é dinheiro, e "R$" em toda
      // linha desalinharia os dígitos.
      render: (linha) => <MoneyText cents={linha.cents} />,
    },
  ]

  return (
    <div
      className={styles.quadro}
      data-atualizando={atualizando || undefined}
      aria-busy={atualizando || undefined}
    >
      <DonutChart
        fatias={fatias}
        totalCents={totalCents}
        rotuloDoCentro={nomeDoMes(mes)}
        legenda="Distribuição por categoria — os valores estão na tabela abaixo."
        loading={carregando}
      />
      <DataTable
        caption={caption}
        columns={colunas}
        rows={linhas}
        rowKey={(linha) => linha.chave}
        loading={carregando}
        footer={
          <tr>
            <th scope="row">Total</th>
            {/* O rodapé é ReactNode cru: ele não herda o `hideBelow` da coluna,
                então a célula esconde a si mesma. */}
            <td data-align="end" data-hide="sm">
              <span className={styles.contagem}>{count}</span>
            </td>
            <td data-align="end">
              <span className={styles.participacao}>
                {formatarParticipacao(totalCents > 0 ? 10_000 : 0, 2)}
              </span>
            </td>
            <td data-align="end">
              <MoneyText cents={totalCents} emphasis="total" />
            </td>
          </tr>
        }
      />
      {children}
    </div>
  )
}

// -------------------------------------------------------------- pedaços

function CelulaDeCategoria({
  linha,
  contagem,
  destino,
  aberto,
  onAlternar,
}: {
  linha: LinhaDoRelatorio
  contagem: string
  destino: DestinoDaLinha | null
  aberto: boolean
  onAlternar: () => void
}) {
  // Só aparece abaixo de 40rem, onde a coluna da contagem foi escondida.
  const secundaria = <span className={styles.secundaria}>{contagem}</span>

  const nome = (
    <>
      {linha.nome}
      {linha.arquivada ? <span className={styles.arquivada}> (arquivada)</span> : null}
    </>
  )

  if (linha.tipo === 'grupo') {
    return (
      <>
        <span className={styles.nomeDoGrupo}>
          {/* Amostra e nome são um bloco só: numa coluna estreita (375 px) a
              quebra tem de cair DEPOIS do nome, nunca entre a amostra e ele —
              uma amostra sozinha numa linha não identifica coisa nenhuma.
              A amostra liga a linha à fatia, e as categorias dobradas levam a
              hachura de "Outras": o mapa "estes, juntos, são aquela fatia". */}
          <span className={styles.rotuloDoGrupo}>
            {linha.papel ? <Swatch papel={linha.papel} /> : null}
            {linha.temFilhas ? (
              // `<button aria-expanded>` de verdade, e não uma linha
              // clicável: é o padrão de disclosure do APG, e é o que faz o
              // leitor de tela anunciar "recolhido/expandido" e o teclado
              // alcançar a abertura sem mouse.
              <button
                type="button"
                className={styles.abrirGrupo}
                aria-expanded={aberto}
                onClick={onAlternar}
              >
                <span className={styles.seta} data-aberto={aberto || undefined} aria-hidden="true">
                  <ChevronDownIcon size={14} />
                </span>
                <span className={styles.grupo}>{nome}</span>
              </button>
            ) : (
              <span className={styles.grupo}>{nome}</span>
            )}
          </span>
          {destino ? (
            <span className={styles.acaoDoGrupo}>
              <LinkDaLinha destino={destino} />
            </span>
          ) : null}
        </span>
        {secundaria}
      </>
    )
  }

  return (
    <div className={styles.filha}>
      {/* O nome do grupo viaja junto para quem lê linha a linha: sem ele,
          "Mercado" sozinho não diz de que grupo é. */}
      <span className="sr-only">em {linha.grupo}: </span>
      <span className={linha.tipo === 'direta' ? styles.semSubcategoria : undefined}>{nome}</span>
      {/* A linha "Sem subcategoria" não ganha link: ela é o que sobrou do grupo
          depois das filhas, e `?categoria=` do grupo traria as filhas junto —
          um link que abre num conjunto MAIOR do que o número em que se clicou é
          pior do que link nenhum. */}
      {destino ? (
        <span className={styles.acaoDaFilha}>
          <LinkDaLinha destino={destino} />
        </span>
      ) : null}
      {secundaria}
    </div>
  )
}

/** É link, e não botão: navegar é trabalho de link, e assim "abrir em nova aba"
 *  continua funcionando. */
function LinkDaLinha({ destino }: { destino: DestinoDaLinha }) {
  return (
    <>
      <span className={styles.separador} aria-hidden="true">
        ·
      </span>
      <TextLink to={destino.to} search={destino.search} aria-label={destino.rotulo}>
        {destino.texto}
      </TextLink>
    </>
  )
}
