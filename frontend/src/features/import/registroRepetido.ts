import { ApiError } from '@/api/client'
import type { ImportRow } from '@/api/types'
import { civilValida, dataCurta } from '@/lib/civil'
import { formatarDinheiro } from '@/lib/money'
import type { OrigemDaImportacao } from '@/lib/navigation'
import type { Escolhas } from './decisoes'

/** O lançamento que já existe na outra conta e barrou uma linha (spec 0011 §15).
 *
 *  - `existing_transfer`: já é perna de um par, então a linha não tem o que
 *    acrescentar;
 *  - `existing_transaction`: receita ou despesa ainda sem par, que pode ser
 *    juntada depois. */
export type RegistroRepetido = {
  motivo: 'existing_transfer' | 'existing_transaction'
  data: string
  valorCents: number
}

/** As linhas barradas, por `rowId`. */
export type LinhasBarradas = Readonly<Record<string, RegistroRepetido>>

export function ehRegistroRepetido(erro: unknown): erro is ApiError {
  return erro instanceof ApiError && erro.code === 'IMPORT_TRANSFER_ALREADY_RECORDED'
}

/** Frase para a recusa que não aponta nenhuma linha que esta tela conheça. */
export const MSG_REPETIDO_SEM_LINHA =
  'Nada foi importado: um dos registros já existe na outra conta. Confira as linhas que você mandou registrar.'

/** Lê `fields` da recusa. Uma linha só vale com as três chaves bem formadas: sem
 *  data ou valor o aviso não diria contra o quê comparar. */
export function lerBarradas(
  fields: Readonly<Record<string, string>>,
  linhas: readonly ImportRow[],
): LinhasBarradas {
  const barradas: Record<string, RegistroRepetido> = {}
  for (const { id } of linhas) {
    const motivo = fields[`${id}.reason`]
    if (motivo !== 'existing_transfer' && motivo !== 'existing_transaction') continue
    const data = fields[`${id}.occurredOn`]
    const centavos = fields[`${id}.amountCents`]
    if (!data || !civilValida(data) || !centavos || !/^\d{1,15}$/.test(centavos)) continue
    barradas[id] = { motivo, data, valorCents: Number(centavos) }
  }
  return barradas
}

/** As barradas depois de uma recusa: as novas, mais as que a pessoa já liberou.
 *  A liberada não volta na resposta, e sem o registro dela a linha perderia a
 *  explicação de por que está como "mesmo assim". */
export function juntarBarradas(
  anteriores: LinhasBarradas,
  novas: LinhasBarradas,
  escolhas: Escolhas,
): LinhasBarradas {
  const liberadas = Object.entries(anteriores).filter(([id]) => escolhas[id]?.mesmoAssim)
  return { ...Object.fromEntries(liberadas), ...novas }
}

/** Como a linha entra se for importada sozinha. */
export function comoLancamentoComum(linha: ImportRow, origem: OrigemDaImportacao): string {
  if (linha.status === 'pagamento_de_fatura' && origem === 'fatura') return 'crédito do cartão'
  return linha.kind === 'income' ? 'receita comum' : 'despesa comum'
}

/** O texto da linha barrada: o que já existe, com data e valor, e as saídas. */
export function explicacaoDoRepetido(
  linha: ImportRow,
  repetido: RegistroRepetido,
  opcoes: { conta: string | undefined; origem: OrigemDaImportacao; liberada: boolean },
): string {
  const onde = opcoes.conta ? `Em ${opcoes.conta} já existe` : 'Na outra conta já existe'
  const oQue =
    repetido.motivo === 'existing_transfer'
      ? 'um pagamento ou transferência'
      : 'um lançamento sem par'
  const fato = `${onde} ${oQue} de ${formatarDinheiro(repetido.valorCents)} em ${dataCurta(repetido.data)}.`

  if (opcoes.liberada) return `${fato} Esta linha será registrada mesmo assim.`
  if (repetido.motivo === 'existing_transfer')
    return `${fato} Se é o mesmo, não importe esta linha.`
  return `${fato} Se é o mesmo, importe esta linha como ${comoLancamentoComum(linha, opcoes.origem)} e depois use Reprocessar transferências, que junta os dois pela palavra-chave da conta. Ou não importe.`
}
