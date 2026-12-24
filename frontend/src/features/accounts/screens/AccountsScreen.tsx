import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { ApiError } from '@/api/client'
import type { Account } from '@/api/types'
import { AccountDialog, type AccountPrefill } from '@/components/AccountDialog/AccountDialog'
import { Alert } from '@/components/Alert/Alert'
import { Badge } from '@/components/Badge/Badge'
import { Button } from '@/components/Button/Button'
import { type Column, DataTable } from '@/components/DataTable/DataTable'
import { EmptyState } from '@/components/EmptyState/EmptyState'
import { ArchiveIcon } from '@/components/icons/ArchiveIcon'
import { PencilIcon } from '@/components/icons/PencilIcon'
import { PlusIcon } from '@/components/icons/PlusIcon'
import { TrashIcon } from '@/components/icons/TrashIcon'
import { UnarchiveIcon } from '@/components/icons/UnarchiveIcon'
import { MoneyText } from '@/components/MoneyText/MoneyText'
import { Panel } from '@/components/Panel/Panel'
import { useToast } from '@/components/Toast/Toast'
import {
  cartoesDeCredito,
  contasDeMovimentacao,
  ehCartao,
  ROTULO_DO_TIPO,
  rotuloVisivelDaInstituicao,
} from '@/lib/accounts'
import { messageForError } from '@/lib/errors'
import { useFocoNoTitulo } from '@/lib/focus'
import { FUSO_PADRAO, hojeNoFuso } from '@/lib/month'
import { sessionQueryOptions } from '@/lib/session'
import {
  accountsQueryOptions,
  archiveAccount,
  deleteAccount,
  unarchiveAccount,
} from '../api/accounts'
import styles from './AccountsScreen.module.css'

/** Tela de contas.
 *
 *  Duas seções — contas e cartões de crédito (spec 0011) —, cada uma uma tabela
 *  densa com as ações por linha. Só as contas têm total. Sem cartões
 *  grandes: quem abre esta tela quer comparar saldos, e comparar é uma leitura
 *  vertical de números alinhados (docs/DESIGN.md, princípio 4). */
