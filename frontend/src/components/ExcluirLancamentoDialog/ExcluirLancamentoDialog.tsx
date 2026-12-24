import { useEffect, useId, useState } from 'react'
import type { Transaction } from '@/api/types'
import { FormError } from '@/components/Alert/FormError'
import { Button } from '@/components/Button/Button'
import { Dialog } from '@/components/Dialog/Dialog'
import type { AlvoDoLancamento } from '@/lib/alvo'
import { dataCompleta } from '@/lib/civil'
import { ehPagamentoDeFatura, ehTransferencia } from '@/lib/kind'
import { formatarDinheiro } from '@/lib/money'
import styles from './ExcluirLancamentoDialog.module.css'

type Props = {
  /** O lançamento a excluir; `null` mantém o diálogo fechado. */
  lancamento: Transaction | null
  /** O lado que a tela mostra: escolhe as palavras. */
  alvo: AlvoDoLancamento
  /** A outra perna da transferência, quando ela está entre as linhas
   *  carregadas. Ausente não impede a exclusão — só muda o texto, que passa a
   *  falar de "a outra conta" em vez de nomeá-la. */
  contraparte?: Transaction | undefined
  onCancel: () => void
  onConfirm: () => void
  excluindo: boolean
  /** Erro da exclusão. Fica DENTRO do diálogo, que continua aberto. */
  erro?: string | undefined
}

/** Confirmação de exclusão de lançamento, de transferência, de pagamento de
 *  fatura e de compra no cartão.
 *
 *  Composição sobre o `Dialog` existente, e não um `ConfirmDialog` novo: o que
 *  muda entre os casos é o TEXTO, e texto não é motivo para criar
 *  componente.
 *
 *  A regra que este arquivo existe para cumprir: excluir uma perna de
 *  transferência apaga **o par inteiro** (ADR-016), e isso é dito em texto
 *  corrido no título e no corpo — não num ícone, não numa cor. O rótulo do
 *  botão destrutivo repete o escopo ("as duas pernas") porque é o último texto
 *  que a pessoa lê antes de clicar, e é o único que ela lê se estiver com
 *  pressa.
 *
 *  O corpo descreve o diálogo junto com a descrição (`aria-describedby`): a
 *  consequência — a dívida do cartão volta, as duas pernas somem — é ouvida ao
 *  abrir, e não só por quem percorre o conteúdo. */
export function ExcluirLancamentoDialog({
  lancamento,
  alvo,
  contraparte,
  onCancel,
  onConfirm,
  excluindo,
  erro,
}: Props) {
  const corpoId = useId()
  // O `<dialog>` fecha com animação e o conteúdo continua montado durante ela.
  // Sem lembrar do último alvo, o texto piscaria vazio no caminho de saída.
  const [ultimo, setUltimo] = useState<Transaction | null>(lancamento)
  useEffect(() => {
    if (lancamento) setUltimo(lancamento)
  }, [lancamento])

  const linha = lancamento ?? ultimo
  if (!linha) return null

  const texto = textoDoDialogo(linha, alvo, contraparte)

  return (
    <Dialog
      open={lancamento !== null}
      onClose={onCancel}
      title={texto.titulo}
      description={texto.descricao}
      describedBy={corpoId}
      footer={
        <>
          <Button variant="quiet" onClick={onCancel}>
            Cancelar
          </Button>
          <Button variant="danger" onClick={onConfirm} loading={excluindo}>
            {texto.botao}
          </Button>
        </>
      }
    >
      {/* Erro de exclusão não vira toast: o toast some, e a pessoa ficaria
          olhando um diálogo aberto sem saber se apagou ou não. Ele vira texto
          aqui, com os botões no lugar para tentar de novo. */}
      {erro ? (
        <FormError id="excluir-lancamento-erro" autoFocus={false}>
          {erro}
        </FormError>
      ) : null}
      <p className={styles.corpo} id={corpoId}>
        {texto.corpo}
      </p>
    </Dialog>
  )
}

type TextoDoDialogo = {
  titulo: string
  descricao: string
  corpo: string
  botao: string
}

function textoDoDialogo(
  linha: Transaction,
  alvo: AlvoDoLancamento,
  contraparte: Transaction | undefined,
): TextoDoDialogo {
  const valor = formatarDinheiro(Math.abs(linha.amountCents))
  const data = dataCompleta(linha.occurredOn)

  // Antes do teste de transferência: o `kind` do pagamento é `transfer_out`, e
  // ele é despesa. O cartão que recebeu não é nomeado (spec 0011 (f)).
  if (ehPagamentoDeFatura(linha)) {
    return {
      titulo: 'Excluir este pagamento de fatura?',
      descricao: [data, valor, linha.accountName].join(' · '),
      corpo: `O pagamento sai de Despesas e o saldo da conta é recalculado. A entrada no cartão também é apagada: a dívida do cartão volta a subir ${valor}.`,
      botao: 'Excluir pagamento',
    }
  }

  if (!ehTransferencia(linha.kind)) {
    const descricao = linha.description.trim()
    if (alvo === 'compra') {
      return {
        titulo: 'Excluir esta compra?',
        descricao: [descricao || 'Sem descrição', data, valor, linha.accountName].join(' · '),
        corpo: 'A compra sai da lista e dos gastos do mês, e a dívida do cartão é recalculada.',
        botao: 'Excluir compra',
      }
    }
    return {
      titulo: 'Excluir este lançamento?',
      descricao: [descricao || 'Sem descrição', data, valor, linha.accountName].join(' · '),
      corpo: 'O lançamento sai da lista e dos totais do mês, e o saldo da conta é recalculado.',
      botao: 'Excluir lançamento',
    }
  }

  // A direção do par vem do `kind`, não da ordem em que as linhas chegaram:
  // `transfer_out` é sempre a saída, `transfer_in` sempre a entrada.
  const origem = linha.kind === 'transfer_out' ? linha.accountName : contraparte?.accountName
  const destino = linha.kind === 'transfer_in' ? linha.accountName : contraparte?.accountName

  const temOsDoisNomes = origem !== undefined && destino !== undefined

  return {
    titulo: 'Excluir a transferência inteira?',
    descricao: temOsDoisNomes
      ? [data, valor, `${origem} → ${destino}`].join(' · ')
      : [data, valor, linha.accountName].join(' · '),
    corpo: temOsDoisNomes
      ? `Este lançamento é uma das duas pernas de uma transferência. Excluir aqui apaga as duas: a saída de ${valor} da ${origem} e a entrada de ${valor} no ${destino}. Os saldos das duas contas são recalculados.`
      : `Este lançamento é uma das duas pernas de uma transferência. Excluir aqui apaga as duas: a saída de ${valor} e a entrada de ${valor} na outra conta. Os saldos das duas contas são recalculados.`,
    botao: 'Excluir as duas pernas',
  }
}
