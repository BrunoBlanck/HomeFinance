import { useQuery } from '@tanstack/react-query'
import { useNavigate, useRouterState } from '@tanstack/react-router'
import { useEffect, useState } from 'react'
import type { CardTotals } from '@/api/types'
import { validarBusca } from '@/app/search'
import { Alert } from '@/components/Alert/Alert'
import { AutoCategorizeDialog } from '@/components/AutoCategorizeDialog/AutoCategorizeDialog'
import { Button } from '@/components/Button/Button'
import {
  CategoryBreakdown,
  type DestinoDaLinha,
} from '@/components/CategoryBreakdown/CategoryBreakdown'
import type { LinhaDoRelatorio } from '@/components/CategoryBreakdown/linhas'
import { EmptyState } from '@/components/EmptyState/EmptyState'
import { MoneyText } from '@/components/MoneyText/MoneyText'
import { Panel } from '@/components/Panel/Panel'
import { Skeleton } from '@/components/Skeleton/Skeleton'
import { TextLink } from '@/components/TextLink/TextLink'
import { messageForError } from '@/lib/errors'
import { useFocoNoTitulo } from '@/lib/focus'
import { FUSO_PADRAO, mesDaURL, mesPorExtenso, nomeDoMes } from '@/lib/month'
import { sessionQueryOptions } from '@/lib/session'
import { autoCategorizeCard, cardReportQueryOptions } from '../api/card'
import { contagemDeCompras } from '../contagem'
import { useFocoQuandoSome } from '../foco'
import styles from './CardReportScreen.module.css'

/** Tela `/cartao` — os gastos no cartão por categoria (docs/DESIGN.md, spec
 *  0011 (b)).
 *
 *  O gasto é sempre **bruto**. Estornos e pagamentos recebidos aparecem só na
 *  linha de créditos, fora da tabela, e a tela não exibe líquido: o servidor não
 *  distingue um do outro, e abater poderia descontar um pagamento. */
export function CardReportScreen() {
  const navigate = useNavigate()
  const tituloRef = useFocoNoTitulo()
  const buscaBruta = useRouterState({ select: (estado) => estado.location.search })
  const busca = validarBusca(buscaBruta as Record<string, unknown>)
  const session = useQuery(sessionQueryOptions)
  const mes = mesDaURL(busca.mes, session.data?.household.timezone ?? FUSO_PADRAO)

  const relatorio = useQuery(cardReportQueryOptions(mes))
  const [categorizando, setCategorizando] = useState(false)

  useEffect(() => {
    document.title = 'Gastos no cartão · HomeFinance'
  }, [])

  const { data: dados, isPending } = relatorio
  const atualizando = relatorio.isFetching && !isPending
  // Durante a troca de mês o quadro ainda é o anterior, e os rótulos dele também:
  // números de setembro não aparecem sob o nome de outubro.
  const mesDoQuadro = dados?.month ?? mes
  const vazio = dados !== undefined && dados.items.length === 0
  const temPendencia =
    !relatorio.isError && (dados?.items.some((item) => item.bucket === 'uncategorized') ?? false)

  useFocoQuandoSome(temPendencia, mesDoQuadro, tituloRef)

  function destinoDaLinha(linha: LinhaDoRelatorio): DestinoDaLinha | null {
    if (linha.bucket === 'uncategorized') {
      return {
        to: '/cartao/compras',
        search: { mes: mesDoQuadro, semCategoria: 1 },
        texto: 'Categorizar',
        rotulo: `Categorizar as compras sem categoria de ${nomeDoMes(mesDoQuadro)}`,
      }
    }
    if (linha.categoryId === null) return null
    return {
      to: '/cartao/compras',
      search: { mes: mesDoQuadro, categoria: linha.categoryId },
      texto: 'Ver compras',
      rotulo: `Ver as compras de ${linha.nome} em ${nomeDoMes(mesDoQuadro)}`,
    }
  }

  const creditos = dados && dados.credits.count > 0 ? <Creditos creditos={dados.credits} /> : null

  return (
    <div className={styles.pagina}>
      <div className={styles.cabecalho}>
        <div>
          <h1 className={styles.titulo} ref={tituloRef} tabIndex={-1}>
            Gastos no cartão
          </h1>
          <p className={styles.apoio}>
            Para onde foi o que você comprou no cartão em {nomeDoMes(mes)}.
          </p>
        </div>
        {temPendencia ? (
          <Button variant="secondary" onClick={() => setCategorizando(true)}>
            Categorizar automaticamente
          </Button>
        ) : null}
      </div>

      {relatorio.isError ? (
        <Alert
          tone="error"
          title="Não foi possível carregar os gastos no cartão."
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
          {vazio ? (
            <div
              className={styles.quadroVazio}
              data-atualizando={atualizando || undefined}
              aria-busy={atualizando || undefined}
            >
              <EmptyState
                title={`Nenhuma compra no cartão em ${mesPorExtenso(mesDoQuadro)}.`}
                description="O relatório aparece assim que a fatura do mês for importada."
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
              {creditos}
            </div>
          ) : (
            <>
              <div className={styles.faixa}>
                <TextLink to="/cartao/compras" search={{ mes }}>
                  Ver todas as compras
                </TextLink>
                {dados ? (
                  <p className={styles.resumo}>
                    <MoneyText cents={dados.totalCents} format="currency" />
                    <span> em {contagemDeCompras(dados.count)}</span>
                  </p>
                ) : (
                  <Skeleton width="11rem" height="1rem" />
                )}
              </div>
              <CategoryBreakdown
                itens={dados?.items ?? []}
                totalCents={dados?.totalCents ?? 0}
                count={dados?.count ?? 0}
                mes={mesDoQuadro}
                caption={`Gastos no cartão por categoria em ${mesPorExtenso(mesDoQuadro)}`}
                colunaDaContagem="Compras"
                contagem={contagemDeCompras}
                destino={destinoDaLinha}
                chaveDoQuadro={mesDoQuadro}
                carregando={isPending}
                atualizando={atualizando}
              >
                {creditos}
              </CategoryBreakdown>
            </>
          )}
        </Panel>
      )}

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

/** Fora da `<table>` de propósito: não entra no total, na rosca nem na
 *  participação. Neutro e sem sinal, porque não é receita. */
function Creditos({ creditos }: { creditos: CardTotals }) {
  return (
    <dl className={styles.creditos}>
      <div className={styles.linha}>
        <dt className={styles.termo}>
          Créditos no cartão
          <span className={styles.motivo}>
            {creditos.count === 1
              ? '1 lançamento · estorno ou pagamento recebido. Não diminui o total.'
              : `${creditos.count} lançamentos · estornos e pagamentos recebidos. Não diminuem o total.`}
          </span>
        </dt>
        <dd className={styles.valor}>
          <MoneyText cents={creditos.totalCents} format="currency" />
        </dd>
      </div>
    </dl>
  )
}
