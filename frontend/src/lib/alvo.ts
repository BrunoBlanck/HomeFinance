import { citarPalavra } from './keywords'

/** De que lado está a linha que a pessoa edita (spec 0011).
 *
 *  Na movimentação se diz "lançamento"; no cartão, "compra". O editor de
 *  categoria, a categorização automática e a exclusão são os mesmos componentes
 *  nos dois lados, e recebem isto da tela. */
export type AlvoDoLancamento = 'lancamento' | 'compra'

/** O que a falha parcial precisa para escolher a frase. */
type Falha = {
  palavra: string
  /** A categoria escolhida. */
  nome: string
  /** `true` quando a linha já tinha categoria. */
  trocando: boolean
  /** A categoria de onde a linha saiu; `null` quando não há nome a citar. */
  nomeAnterior: string | null
}

type PalavrasDoAlvo = {
  /** Descrição do diálogo; recebe "Setembro de 2026". */
  descricaoDoDialogo: (mes: string) => string
  rotuloDeCategorizar: (quantos: number) => string
  tituloDoVazio: string
  /** Recebe quantos continuam sem categoria; zero é "não há pendência". */
  descricaoDoVazio: (semCategoria: number) => string
  verOMotivo: (quantos: number) => string
  captionSemCategoria: string
  /** O número é o que o SERVIDOR devolveu — nunca o da prévia. */
  toastDoDialogo: (categorizados: number) => string
  dicaDaFicha: (palavra: string, categoria: string, mes: string) => string
  /** Sem ponto final: o editor compõe a frase. */
  categorizado: (categoria: string) => string
  /** O trecho com o número real dos OUTROS, já com ponto final. */
  outros: (categorizados: number, mes: string) => string
  /** A palavra entrou na categoria, a linha não. */
  falhaNaLinha: (falha: Falha) => string
  /** A palavra e a linha entraram, o resto do mês não. */
  falhaNoMes: (falha: Falha) => string
}

/** Todas as frases que mudam com o alvo, numa tabela só (docs/DESIGN.md, spec
 *  0011 (d)).
 *
 *  Frases inteiras, e não um substantivo injetado: "lançamento" é masculino e
 *  "compra" é feminino, e a troca atravessa artigo, pronome e particípio. */
