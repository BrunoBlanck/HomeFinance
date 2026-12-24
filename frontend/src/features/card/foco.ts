import { type RefObject, useEffect, useRef } from 'react'

/** `true` quando ninguém tem o foco: o elemento que o tinha saiu da tela.
 *
 *  Um diálogo que acabou de fechar conta como perda: o navegador só tira o foco
 *  de dentro dele na próxima renderização. */
export function focoSePerdeu(): boolean {
  const ativo = document.activeElement
  return ativo === null || ativo === document.body || ativo.closest('dialog:not([open])') !== null
}

/** Leva o foco ao `<h1>` quando um controle some com o foco nele.
 *
 *  É o caso do `Categorizar automaticamente`: o diálogo devolve o foco ao botão,
 *  e o botão desaparece assim que a última pendência é paga. `quadro` identifica
 *  o dado na tela; sumir por troca de mês ou de filtro não mexe no foco. */
export function useFocoQuandoSome(
  presente: boolean,
  quadro: string,
  titulo: RefObject<HTMLElement | null>,
): void {
  const anterior = useRef({ presente, quadro })

  useEffect(() => {
    const { presente: estava, quadro: quadroAnterior } = anterior.current
    anterior.current = { presente, quadro }
    if (estava && !presente && quadro === quadroAnterior && focoSePerdeu()) {
      titulo.current?.focus()
    }
  }, [presente, quadro, titulo])
}