export function AccountsScreen() {
  const queryClient = useQueryClient()
  const toast = useToast()
  // Foco no <h1> na entrada da rota (docs/DESIGN.md).
  const tituloRef = useFocoNoTitulo()

  const [mostrarArquivadas, setMostrarArquivadas] = useState(false)
  const [dialogoAberto, setDialogoAberto] = useState(false)
  const [emEdicao, setEmEdicao] = useState<Account | undefined>(undefined)
  const [prefill, setPrefill] = useState<AccountPrefill | undefined>(undefined)
  const [avisoDeUso, setAvisoDeUso] = useState<string | undefined>(undefined)

  const session = useQuery(sessionQueryOptions)
  const contas = useQuery(accountsQueryOptions(mostrarArquivadas))

  const fuso = session.data?.household.timezone ?? FUSO_PADRAO
  const hoje = hojeNoFuso(fuso)

  useEffect(() => {
    document.title = 'Contas · HomeFinance'
  }, [])

  const arquivar = useMutation({
    mutationFn: (conta: Account) =>
      conta.archivedAt ? unarchiveAccount(conta.id) : archiveAccount(conta.id),
    onSuccess: async (_resultado, conta) => {
      await queryClient.invalidateQueries({ queryKey: ['accounts'] })
      toast.sucesso(conta.archivedAt ? 'Conta desarquivada.' : 'Conta arquivada.')
    },
    onError: (error) => toast.erro(messageForError(error)),
  })

  const excluir = useMutation({
    mutationFn: (conta: Account) => deleteAccount(conta.id),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['accounts'] })
      setAvisoDeUso(undefined)
      toast.sucesso('Conta excluída.')
    },
    onError: (error) => {
      // 422 RESOURCE_IN_USE não é "corrija o formulário": é "não dá para
      // excluir, mas dá para arquivar". Por isso vira um aviso permanente na
      // tela, com o caminho alternativo, e não um toast que some.
      if (error instanceof ApiError && error.code === 'RESOURCE_IN_USE') {
        setAvisoDeUso(
          'Esta conta tem lançamentos e não pode ser excluída. Arquive-a: ela sai dos seletores e o histórico continua intacto.',
        )
        return
      }
      toast.erro(messageForError(error))
    },
  })

  function abrirNova(inicial?: AccountPrefill) {
    setEmEdicao(undefined)
    setPrefill(inicial)
    setDialogoAberto(true)
  }

  const colunaNome: Column<Account> = {
    key: 'nome',
    header: 'Conta',
    render: (conta) => {
      const detalhe = detalheDaConta(conta)
      return (
        <div className={styles.nome}>
          <div className={styles.nomeLinha}>
            <span className={styles.nomeTexto}>{conta.name}</span>
            {conta.archivedAt ? <Badge tone="muted">Arquivada</Badge> : null}
          </div>
          {detalhe ? <p className={styles.detalhe}>{detalhe}</p> : null}
        </div>
      )
    },
  }

  const colunaTipo: Column<Account> = {
    key: 'tipo',
    header: 'Tipo',
    width: 'min',
    render: (conta) => <Badge>{ROTULO_DO_TIPO[conta.kind]}</Badge>,
  }

  const colunaSaldo: Column<Account> = {
    key: 'saldo',
    header: 'Saldo',
    align: 'end',
    width: 'min',
    render: (conta) => <MoneyText cents={conta.balanceCents} tone="semantic" />,
  }

  const colunaAcoes: Column<Account> = {
    key: 'acoes',
    header: 'Ações',
    headerHidden: true,
    align: 'end',
    width: 'min',
    render: (conta) => (
      <div className={styles.acoes}>
        <Button
          variant="quiet"
          size="sm"
          onClick={() => {
            setEmEdicao(conta)
            setDialogoAberto(true)
          }}
          aria-label={`Editar ${conta.name}`}
          iconStart={<PencilIcon size={16} />}
        >
          {''}
        </Button>
        <Button
          variant="quiet"
          size="sm"
          onClick={() => arquivar.mutate(conta)}
          aria-label={`${conta.archivedAt ? 'Desarquivar' : 'Arquivar'} ${conta.name}`}
          iconStart={conta.archivedAt ? <UnarchiveIcon size={16} /> : <ArchiveIcon size={16} />}
        >
          {''}
        </Button>
        <Button
          variant="quiet"
          size="sm"
          onClick={() => excluir.mutate(conta)}
          aria-label={`Excluir ${conta.name}`}
          iconStart={<TrashIcon size={16} />}
        >
          {''}
        </Button>
      </div>
    ),
  }

  const itens = contas.data?.items ?? []
  const movimentacao = contasDeMovimentacao(itens)
  const cartoes = cartoesDeCredito(itens)
  // Casa vazia mostra um convite só — o da conta, que é por onde se começa.
  const mostrarCartoes = contas.isPending || itens.length > 0
  const atributosDaLinha = (conta: Account) => ({
    'data-archived': conta.archivedAt ? 'true' : undefined,
  })

  return (
    <div className={styles.pagina}>
      <div className={styles.cabecalho}>
        <div>
          <h1 className={styles.titulo} ref={tituloRef} tabIndex={-1}>
            Contas
          </h1>
          <p className={styles.apoio}>Onde o dinheiro da casa está.</p>
        </div>
        <div className={styles.acoesDoTopo}>
          <label className={styles.alternador}>
            <input
              type="checkbox"
              checked={mostrarArquivadas}
              onChange={(event) => setMostrarArquivadas(event.target.checked)}
            />
            <span>Mostrar arquivadas</span>
          </label>
          <Button variant="primary" onClick={() => abrirNova()} iconStart={<PlusIcon size={18} />}>
            Nova conta
          </Button>
        </div>
      </div>

      {avisoDeUso ? (
        <div className={styles.aviso}>
          <Alert tone="warning" title="Não dá para excluir esta conta">
            {avisoDeUso}
          </Alert>
        </div>
      ) : null}

      {contas.isError ? (
        <Alert
          tone="error"
          title="Não foi possível carregar as contas."
          action={
            <Button onClick={() => void contas.refetch()} loading={contas.isFetching}>
              Tentar de novo
            </Button>
          }
        >
          {messageForError(contas.error)}
        </Alert>
      ) : (
        <>
          <Panel as="section" titleId="contas-movimentacao" padding="none">
            <h2 className={styles.tituloDaSecao} id="contas-movimentacao">
              Contas
            </h2>
            <DataTable
              caption="Contas da casa, com instituição, tipo e saldo"
              columns={[colunaNome, colunaTipo, colunaSaldo, colunaAcoes]}
              rows={movimentacao}
              rowKey={(conta) => conta.id}
              rowAttrs={atributosDaLinha}
              loading={contas.isPending}
              empty={
                <EmptyState
                  title="Nenhuma conta ainda."
                  description="Comece pela conta onde o dinheiro entra — normalmente a conta corrente. Depois some a carteira e o cartão."
                  action={
                    <Button
                      variant="primary"
                      onClick={() => abrirNova()}
                      iconStart={<PlusIcon size={18} />}
                    >
                      Criar a primeira conta
                    </Button>
                  }
                />
              }
              footer={
                movimentacao.length > 0 ? (
                  <tr>
                    <th scope="row" colSpan={2}>
                      Total das contas
                    </th>
                    <td data-align="end">
                      <MoneyText
                        cents={contas.data?.totalBalanceCents ?? 0}
                        tone="semantic"
                        emphasis="total"
                      />
                    </td>
                    <td />
                  </tr>
                ) : undefined
              }
            />
          </Panel>

          {mostrarCartoes ? (
            <Panel as="section" titleId="contas-cartoes" padding="none">
              <h2 className={styles.tituloDaSecao} id="contas-cartoes">
                Cartões de crédito
              </h2>
              {/* Sem rodapé: somar dívida de cartão com nada não responde a
                  pergunta nenhuma, e o servidor não publica esse total. */}
              <DataTable
                caption="Cartões de crédito da casa, com instituição, dias da fatura e saldo"
                columns={[{ ...colunaNome, header: 'Cartão' }, colunaSaldo, colunaAcoes]}
                rows={cartoes}
                rowKey={(conta) => conta.id}
                rowAttrs={atributosDaLinha}
                loading={contas.isPending}
                empty={
                  <EmptyState
                    title="Nenhum cartão de crédito cadastrado."
                    description="Cadastre o cartão para importar a fatura."
                    action={
                      <Button
                        variant="secondary"
                        onClick={() => abrirNova({ kind: 'credit_card' })}
                        iconStart={<PlusIcon size={18} />}
                      >
                        Criar cartão
                      </Button>
                    }
                  />
                }
              />
            </Panel>
          ) : null}
        </>
      )}

      <AccountDialog
        open={dialogoAberto}
        onClose={() => setDialogoAberto(false)}
        account={emEdicao}
        hoje={hoje}
        prefill={prefill}
      />
    </div>
  )
}