export const PALAVRAS_DO_ALVO: Record<AlvoDoLancamento, PalavrasDoAlvo> = {
  lancamento: {
    descricaoDoDialogo: (mes) =>
      `${mes} · aplica as palavras-chave das categorias aos lançamentos sem categoria. O que já tem categoria não muda.`,
    rotuloDeCategorizar: (quantos) =>
      quantos === 1 ? 'Categorizar 1 lançamento' : `Categorizar ${quantos} lançamentos`,
    tituloDoVazio: 'Nenhum lançamento receberia categoria.',
    descricaoDoVazio: (semCategoria) => {
      if (semCategoria === 0) return 'Todos os lançamentos deste mês já têm categoria.'
      const destes = semCategoria === 1 ? 'deste lançamento' : `destes ${semCategoria} lançamentos`
      return `As palavras-chave cadastradas não batem com as descrições ${destes}. Cadastre nas categorias o nome do estabelecimento como ele aparece no extrato.`
    },
    verOMotivo: (quantos) =>
      quantos === 1 ? 'Ver o lançamento e o motivo' : `Ver os ${quantos} lançamentos e o motivo`,
    captionSemCategoria: 'Lançamentos que continuam sem categoria e o motivo',
    toastDoDialogo: (categorizados) => {
      if (categorizados === 0) return 'Nada foi categorizado — os lançamentos já tinham categoria.'
      if (categorizados === 1) return '1 lançamento categorizado.'
      return `${categorizados} lançamentos categorizados.`
    },
    dicaDaFicha: (palavra, categoria, mes) =>
      `${citarPalavra(palavra)} vira palavra-chave de ${categoria} — vale para os outros lançamentos sem categoria de ${mes} e para as próximas importações.`,
    categorizado: (categoria) => `Lançamento categorizado como ${categoria}`,
    outros: (categorizados, mes) => {
      if (categorizados === 0) return `nenhum outro lançamento de ${mes} categorizado.`
      if (categorizados === 1) return `mais 1 lançamento de ${mes} categorizado.`
      return `mais ${categorizados} lançamentos de ${mes} categorizados.`
    },
    falhaNaLinha: (falha) =>
      `${citarPalavra(falha.palavra)} adicionada a ${falha.nome}, mas ${ondeFicou(falha, 'o lançamento não foi categorizado', 'o lançamento')}. Tente de novo.`,
    falhaNoMes: ({ palavra, nome, trocando }) =>
      trocando
        ? `${citarPalavra(palavra)} adicionada e categoria trocada para ${nome}, mas os outros do mês não foram categorizados — use Categorizar automaticamente na faixa.`
        : `${citarPalavra(palavra)} adicionada e lançamento categorizado, mas os outros do mês não foram — use Categorizar automaticamente na faixa.`,
  },
  compra: {
    descricaoDoDialogo: (mes) =>
      `${mes} · aplica as palavras-chave das categorias às compras no cartão sem categoria. O que já tem categoria não muda.`,
    rotuloDeCategorizar: (quantos) =>
      quantos === 1 ? 'Categorizar 1 compra' : `Categorizar ${quantos} compras`,
    tituloDoVazio: 'Nenhuma compra receberia categoria.',
    descricaoDoVazio: (semCategoria) => {
      if (semCategoria === 0) return 'Todas as compras deste mês já têm categoria.'
      const destas = semCategoria === 1 ? 'desta compra' : `destas ${semCategoria} compras`
      return `As palavras-chave cadastradas não batem com as descrições ${destas}. Cadastre nas categorias o nome do estabelecimento como ele aparece na fatura.`
    },
    verOMotivo: (quantos) =>
      quantos === 1 ? 'Ver a compra e o motivo' : `Ver as ${quantos} compras e o motivo`,
    captionSemCategoria: 'Compras que continuam sem categoria e o motivo',
    toastDoDialogo: (categorizadas) => {
      if (categorizadas === 0) return 'Nada foi categorizado — as compras já tinham categoria.'
      if (categorizadas === 1) return '1 compra categorizada.'
      return `${categorizadas} compras categorizadas.`
    },
    dicaDaFicha: (palavra, categoria, mes) =>
      `${citarPalavra(palavra)} vira palavra-chave de ${categoria} — vale para as outras compras no cartão sem categoria de ${mes} e para as próximas importações.`,
    categorizado: (categoria) => `Compra categorizada como ${categoria}`,
    outros: (categorizadas, mes) => {
      if (categorizadas === 0) return `nenhuma outra compra de ${mes} categorizada.`
      if (categorizadas === 1) return `mais 1 compra de ${mes} categorizada.`
      return `mais ${categorizadas} compras de ${mes} categorizadas.`
    },
    falhaNaLinha: (falha) =>
      `${citarPalavra(falha.palavra)} adicionada a ${falha.nome}, mas ${ondeFicou(falha, 'a compra não foi categorizada', 'a compra')}. Tente de novo.`,
    falhaNoMes: ({ palavra, nome, trocando }) =>
      trocando
        ? `${citarPalavra(palavra)} adicionada e categoria trocada para ${nome}, mas as outras do mês não foram categorizadas — use Categorizar automaticamente em Gastos no cartão.`
        : `${citarPalavra(palavra)} adicionada e compra categorizada, mas as outras do mês não foram — use Categorizar automaticamente em Gastos no cartão.`,
  },
}

/** Em modo trocar a frase diz ONDE a linha ficou — "continua em Transporte" —,
 *  que é a informação que falta a quem acabou de mandar tirá-la de lá. */
function ondeFicou(
  { trocando, nomeAnterior }: Falha,
  naoCategorizado: string,
  sujeito: string,
): string {
  if (!trocando) return naoCategorizado
  return nomeAnterior ? `${sujeito} continua em ${nomeAnterior}` : 'a categoria não foi trocada'
}
