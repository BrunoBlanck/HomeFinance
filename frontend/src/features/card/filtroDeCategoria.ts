import type { Category, CategoryTree } from '@/api/types'
import type { SelectOption } from '@/components/Select/Select'
import { NATUREZAS_DO_LADO } from '@/lib/categories'

/** O valor da opção `Sem categoria`. Não é UUID, então nunca colide com o id de
 *  uma categoria. */
export const SEM_CATEGORIA = 'sem-categoria'

function nomeDe(categoria: Category): string {
  return categoria.archivedAt === null ? categoria.name : `${categoria.name} (arquivada)`
}

/** As opções do filtro de `/cartao/compras` (docs/DESIGN.md, spec 0011 (c)).
 *
 *  Difere de `opcoesDeCategoria`, que serve para ATRIBUIR: filtrar pode ser pelo
 *  grupo inteiro e por categoria arquivada, porque o relatório leva às duas.
 *
 *  `selecionada` é o id que veio da URL. Se a árvore não o tem, ele entra com um
 *  rótulo genérico: sem isso o campo diria "Todas as categorias" sobre uma lista
 *  filtrada. */
export function opcoesDoFiltro(
  arvore: CategoryTree | undefined,
  selecionada: string | undefined,
): SelectOption[] {
  const opcoes: SelectOption[] = [{ value: SEM_CATEGORIA, label: 'Sem categoria' }]

  for (const natureza of NATUREZAS_DO_LADO.expense) {
    for (const grupo of arvore?.[natureza] ?? []) {
      if (grupo.children.length === 0) {
        opcoes.push({ value: grupo.id, label: nomeDe(grupo) })
        continue
      }
      const rotulo = nomeDe(grupo)
      opcoes.push({
        value: grupo.id,
        label: `${grupo.name} (grupo inteiro)${grupo.archivedAt === null ? '' : ' (arquivada)'}`,
        group: rotulo,
      })
      for (const filha of grupo.children) {
        opcoes.push({ value: filha.id, label: nomeDe(filha), group: rotulo })
      }
    }
  }

  if (selecionada && !opcoes.some((opcao) => opcao.value === selecionada)) {
    opcoes.push({ value: selecionada, label: 'Categoria selecionada' })
  }
  return opcoes
}
