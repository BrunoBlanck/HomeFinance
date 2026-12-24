import { expect, type Locator, type Page, test } from '@playwright/test'
import { BASE_URL } from './support/ambiente'
import { entrarComContaNova } from './support/sessao'

/** Movimentação e cartão nunca na mesma visualização (spec 0011), ponta a ponta:
 *  extrato, pagamento registrado para o cartão, fatura, e o menu Cartão inteiro.
 *
 *  Casa PRÓPRIA: os números são literais. Descrições inventadas de propósito,
 *  para a semente de categorias não alcançá-las. Roda em série: cada teste
 *  continua a história do anterior. */

test.describe.configure({ mode: 'serial' })

const CONTA = 'Conta Isolada QA'
const CARTAO = 'Plastico Isolado QA'
const MES = '2026-09'
const CATEGORIA = 'QA Compras'

const LINHAS_DA_CONTA = [
  { dia: '02', valor: '5000.00', id: '01', descricao: 'TARVIN QA CONTA' },
  { dia: '03', valor: '-300.00', id: '02', descricao: 'DORNEK QA CONTA' },
  { dia: '04', valor: '-200.00', id: '03', descricao: 'CDB 15 DIAS QA' },
  { dia: '10', valor: '-450.00', id: '04', descricao: 'Pagamento de fatura' },
]

const COMPRAS = [
  { data: '2026-09-02', titulo: 'ZUMBRA QA PLASTICO', valor: '123,47' },
  { data: '2026-09-03', titulo: 'VRANDIX QA PLASTICO', valor: '45,61' },
  { data: '2026-09-04', titulo: 'GLIMPO QA PLASTICO', valor: '78,93' },
]

/** O que denuncia o cartão numa tela de movimentação: o nome dele, a marca das
 *  descrições e o valor de cada compra. O valor do pagamento não entra: ele é
 *  dos dois lados. */
const RASTRO_DO_CARTAO = /plastico|123,47|45,61|78,93|248,01/i
const RASTRO_DA_CONTA = /Isolada|QA CONTA|CDB 15|5\.000,00|300,00/i

const EXTRATO = `Data,Valor,Identificador,Descrição\n${LINHAS_DA_CONTA.map(
  (l) =>
    `${l.dia}/09/2026,${l.valor},55555555-5555-4555-8555-5555555555${l.id},${l.descricao}\n`,
).join('')}`

const FATURA = `date,title,amount\n${COMPRAS.map((c) => `${c.data},${c.titulo},"${c.valor}"\n`).join(
  '',
)}2026-09-10,Pagamento recebido,"-450,00"\n`

let page: Page

test.beforeAll(async ({ browser }) => {
  const contexto = await browser.newContext({
    baseURL: BASE_URL,
    locale: 'pt-BR',
    timezoneId: 'America/Sao_Paulo',
  })
  page = await contexto.newPage()
  await entrarComContaNova(page, 'QA Isolamento')
})

test.afterAll(async () => {
  await page
    ?.context()
    .close()
    .catch(() => {})
})

function csv(name: string, conteudo: string) {
  return { name, mimeType: 'text/csv', buffer: Buffer.from(conteudo, 'utf-8') }
}

async function criarConta(nome: string, tipo: 'checking' | 'credit_card'): Promise<void> {
  await page.goto('/contas')
  await page.getByRole('button', { name: 'Nova conta', exact: true }).click()
  const dialogo = page.locator('dialog[open]')
  await dialogo.getByLabel('Nome').fill(nome)
  await dialogo.getByLabel('Tipo').selectOption(tipo)
  await dialogo.getByRole('button', { name: 'Criar conta' }).click()
  await expect(page.getByRole('row', { name: new RegExp(nome) })).toBeVisible()
}

function compra(titulo: string): Locator {
  return page.getByRole('row', { name: new RegExp(titulo) })
}

/** Espera a tela com dado e devolve o texto do `<main>`, o do leitor de tela
 *  inclusive. `pronto` é o que só existe depois da resposta: sem ele, "não
 *  aparece" passaria numa tela ainda carregando. */
async function conteudoDe(caminho: string, pronto: (main: Locator) => Locator): Promise<string> {
  await page.goto(caminho)
  const main = page.getByRole('main')
  await expect(pronto(main).filter({ visible: true }).first()).toBeVisible()
  await expect(main.locator('[aria-busy="true"]')).toHaveCount(0)
  return (await main.textContent()) ?? ''
}

