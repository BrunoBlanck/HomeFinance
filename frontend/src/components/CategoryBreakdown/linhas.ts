import type { CategoryReportBucket, CategoryReportGroup } from '@/api/types'
import type { GrupoDaRosca, PapelDaFatia } from '../DonutChart/DonutChart'

/** Uma linha PLANA da tabela: grupo, subcategoria ou o "Sem subcategoria" do
 *  grupo. A hierarquia é de dois níveis e a indentação já a mostra — um
 *  `<tbody>` por grupo repetiria o nome como cabeçalho e depois como linha. */
export type LinhaDoRelatorio = {
  chave: string
  /** O que o servidor diz que a linha é. É daqui, e nunca de `categoryId`, que
   *  saem o nome e o link: `categoryId` é nulo em `uncategorized` **e** em
   *  `card_payment` (spec 0011). Subcategoria e "Sem subcategoria" são sempre
   *  `category`. */
  bucket: CategoryReportBucket
  tipo: 'grupo' | 'filha' | 'direta'
  nome: string
  /** O nome do grupo, para o prefixo `sr-only` das linhas recuadas. */
  grupo: string
  /** A chave do GRUPO a que a linha pertence — a própria, no caso do grupo.
   *
   *  É por ela que a tabela decide o que aparece com o grupo aberto. Chave, e
   *  não nome: dois grupos podem se chamar igual depois de um renomear, e o
   *  estado de expansão não pode confundi-los. */
  chaveDoGrupo: string
  /** O id da categoria desta linha, ou `null` quando ela não tem uma para
   *  filtrar: "Sem categoria", "Pagamento de fatura" e "Sem subcategoria". */
  categoryId: string | null
  /** Só no grupo: ele tem linhas embaixo para abrir? Grupo folha não vira
   *  disclosure — um botão que não abre nada é um botão que mente. */
  temFilhas?: boolean | undefined
  arquivada: boolean
  cents: number
  count: number
  shareBp: number
  papel?: PapelDaFatia | undefined
}

/** O grupo como fatia da rosca. */
export function paraFatia(grupo: CategoryReportGroup): GrupoDaRosca {
  return {
    key: chaveDoGrupo(grupo),
    label: nomeDoGrupo(grupo),
    cents: grupo.totalCents,
    shareBp: grupo.shareBp,
    ...(grupo.bucket === 'uncategorized' ? { pendente: true } : {}),
    ...(grupo.bucket === 'card_payment' ? { foraDasCategorias: true } : {}),
  }
}

/** `switch` exaustivo sem `default`: um `bucket` novo no contrato é erro de
 *  compilação aqui, não uma linha com o nome e a chave de outra. */
function chaveDoGrupo(grupo: CategoryReportGroup): string {
  switch (grupo.bucket) {
    case 'category':
      // Nulo aqui seria quebra de contrato; a chave própria só impede que a
      // linha colida com um dos dois baldes.
      return grupo.categoryId ?? 'categoria-sem-id'
    case 'uncategorized':
      return 'sem-categoria'
    case 'card_payment':
      return 'pagamento-de-fatura'
  }
}

function nomeDoGrupo(grupo: CategoryReportGroup): string {
  switch (grupo.bucket) {
    case 'category':
      return grupo.name ?? 'Categoria sem nome'
    case 'uncategorized':
      return 'Sem categoria'
    case 'card_payment':
      return 'Pagamento de fatura'
  }
}

/** As linhas de um grupo, na ordem em que aparecem na tabela. */
export function linhasDoGrupo(
  grupo: CategoryReportGroup,
  papelPorChave: ReadonlyMap<string, PapelDaFatia>,
): LinhaDoRelatorio[] {
  const chave = chaveDoGrupo(grupo)
  const nome = nomeDoGrupo(grupo)
  const papel = papelPorChave.get(chave)

  // O grupo só é "abrível" quando tem linha embaixo: as filhas, mais a linha
  // "Sem subcategoria" quando ela existe. É a MESMA conjunção que decide as
  // linhas logo abaixo — uma segunda regra aqui divergiria no dia em que a de
  // baixo mudasse.
  const temDireta = grupo.children.length > 0 && grupo.directCount > 0
  const temFilhas = grupo.children.length > 0 || temDireta

  const linhas: LinhaDoRelatorio[] = [
    {
      chave: `g:${chave}`,
      tipo: 'grupo',
      bucket: grupo.bucket,
      nome,
      grupo: nome,
      chaveDoGrupo: chave,
      categoryId: grupo.categoryId,
      ...(temFilhas ? { temFilhas: true } : {}),
      arquivada: grupo.archivedAt !== null,
      cents: grupo.totalCents,
      count: grupo.count,
      shareBp: grupo.shareBp,
      ...(papel ? { papel } : {}),
    },
  ]

  for (const filha of grupo.children) {
    linhas.push({
      chave: `f:${filha.categoryId}`,
      tipo: 'filha',
      bucket: 'category',
      nome: filha.name,
      grupo: nome,
      chaveDoGrupo: chave,
      categoryId: filha.categoryId,
      arquivada: filha.archivedAt !== null,
      cents: filha.totalCents,
      count: filha.count,
      shareBp: filha.shareBp,
    })
  }

  // "Sem subcategoria" só quando o grupo TEM filhas e há lançamento direto
  // nele: num grupo folha a linha repetiria o próprio grupo.
  if (temDireta) {
    linhas.push({
      chave: `d:${chave}`,
      tipo: 'direta',
      bucket: 'category',
      nome: 'Sem subcategoria',
      grupo: nome,
      chaveDoGrupo: chave,
      categoryId: null,
      arquivada: false,
      cents: grupo.directCents,
      count: grupo.directCount,
      shareBp: grupo.directShareBp,
    })
  }

  return linhas
}