/** A segunda linha da célula de conta: instituição e, no cartão, os dias da
 *  fatura.
 *
 *  Por que uma linha de apoio e não uma coluna: instituição é **contexto**, não
 *  um número para comparar na vertical, e uma coluna a mais empurraria o saldo
 *  — que é o que se vem ver aqui — para a beira da tela. Por que não uma
 *  `Badge`: etiqueta neste app marca estado (arquivada, a vencer), e gastar a
 *  forma de estado com uma classificação a esvaziaria.
 *
 *  `other` não aparece: é o default de quem não informou, e repetir "Outras"
 *  linha após linha é ruído (`rotuloVisivelDaInstituicao`). Os dias só saem no
 *  cartão porque só lá significam alguma coisa — e é vê-los aqui que diz à
 *  pessoa se a importação da fatura vai sugerir as datas ou adivinhá-las. */
function detalheDaConta(conta: Account): string | undefined {
  const partes: string[] = []
  const banco = rotuloVisivelDaInstituicao(conta.institution)
  if (banco) partes.push(banco)
  if (ehCartao(conta)) {
    // `typeof` e não `!== null`: enquanto o campo não estiver na resposta de
    // todos os ambientes, `undefined` passaria pelo teste de nulo e escreveria
    // "fecha dia undefined" na tela.
    if (typeof conta.statementClosingDay === 'number') {
      partes.push(`fecha dia ${conta.statementClosingDay}`)
    }
    if (typeof conta.statementDueDay === 'number') {
      partes.push(`vence dia ${conta.statementDueDay}`)
    }
  }
  return partes.length > 0 ? partes.join(' · ') : undefined
}