async function semRolagemHorizontal(onde: string): Promise<void> {
  const sobra = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(sobra, onde).toBeLessThanOrEqual(0)
}

/** Todas as telas de movimentação, com o que prova que cada uma carregou. */
async function conferirMovimentacaoSemCartao(): Promise<void> {
  const telas: [string, (main: Locator) => Locator][] = [
    [`/?mes=${MES}`, (m) => m.getByText('750,00')],
    [`/lancamentos?mes=${MES}`, (m) => m.getByRole('row', { name: /DORNEK QA CONTA/ })],
    [`/lancamentos?mes=${MES}&tipo=despesas`, (m) => m.getByRole('row', { name: /DORNEK/ })],
    [
      `/lancamentos?mes=${MES}&tipo=pagamentos-de-fatura`,
      (m) => m.getByRole('row', { name: /Pagamento de fatura/ }),
    ],
    [`/relatorios/categorias?mes=${MES}`, (m) => m.getByRole('row', { name: /Pagamento de fatura/ })],
    [`/transferencias?mes=${MES}`, (m) => m.getByText(/Nenhuma transferência entre/)],
    [`/investimentos?mes=${MES}`, (m) => m.getByText('200,00')],
  ]
  for (const [caminho, pronto] of telas) {
    expect(await conteudoDe(caminho, pronto), caminho).not.toMatch(RASTRO_DO_CARTAO)
    await semRolagemHorizontal(caminho)
  }
}

test('o extrato entra com o pagamento registrado para o cartão', async () => {
  await criarConta(CONTA, 'checking')
  await criarConta(CARTAO, 'credit_card')

  await page.goto('/importar')
  const conta = page.getByRole('combobox', { name: 'Conta', exact: true })
  // Conta e cartão nunca dividem a lista.
  await expect(conta.locator('option', { hasText: CONTA })).toHaveCount(1)
  await expect(conta.locator('option', { hasText: CARTAO })).toHaveCount(0)
  await conta.selectOption({ label: CONTA })
  await page.getByLabel('Arquivo do extrato').setInputFiles(csv('NU_setembro.csv', EXTRATO))
  await page.getByRole('button', { name: 'Analisar arquivo' }).click()
  await expect(
    page.getByRole('heading', { level: 1, name: 'Revisar o que vai entrar' }),
  ).toBeVisible()

  const decisao = page.getByRole('combobox', { name: /^Decisão para Pagamento de fatura,/ })
  await expect(decisao).toHaveValue('skip')
  await decisao.selectOption({ label: 'Registrar o pagamento de um cartão…' })
  const destino = page.getByRole('combobox', { name: /^Cartão que recebeu o pagamento de/ })
  await expect(destino.locator('option', { hasText: CONTA })).toHaveCount(0)
  await destino.selectOption({ label: CARTAO })

  await page.getByRole('button', { name: 'Importar 4 lançamentos' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Importação concluída' })).toBeVisible()
})

test('a fatura entra vinculada ao pagamento, e o fim leva às compras', async () => {
  // A palavra da conta é o que liga "Pagamento recebido" à perna já registrada.
  await page.goto('/contas')
  await page.getByRole('button', { name: `Editar ${CONTA}` }).click()
  const edicao = page.locator('dialog[open]')
  const palavras = edicao.getByLabel('Palavras-chave', { exact: true })
  await palavras.fill('pagamento recebido')
  await palavras.press('Enter')
  await edicao.getByRole('button', { name: 'Salvar' }).click()
  await expect(edicao).toHaveCount(0)

  await page.goto('/importar')
  await page.getByRole('radio', { name: 'Fatura do cartão' }).check()
  const cartao = page.getByRole('combobox', { name: 'Cartão de crédito', exact: true })
  await expect(cartao.locator('option', { hasText: CONTA })).toHaveCount(0)
  await cartao.selectOption({ label: CARTAO })
  await page.getByLabel('Arquivo da fatura').setInputFiles(csv('Nubank_setembro.csv', FATURA))
  await page.getByRole('button', { name: 'Analisar arquivo' }).click()
  await expect(
    page.getByRole('heading', { level: 1, name: 'Revisar o que vai entrar' }),
  ).toBeVisible()

  // O dinheiro já entrou no cartão pelo extrato: o servidor reconhece a perna.
  await expect(
    page.getByRole('combobox', { name: /^Decisão para Pagamento recebido,/ }),
  ).toHaveValue('link')

  await page.getByLabel('Competência').selectOption(MES)
  await page.getByLabel('Fechamento').fill('2026-09-05')
  await page.getByLabel('Vencimento').fill('2026-09-12')
  await page.getByRole('button', { name: 'Importar 3 lançamentos · 1 vinculado' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Importação concluída' })).toBeVisible()

  await page.getByRole('button', { name: 'Ver as compras de setembro' }).click()
  await expect(page).toHaveURL(new RegExp(`/cartao/compras\\?mes=${MES}`))
  for (const { titulo } of COMPRAS) await expect(compra(titulo)).toBeVisible()
  await expect(page.getByText(/248,01 em 3 compras$/)).toBeVisible()
})

for (const [nome, largura, altura] of [
  ['desktop', 1280, 720],
  ['375 px', 375, 812],
] as const) {
  test(`${nome}: nenhuma tela mostra os dois lados`, async () => {
    await page.setViewportSize({ width: largura, height: altura })
    await conferirMovimentacaoSemCartao()

    // Despesas com o pagamento, o mesmo número em três telas; o aporte fora.
    await page.goto(`/?mes=${MES}`)
    const resumo = page.getByRole('region', { name: 'Resumo de setembro' })
    await expect(resumo.locator('dl dd').nth(1)).toContainText('750,00')
    await page.goto(`/relatorios/categorias?mes=${MES}`)
    await expect(page.getByText(/750,00 em 2 lançamentos$/)).toBeVisible()
    await page.getByRole('link', { name: 'Ver os pagamentos de fatura de setembro' }).click()
    await expect(page).toHaveURL(/tipo=pagamentos-de-fatura/)
    await expect(page.locator('p > span').filter({ hasText: /^Saiu/ })).toContainText('450,00')

    // E o inverso: nada da conta no menu Cartão. O pagamento já pareado não é
    // crédito, então a linha de créditos nem existe.
    for (const caminho of [`/cartao?mes=${MES}`, `/cartao/compras?mes=${MES}`]) {
      const texto = await conteudoDe(caminho, (m) => m.getByText(/em 3 compras$/))
      expect(texto, caminho).not.toMatch(RASTRO_DA_CONTA)
      expect(texto, caminho).not.toMatch(/450,00|Créditos no cartão/)
      await semRolagemHorizontal(caminho)
    }

    // Em Contas os dois existem, em seções próprias, e nenhum total os soma.
    await page.goto(`/contas?mes=${MES}`)
    const contas = page.getByRole('region', { name: 'Contas', exact: true })
    const cartoes = page.getByRole('region', { name: 'Cartões de crédito', exact: true })
    await expect(contas.getByRole('row', { name: /Total das contas/ })).toContainText('4.050,00')
    await expect(contas).not.toContainText(CARTAO)
    // −248,01 em compras + 450,00 pagos.
    await expect(cartoes.getByRole('row', { name: new RegExp(CARTAO) })).toContainText('201,99')
    await expect(cartoes).not.toContainText(CONTA)
    await semRolagemHorizontal('/contas')
  })
}

test('conta de cartão na URL da movimentação é "não encontramos"', async () => {
  const pedido = page.waitForResponse((r) => new URL(r.url()).pathname.endsWith('/accounts'))
  await page.goto('/contas')
  const { items } = (await (await pedido).json()) as { items: { id: string; name: string }[] }
  const id = items.find((conta) => conta.name === CARTAO)?.id
  expect(id).toBeTruthy()

  for (const tela of ['lancamentos', 'transferencias']) {
    await page.goto(`/${tela}?mes=${MES}&conta=${id}`)
    await expect(page.getByText('Não encontramos esta conta.')).toBeVisible()
    await expect(page.getByRole('main')).not.toContainText(RASTRO_DO_CARTAO)
  }
})

test('375 px: do menu Cartão à compra, corrigir a categoria e excluir', async () => {
  await page.setViewportSize({ width: 375, height: 812 })
  await page.goto('/categorias')
  await page.getByRole('button', { name: 'Novo grupo', exact: true }).click()
  const novo = page.locator('dialog[open]')
  await novo.getByLabel('Nome').fill(CATEGORIA)
  await novo.getByLabel('Natureza').selectOption('expense')
  await novo.getByRole('button', { name: /^Criar/ }).click()
  await expect(novo).toHaveCount(0)

  await page.goto(`/?mes=${MES}`)
  await page.getByRole('link', { name: 'Cartão', exact: true }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Gastos no cartão' })).toBeFocused()
  await page
    .getByRole('link', { name: 'Categorizar as compras sem categoria de setembro' })
    .click()
  await expect(page).toHaveURL(/semCategoria=1/)
  await expect(page.getByText(/em 3 compras$/)).toBeVisible()

  // Corrigir: só o cartão é chamado, e a linha sai do filtro.
  const controle = page
    .getByRole('button', { name: /^Sem categoria\. Categorizar ZUMBRA QA PLASTICO,/ })
    .filter({ visible: true })
  await controle.click()
  const editor = page.getByRole('group', { name: /ZUMBRA QA PLASTICO/ })
  await editor.getByRole('combobox').selectOption({ label: CATEGORIA })
  await editor.getByRole('button', { name: 'Categorizar', exact: true }).click()
  await expect(page.getByText(`Compra categorizada como ${CATEGORIA}.`)).toBeVisible()
  await expect(compra('ZUMBRA QA PLASTICO')).toHaveCount(0)
  await expect(page.getByText(/124,54 em 2 compras$/)).toBeVisible()

  // O relatório separa a categoria, e o link dela abre o mesmo dinheiro.
  await page.getByRole('link', { name: 'Ver por categoria' }).click()
  await page.getByRole('link', { name: `Ver as compras de ${CATEGORIA} em setembro` }).click()
  await expect(page.getByText(/123,47 em 1 compra$/)).toBeVisible()
  await expect(compra('ZUMBRA QA PLASTICO')).toBeVisible()

  // Excluir: a compra sai e a dívida acompanha.
  await page.getByRole('button', { name: /^Excluir ZUMBRA QA PLASTICO,/ }).click()
  const dialogo = page.locator('dialog[open]')
  await expect(dialogo.getByRole('heading', { name: 'Excluir esta compra?' })).toBeVisible()
  await dialogo.getByRole('button', { name: 'Excluir compra' }).click()
  await expect(page.getByText('Compra excluída.')).toBeVisible()
  await expect(page.getByText(`Nenhuma compra em ${CATEGORIA} em setembro.`)).toBeVisible()
  await page.goto('/contas')
  await expect(page.getByRole('row', { name: new RegExp(CARTAO) })).toContainText('325,46')

  // A movimentação não se mexeu.
  await page.goto(`/?mes=${MES}`)
  await expect(
    page.getByRole('region', { name: 'Resumo de setembro' }).locator('dl dd').nth(1),
  ).toContainText('750,00')
})

test('excluir o pagamento devolve a dívida ao cartão', async () => {
  await page.setViewportSize({ width: 1280, height: 720 })
  await page.goto(`/lancamentos?mes=${MES}&tipo=pagamentos-de-fatura`)
  await page.getByRole('button', { name: /^Excluir Pagamento de fatura/ }).click()
  const dialogo = page.locator('dialog[open]')
  await expect(
    dialogo.getByRole('heading', { name: 'Excluir este pagamento de fatura?' }),
  ).toBeVisible()
  await expect(dialogo).not.toContainText(CARTAO)
  await dialogo.getByRole('button', { name: 'Excluir pagamento' }).click()
  await expect(
    page.getByText('Pagamento de fatura excluído. A dívida do cartão voltou.'),
  ).toBeVisible()

  await page.goto(`/?mes=${MES}`)
  await expect(
    page.getByRole('region', { name: 'Resumo de setembro' }).locator('dl dd').nth(1),
  ).toContainText('300,00')
  await page.goto('/contas')
  await expect(page.getByRole('row', { name: new RegExp(CARTAO) })).toContainText('-124,54')
})

test('375 px: o que passava da borda ou colava nela', async () => {
  await page.setViewportSize({ width: 375, height: 812 })

  // Os títulos dos blocos da revisão têm respiro da borda do painel.
  await page.goto('/importar')
  await page.getByRole('combobox', { name: 'Conta', exact: true }).selectOption({ label: CONTA })
  await page
    .getByLabel('Arquivo do extrato')
    .setInputFiles(
      csv(
        'NU_outubro.csv',
        'Data,Valor,Identificador,Descrição\n05/10/2026,-10.00,66666666-6666-4666-8666-666666666601,MULFAZ QA\n',
      ),
    )
  await page.getByRole('button', { name: 'Analisar arquivo' }).click()
  const titulo = page.getByRole('heading', { level: 2, name: 'Prontas para importar' })
  await expect(titulo).toBeVisible()
  const respiro = await titulo.evaluate((h2) => {
    const painel = h2.closest('[data-padding]') as HTMLElement
    const a = h2.getBoundingClientRect()
    const b = painel.getBoundingClientRect()
    return { esquerda: a.left - b.left, topo: a.top - b.top }
  })
  expect(respiro.esquerda).toBeGreaterThanOrEqual(12)
  expect(respiro.topo).toBeGreaterThanOrEqual(12)
  await page.getByRole('button', { name: 'Importar 1 lançamento' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Importação concluída' })).toBeVisible()

  // Uma palavra para a linha que entrou sem categoria: há o que reprocessar.
  await page.goto('/categorias')
  await page.getByRole('button', { name: `Editar ${CATEGORIA}` }).click()
  const edicao = page.locator('dialog[open]')
  const palavras = edicao.getByLabel('Palavras-chave', { exact: true })
  await palavras.fill('mulfaz')
  await palavras.press('Enter')
  await edicao.getByRole('button', { name: 'Salvar' }).click()
  await expect(edicao).toHaveCount(0)

  // O botão com três meses no rótulo cabe na tela.
  await page.goto('/ia?mes=2026-12')
  await page.getByRole('button', { name: 'Conferir', exact: true }).click()
  const reprocessar = page.getByRole('button', {
    name: 'Reprocessar outubro, novembro e dezembro',
  })
  await expect(reprocessar).toBeVisible()
  const caixa = await reprocessar.boundingBox()
  expect((caixa?.x ?? 0) + (caixa?.width ?? 999)).toBeLessThanOrEqual(375)
  // Dentro do botão também: o rótulo quebra em vez de vazar.
  expect(await reprocessar.evaluate((b) => b.scrollWidth - b.clientWidth)).toBeLessThanOrEqual(0)
  await semRolagemHorizontal('/ia')
})

/** O pagamento que já entrou pelo extrato e volta na fatura (spec 0011 §15).
 *  Outra casa: aqui o que se confere são saldos que não podem dobrar. */
test.describe('pagamento repetido entre extrato e fatura', () => {
  const EXTRATO_COM_DOIS = [
    'Data,Valor,Identificador,Descrição',
    '01/09/2026,1000.00,77777777-7777-4777-8777-777777777701,TARVIN QA CONTA',
    '10/09/2026,-450.00,77777777-7777-4777-8777-777777777702,Pagamento de fatura',
    '20/09/2026,-80.00,77777777-7777-4777-8777-777777777703,Pagamento de fatura',
    '',
  ].join('\n')

  test.beforeAll(async ({ browser }) => {
    await page?.context().close()
    const contexto = await browser.newContext({
      baseURL: BASE_URL,
      locale: 'pt-BR',
      timezoneId: 'America/Sao_Paulo',
    })
    page = await contexto.newPage()
    await entrarComContaNova(page, 'QA Repetido')
  })

  async function saldoDe(nome: string, valor: string): Promise<void> {
    await page.goto('/contas')
    await expect(page.getByRole('row', { name: new RegExp(nome) })).toContainText(valor)
  }

  /** Envia a fatura e manda registrar o pagamento como saído da conta. */
  async function registrarPelaFatura(
    conteudo: string,
    ciclo: { mes: string; fechamento: string; vencimento: string },
  ): Promise<Locator> {
    await page.goto('/importar')
    await page.getByRole('radio', { name: 'Fatura do cartão' }).check()
    await page
      .getByRole('combobox', { name: 'Cartão de crédito', exact: true })
      .selectOption({ label: CARTAO })
    await page.getByLabel('Arquivo da fatura').setInputFiles(csv('Nubank_fatura.csv', conteudo))
    await page.getByRole('button', { name: 'Analisar arquivo' }).click()
    await page.getByLabel('Competência').selectOption(ciclo.mes)
    await page.getByLabel('Fechamento').fill(ciclo.fechamento)
    await page.getByLabel('Vencimento').fill(ciclo.vencimento)
    const decisao = page.getByRole('combobox', { name: /^Decisão para Pagamento recebido,/ })
    await decisao.selectOption({ label: 'Registrar como pago com uma conta…' })
    await page
      .getByRole('combobox', { name: /^Conta de onde saiu o pagamento de/ })
      .selectOption({ label: CONTA })
    await page.getByRole('button', { name: 'Importar 2 lançamentos' }).click()

    const aviso = page.getByRole('alert').filter({ hasText: 'Nada foi importado' })
    await expect(aviso).toBeFocused()
    await expect(aviso).toContainText('1 linha precisa da sua decisão')
    await aviso.getByRole('button', { name: /^Ir para Pagamento recebido/ }).click()
    await expect(decisao).toBeFocused()
    await expect(decisao).toBeInViewport()
    await expect(decisao).toHaveValue('transfer')
    return decisao
  }

  test('o extrato entra com um pagamento pareado e outro como despesa comum', async () => {
    await criarConta(CONTA, 'checking')
    await criarConta(CARTAO, 'credit_card')
    await page.goto('/importar')
    await page.getByRole('combobox', { name: 'Conta', exact: true }).selectOption({ label: CONTA })
    await page
      .getByLabel('Arquivo do extrato')
      .setInputFiles(csv('NU_setembro.csv', EXTRATO_COM_DOIS))
    await page.getByRole('button', { name: 'Analisar arquivo' }).click()
    await page
      .getByRole('combobox', { name: /^Decisão para Pagamento de fatura, 10\/09/ })
      .selectOption({ label: 'Registrar o pagamento de um cartão…' })
    await page
      .getByRole('combobox', { name: /^Cartão que recebeu o pagamento de/ })
      .selectOption({ label: CARTAO })
    await page
      .getByRole('combobox', { name: /^Decisão para Pagamento de fatura, 20\/09/ })
      .selectOption('import')
    await page.getByRole('button', { name: 'Importar 3 lançamentos' }).click()
    await expect(
      page.getByRole('heading', { level: 1, name: 'Importação concluída' }),
    ).toBeVisible()
    await saldoDe(CONTA, '470,00')
  })

  test('375 px: a fatura é recusada, e "Não importar" resolve sem mexer na conta', async () => {
    await page.setViewportSize({ width: 375, height: 812 })
    const decisao = await registrarPelaFatura(
      'date,title,amount\n2026-09-02,ZUMBRA QA PLASTICO,"123,47"\n2026-09-10,Pagamento recebido,"-450,00"\n',
      { mes: '2026-09', fechamento: '2026-09-05', vencimento: '2026-09-12' },
    )
    await expect(
      page.getByText(/^Em Conta Isolada QA já existe um pagamento ou transferência de/),
    ).toContainText('450,00 em 10/09')
    await semRolagemHorizontal('revisão recusada')

    await decisao.selectOption({ label: 'Não importar (já está registrado)' })
    await expect(page.getByText(/^Em Conta Isolada QA já existe/)).toHaveCount(0)
    await page.getByRole('button', { name: 'Importar 1 lançamento · 1 ignorado' }).click()
    await expect(
      page.getByRole('heading', { level: 1, name: 'Importação concluída' }),
    ).toBeVisible()
    await saldoDe(CONTA, '470,00')
    // 450,00 pagos − 123,47 em compras.
    await saldoDe(CARTAO, '326,53')
  })

  test('"Registrar mesmo assim" libera a linha quando são dois pagamentos', async () => {
    await page.setViewportSize({ width: 1280, height: 720 })
    const decisao = await registrarPelaFatura(
      'date,title,amount\n2026-09-18,VRANDIX QA PLASTICO,"45,61"\n2026-09-20,Pagamento recebido,"-80,00"\n',
      { mes: '2026-10', fechamento: '2026-10-05', vencimento: '2026-10-12' },
    )
    await expect(
      page.getByText(/^Em Conta Isolada QA já existe um lançamento sem par de/),
    ).toContainText('80,00 em 20/09')
    await saldoIntacto()

    await decisao.selectOption({ label: 'Registrar mesmo assim (são dois pagamentos)' })
    await expect(page.getByText(/Esta linha será registrada mesmo assim\./)).toBeVisible()
    await page.getByRole('button', { name: 'Importar 2 lançamentos' }).click()
    await expect(
      page.getByRole('heading', { level: 1, name: 'Importação concluída' }),
    ).toBeVisible()
    await saldoDe(CONTA, '390,00')
    // 326,53 − 45,61 + 80,00.
    await saldoDe(CARTAO, '360,92')
  })

  /** A recusa não gravou nada, conferido no servidor sem sair da revisão. */
  async function saldoIntacto(): Promise<void> {
    const resposta = await page.request.get('/api/v1/accounts')
    const { items } = (await resposta.json()) as { items: { name: string; balanceCents: number }[] }
    expect(items.find((conta) => conta.name === CONTA)?.balanceCents).toBe(47_000)
  }
})
