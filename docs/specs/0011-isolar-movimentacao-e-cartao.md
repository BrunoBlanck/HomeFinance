# Spec 0011 — Isolamento entre movimentação e cartão de crédito

## 0. Decisões centrais

1. **Pagamento de fatura é projeção de leitura.** É a perna `transfer_out` viva, em conta que não é cartão, cujo grupo tem um `transfer_in` vivo em conta `credit_card`. Nada muda no dado: sem coluna, sem migração. `paidCents`, saldo, dedup e `link` continuam iguais.
2. **O cartão ganha rotas próprias em `/card/...`.** As rotas atuais passam a ser só movimentação, sem parâmetro que traga cartão. Cliente que esquece o escopo recebe movimentação.
3. **O escopo é um predicado SQL único no `gormstore`, por subconsulta em `accounts`.** Id de conta continua fora do SQL. Isso emenda o ADR-031b e o ADR-032b.

### Alternativas recusadas para o pagamento

| Alternativa | Motivo |
|---|---|
| Regravar a perna como `expense` | Quebra o par do ADR-016 e zera `paidCents`, que soma `transfer_in`. É destrutivo. |
| Criar uma despesa além do par | Conta duas vezes no saldo da conta. |
| Coluna `is_card_payment` ou `counterpart_account_id` | Exige backfill e envelhece quando a conta troca de tipo (o `PATCH /accounts` permite isso mesmo em uso). |
| Dobrar em Go, como hoje | Não serve à listagem paginada: filtrar depois do `LIMIT` quebra página e cursor. |

**Parear não muda Despesas.** Pagamento importado como despesa comum já soma em Despesas. Ao ser pareado, continua somando o mesmo valor e só passa para a linha "Pagamento de fatura".

## 1. Escopo

**Entra**
- Isolamento em todas as leituras, totais e reprocessamentos.
- Menu Cartão: relatório por categoria, lista de compras, correção de categoria, exclusão e categorização automática.
- Pagamento como despesa única.
- Total de `/contas` sem cartão.
- Textos da importação.

**Fica fora**
- Filtro por cartão específico (o relatório soma todos os cartões) e tela de faturas.
- Parear pagamento sem a outra perna.
- IA para o cartão.
- Mudanças de schema.

## 2. Contrato

### 2.1 Rotas existentes

**`GET /transactions`** (só movimentação)
- `accountId` de cartão responde **404 `NOT_FOUND`**, igual a conta inexistente.
- `TransactionKindGroup` ganha `card_payment`:

| `kindGroup` | Conteúdo |
|---|---|
| ausente | toda a movimentação |
| `income` | receitas sem resgates |
| `expense` | despesas sem aportes **mais** pagamentos de fatura |
| `card_payment` | só pagamentos de fatura |
| `transfer` | pernas de transferência **menos** pagamentos de fatura |
| `investment` | aportes e resgates |

- `Transaction` ganha `cardPayment: boolean`, obrigatório. `kind` continua `transfer_out`; projetar `expense` criaria falsa pendência de categoria.
- `summary.expenseCents` inclui os pagamentos. `uncategorizedCount`, `investedCents` e `redeemedCents` não os incluem.
- Com `categoryId`, pagamentos não aparecem, porque não têm categoria.

**`GET|PATCH|DELETE /transactions/{id}`**
- Servem aos dois lados: tratam um recurso por id e nunca listam nem somam.
- `PATCH` em pagamento segue 422.
- `DELETE` de pagamento apaga o par, e a tela avisa que a dívida do cartão volta.

**`GET /reports/by-category`**
- Sai `accountGroup`, do parâmetro e da resposta.
- Cada item ganha `bucket: "category" | "uncategorized" | "card_payment"`, obrigatório.
- Em `kind=expense` com pagamento no mês, há **um** item `card_payment`: `categoryId` e `name` nulos, `children: []`, `direct* == total*`. Ele entra em `totalCents`, na ordenação e no rateio (Σ `shareBp` = 10000).

**`GET /dashboard`**
- Campos: `month`, `incomeCents`, `incomeCount`, `expenseCents`, `expenseCount`, `investmentNetCents`, `investmentCount`, `investmentCategoryCount`.
- Saem os três `creditCard*`.

**`GET /transfers`**
- Exclui todo par que toca cartão em `items`, `pairs` e `balances`.
- `accountId` ou `counterpartAccountId` de cartão: 404.

**`POST /transfers/detect`**
- Continua lendo e convertendo os dois lados.
- `items`, `paired`, `unpaired` e `unpairedItems` falam só de movimentação.
- Campos novos: `cardPaymentsPaired: integer` e `cardPayments: [{transactionId, occurredOn, accountId, accountName, amountCents, description, matchedKeyword, matchScore}]`. Eles descrevem **só a perna da conta**. Teto de 500 itens; lista vazia na execução real.

**`GET /accounts`**
- `items` continua com todas as contas.
- `totalBalanceCents` soma só contas que não são cartão. Não há total de cartão.

**Sem mudança de forma, só de conjunto:** `/investments`, `/investments/detect`, `/transactions/auto-categorize`, `/ai/export-prompt` e o impacto de `/ai/keyword-import/preview`.

### 2.2 Rotas novas (sob `requireAuth`)

**`GET /card/reports/by-category?month=`** → `CardCategoryReport`
```
{ month, totalCents, count, items: CategoryReportGroup[],
  credits: { totalCents, count } }
```
- `items` são compras brutas (`expense`).
- `credits` são as linhas `income` do cartão: estornos e "pagamento recebido" ainda não pareado. Ficam separados porque não dá para distinguir um do outro; abater do gasto poderia descontar um pagamento.
- **Categoria de investimento não é descartada aqui.** Como `/investments` passa a excluir cartão, o aporte no cartão sumiria do produto inteiro.

**`GET /card/transactions?month=&kind=&categoryId=&uncategorized=&limit=&cursor=`** → `CardTransactionList`
```
{ items: Transaction[], nextCursor, summary: { totalCents, count } }
```
- `kind`: `expense` (padrão) ou `income`.
- Grupo inclui as filhas, arquivadas inclusive.
- `uncategorized` aceita só `true`; junto com `categoryId` é 400.
- Transferência nunca aparece.

**`POST /card/transactions/auto-categorize`**
- Mesmos schemas `AutoCategorizeRequest` e `AutoCategorizeResult`.
- **Usa a mesma instância** do limitador `autoCategorize`, para não elevar o teto de memória por casa.

### 2.3 Erros

| Situação | Resposta |
|---|---|
| Parâmetro inválido ou repetido (rotas novas usam `SoleQueryValue` em todos) | 400 em `fields.<param>` |
| Sem sessão | 401 |
| Categoria ou conta de outra casa; conta de cartão em rota de movimentação | 404 `NOT_FOUND`, corpo idêntico |
| Tetos e prazo do auto-categorize | 422, como hoje |
| Conflito de conversão ou categoria alterada | 409, como hoje |
| Cota | 429 |

## 3. Regra de leitura por operação

| Operação | Escopo | Como |
|---|---|---|
| `List`, `Summary` | obrigatório no filtro; vazio é erro | movimentação, ou cartão nas rotas novas |
| `ListByStatement` | cartão | explícito |
| `ListUncategorized` | parâmetro obrigatório | os dois usos |
| `SumInvestmentsByMonth`, `ListByCategories`, `ListIncomeExpenseOfMonth`, `GroupByDescription` | movimentação | fixo no SQL |
| `ListTransferLegs`, `TransferLegsOfMonth` | movimentação, sem grupo que toque cartão | fixo no SQL |
| Agregados do painel e do relatório | movimentação + pagamentos | fixo no SQL |
| `ListTransferCandidates`, `IncomeExpenseInWindow` | **os dois lados** | sem escopo; `expense` de cartão nunca vira `transfer_out` |
| `WindowForDedup`, `RowsByDedupKeys`, `MaxDedupOrdinal`, `ExternalIDsInWindow`, `TransferLegsForLinking`, `ByTransferGroup(s)`, `SumByAccount(Until)`, `SumByStatement`, `ExistsBy*` | **os dois lados** | **não tocar** |

### Casos de borda
- **Pagamento não importado:** a linha nasce barrada na revisão. Se a pessoa pular, Despesas fica menor que o real. O texto atual, "o gasto é contado duas vezes", passa a ser falso e precisa mudar.
- **Pagamento sem par:** aparece como despesa comum, com a categoria que tiver.
- **Cartão arquivado:** continua contando no lado do cartão.
- **Cartão → conta (saque):** a entrada aparece em `/lancamentos` como transferência, fora de Receita e de `/transferencias`.
- **Cartão → cartão:** não aparece na movimentação.
- **Conta que troca de tipo:** o histórico inteiro muda de lado, coerentemente.
- **IA:** contas de cartão saem do prompt. A prévia deixa de medir o alcance sobre linhas de cartão.

## 4. Modelo de dados e consultas

Schema v4 inalterado. Arquivo novo `gormstore/account_scope.go` (a segunda consulta abaixo foi trocada por `EXISTS`; ver §13):

```sql
-- movimentação (cartão: kind = 'credit_card')
account_id IN (SELECT id FROM accounts WHERE household_id = ? AND kind <> ?)

-- grupos que quitam cartão
SELECT transfer_group_id FROM transactions
WHERE household_id = ? AND deleted_at IS NULL AND kind = 'transfer_in'
  AND transfer_group_id IS NOT NULL
  AND account_id IN (SELECT id FROM accounts WHERE household_id = ? AND kind = 'credit_card')
```

- **Por que emendar 031b/032b:** a listagem precisa filtrar no SQL. Manter Go nos agregados criaria duas definições de "cartão". A subconsulta é lida no mesmo comando e não gasta parâmetro por conta.
- **Não filtrar `deleted_at` em `accounts`.** O `IS NOT NULL` evita a armadilha de `NOT IN` com nulo.
- **Conta órfã passa a falhar fechada:** some dos dois lados. Antes caía em débito. O isolamento prevalece.
- **`Summary`** usa tabela derivada: a consulta interna projeta `flow` (`CASE … THEN 'card_payment' ELSE kind END`) e a externa faz `GROUP BY flow`. Subconsulta dentro de `SUM` é recusada pelo SQL Server.
- **Painel e relatório** usam `WHERE kind IN (…) OR (kind = 'transfer_out' AND transfer_group_id IN (…))`. O `GROUP BY` perde `account_id`, e os dois serviços deixam de depender de `Accounts`.
- **`cardPayment` na lista** sai como coluna da mesma consulta.
- **Parâmetros:** pior caso é o `Summary`, com cerca de 612 (200 de categoria + 400 de marcadas + ~12), abaixo de 999.
- **Cursor:** não muda; o cliente o descarta ao trocar de filtro.

## 5. Mudanças por arquivo

**Backend**
- `api/openapi.yaml`
- `transaction/`: `scope.go` (novo), `card.go` (novo: listagem do cartão), `repository.go`, `service.go`, `view.go`, `types.go`, `handler.go`, `transfers.go`, `detecttransfers.go`, `autocategorize.go`
- `gormstore/`: `account_scope.go` (novo), `transaction_repository.go`, `dashboard_queries.go`, `report_queries.go`, `ai_queries.go`
- `report/` e `dashboard/`: `types.go`, `service.go`, `handler.go`
- `aiprompt/service.go` (contas sem cartão), `account/service.go` (total)
- `cmd/api/routes.go`, `cmd/api/main.go`
- `investment/` e `aiimport/`: só testes

**Frontend**
- **Base:** `api/schema.gen.ts`, `api/types.ts`, `app/search.ts` (`natureza` vira `despesas|receitas`; `tipo` ganha `pagamentos-de-fatura`), `app/router.tsx`, `app/AppShell.tsx`, `lib/kind.ts`, `lib/accounts.ts`
- **Movidos para `components/`:** `AtalhoDeCategoria`, `AutoCategorizeDialog` e a tabela/rosca do relatório. A função de API entra por prop, porque import entre features é proibido.
- **`features/card/` (novo):** `/cartao` e `/cartao/compras?categoria=|semCategoria=1`
- **Telas alteradas:** home, reports, transactions, transfers (e o diálogo), accounts (duas seções), import (duas seções e textos), ai

## 6. Tarefas

| # | Agente | Tarefa | Depende de |
|---|---|---|---|
| T1 | `dev-backend-go` | `openapi.yaml` completo | — |
| T2 | `designer-ui` | Menu e telas do Cartão, linha "Pagamento de fatura", painel, seções de `/contas` e `/importar`, textos. Único a editar `DESIGN.md` | — |
| T3 | `arquiteto-dados` | `scope.go`, `repository.go`, todo o `gormstore`, planos e `BANCO-DE-DADOS.md`; ajusta chamadores só para compilar | T1 |
| T4a | `dev-backend-go` | Pacote `transaction` (exceto os arquivos de T3) | T3 |
| T4b | `dev-backend-go` | `report` + `dashboard` | T3 |
| T4c | `dev-backend-go` | `aiprompt`, `account`, testes de `investment`/`aiimport` | T3 |
| T5 | `dev-backend-go` | `routes.go`, `main.go` | T4a–c |
| T6 | `dev-frontend-react` | Base e componentes movidos | T1, T2 |
| T7a | `dev-frontend-react` | `features/card` | T6 |
| T7b | `dev-frontend-react` | home, reports, transactions | T6 |
| T7c | `dev-frontend-react` | transfers, accounts, import, ai | T6 |
| T8 | `arquiteto` | Spec, ADR-037, `ROADMAP` | T3 |
| T9 | `qa-testes` | Testes cruzados, abuso e E2E | T5, T7 |
| T10 | `revisor-seguranca` | Veredito | T9 |

**Em paralelo:** T1 com T2; T4a, T4b e T4c; T7a, T7b e T7c; backend com frontend depois de T1 e T2. Nenhum par divide arquivo.

## 7. Critérios de aceite

1. Com compras no cartão e na conta, nenhuma resposta das rotas de movimentação contém id, descrição ou valor de linha do cartão. Exceções: rotas por id, `/accounts`, `/imports` e `/card-statements`.
2. Nenhuma rota `/card/*` contém linha de outra conta nem perna de transferência.
3. `dashboard.expenseCents` = `reports(expense).totalCents` = `transactions?kindGroup=expense` → `summary.expenseCents`; as contagens também.
4. Item `card_payment` do relatório = `summary` de `kindGroup=card_payment`.
5. `income`, `expense`, `transfer` e `investment` particionam a lista sem filtro; `card_payment` está contido em `expense`.
6. Parear um pagamento importado como despesa não altera `expenseCents`, saldos nem `totalCents` da fatura. `paidCents` só muda se a perna de entrada tiver `statement_id`.
7. O par conta→cartão não aparece em `/transfers`, inclusive ao paginar com `limit=1`.
8. Em cada linha do relatório do cartão, `totalCents` e `count` = `summary` de `/card/transactions` com aquela categoria; "Sem categoria" = `uncategorized=true`.
9. Aporte no cartão aparece no relatório do cartão e não em `/investments`.
10. Estorno aparece em `credits` e não reduz `totalCents`.
11. Auto-categorize de um lado não altera linha do outro.
12. Compra corrigida muda de categoria no relatório após recarregar.
13. Cartão arquivado continua no lado do cartão.
14. Paginar com linhas dos dois lados na mesma data não repete nem perde linha.
15. Conta de cartão, de outra casa e inexistente dão 404 com corpo idêntico em `/transactions` e `/transfers`.
16. `totalBalanceCents` ignora cartões.
17. Reimportar extrato e fatura já gravados segue dando `duplicado_exato`; `link` funciona.
18. `detect` não expõe linha de cartão em nenhuma lista e informa `cardPaymentsPaired`.
19. O `AutoMigrate` executa zero DDL.
20. Na interface, não há opção de crédito fora de Cartão, `/contas` e `/importar`.

**Casos de abuso:** `categoryId` de outra casa em `/card/transactions` (404); parâmetros repetidos (400); `?accountGroup=credit` e `?scope=card` nas rotas antigas não trazem cartão; `PATCH` de compra alheia (404); alternar as duas rotas de auto-categorize não dobra a cota.

## 8. Segurança

| Ameaça | Tratamento |
|---|---|
| BOLA | `household_id` do token na consulta externa **e em cada subconsulta**; teste com duas casas e cartões nas duas |
| Escopo esquecido | `List`, `Summary` e `ListUncategorized` recusam escopo vazio; as demais têm escopo fixo |
| Injeção | Tipos e `flow` são constantes; ids por placeholder; `TestSemSQLMontadoNoGormstore` continua valendo |
| Gasto escondido ao trocar o tipo da conta | Aceito; o histórico segue visível no outro lado |
| Vazamento em log | Só contagens |
| Exaustão | Limitador compartilhado; tetos e prazo atuais mantidos |

## 9. Testes que mudam de contrato

Levantados por busca de referências; não abri cada um.

- **`report`:** `recorte_conta_test`, `recorte_qa_test`, `handler_recorte_test`, `credito_cruzado_test` (substituir); `handler_abuso_test`, `query_malformada_test`, `handler_test`, `service_test`
- **`dashboard`:** `service_test`, `handler_test`, `handler_abuso_test`, `cruzado_test`
- **`gormstore`:** `report_queries_test`, `report_bola_test`, `report_volume_test`, `dashboard_queries_test`, `dashboard_volume_test`, `transaction_e2d_test`, `transaction_filtro_particao_qa_test`, `transaction_v4_test`, `transaction_e7_test`, `transaction_detect*_test`, `ai_queries_test`
- **`transaction`:** `service_test`, `filtro_de_tipo_*`, `transfers_test`, `detecttransfers*`, `autocategorize*`, `id_canonico_test`, `repofake_investimentos_test`, `investimentos_*`
- **Outros Go:** `account/service_test` e `handler_test` (total), `aiprompt/service_test`, `aiimport/handler_test`, `investment/fakes_test`, `httpserver/wellformedquery_test`, `cmd/api/routes_test`
- **Frontend:** `search`, `AppShell`, `UserMenu`, `HomeScreen`, `MonthSummaryBand`, `CategoryReportScreen`, `linhasDoGrupo`, `TransactionsScreen`, `AtalhoDeCategoria`, `AutoCategorizeDialog`, `TransfersScreen`, `DetectTransfersDialog*`, `AccountsScreen`, `Import*`, `SecaoReprocessar`
- **E2E:** `relatorio-por-categoria`, `painel-resumo-do-mes`, `filtro-de-tipo`, `palavras-chave-e-transferencias`, `contas-e-categorias`, `importacao*`, `menu-ia-*`

`TestSummaryEmiteOMesmoSQLParaOsCincoGruposDeTipo` permanece e passa a cobrir seis opções.

## 10. Decisões do usuário (23/12/2026)

- **P1. Créditos no cartão:** linha separada (`credits`); o gasto é sempre bruto.
- **P2. Excluir compra:** o menu Cartão PERMITE excluir, com confirmação, via `DELETE /transactions/{id}`. As regras atuais de exclusão não mudam.
- **Início da implementação autorizado**, ciente de que Despesas de meses passados muda.

## 11. Verificado e suposto

**Verificado no código**
- Regras do par, `paidCents`, dedup e detecção; troca de tipo de conta permitida em uso; total de `/contas` soma cartões hoje.
- O frontend não chama `/card-statements`.
- A semente não tem categoria de fatura.

**Verificado no banco de desenvolvimento** (só leitura, contagens)
- 115 lançamentos, 3 contas correntes e 2 cartões, sem conta órfã.
- 80 despesas de cartão, todas com `statement_id`.
- Os 2 pares existentes são conta↔conta: **não há pagamento de fatura gravado**, então os testes precisam criar esse cenário.
- As consultas de lista e resumo rodaram em SQLite. O resumo usou `ix_transactions_competence`; a lista usou `ix_transactions_occurred`.

**Suposto, a confirmar em T3**
- Plano com volume realista. Se a lista varrer a casa inteira, comparar com o plano atual antes de aceitar.
- Tabela derivada via `Table("(?) AS t", sub)` no GORM.
- PostgreSQL, MySQL e SQL Server: não executei nada neles.

**Efeito visível:** Despesas de meses passados muda, porque saem as compras do cartão e entram os pagamentos já pareados.

## 12. Emendas após a direção de design (23/12/2026)

Prevalecem sobre o corpo. Direção visual: `docs/DESIGN.md`, seção "Spec 0011".

1. `ExcluirLancamentoDialog` e `rotuloDaLinha` também saem de `features/transactions` para lugar compartilhado (T6).
2. T6 também altera `UserMenu.tsx`, `lib/navigation.ts` e cria `CardIcon`.
3. O diálogo de transferências e a seção Reprocessar de `/ia` decidem se há o que converter por `paired + cardPaymentsPaired`, nunca só por `paired` (T7c).
4. No relatório, chave, nome, cor e link saem de `bucket`: `categoryId` é nulo tanto em `card_payment` quanto em `uncategorized` (T6/T7b).
5. Ao fim da importação de uma fatura, o destino é `/cartao/compras`, não `/lancamentos` (T7c).
6. Créditos do cartão aparecem só como total; `kind=income` em `/card/transactions` fica sem tela nesta entrega.
7. A frase de `/ia` dizendo que compras do cartão não vão no prompt só entra depois de conferida contra o código da T4c.

## 13. Emendas após a T3 (23/12/2026)

Prevalecem sobre o corpo. A decisão estrutural está no ADR-037, em `docs/ARQUITETURA.md`.

1. **`EXISTS` no lugar de `transfer_group_id IN (...)`** (§4). O pagamento é reconhecido por uma
   subconsulta correlacionada que procura a perna do cartão no grupo da própria linha. A forma `IN` relia
   os grupos de toda a história da casa e levava o resumo de 1 para 15 ms com 42 mil linhas; com `EXISTS`
   ele fica em 1 ms. Vale também para o corte de `/transfers`, com `NOT EXISTS`.
2. **O relatório agrupa por `category_id` e `kind`** (§4). Pagamento e despesa sem categoria têm ambos
   `category_id` nulo; sem o `kind` na chave, o pagamento cairia em "Sem categoria".
3. **`ByID` também informa `CardPayment`**, para `GET /transactions/{id}`. Como serve aos dois lados, a
   projeção confere ali que a conta é de movimentação.
4. **Compra de cartão sem `statement_id` podia virar `transfer_out` na detecção.** A exclusão antiga só
   alcançava despesa ligada a fatura, e só na leitura. Agora despesa de fatura e despesa de cartão ficam
   de fora em `ListTransferCandidates`, em `IncomeExpenseInWindow` e no `UPDATE` de
   `ConvertToTransferPair`. A `income` do cartão continua entrando, porque é ela que vira `transfer_in`.
5. **Suposições do §11, resolvidas em SQLite:**
   - A tabela derivada por `Table("(?) AS linhas", interna)` funciona no GORM.
   - O pior caso do `Summary` mediu 611 parâmetros.
   - As listas varrem a casa por data, com o mesmo plano de antes. Com 42 mil linhas, a do mês foi de 19,8
     para 22,6 ms, `/transfers` de 39,1 para 57,3 ms e o relatório de 164,6 para 178,5 ms. A lista de
     `card_payment` leva 44,7 ms. Nenhum índice foi criado.
   - PostgreSQL, MySQL e SQL Server: **não executado**. Planos e tempos não valem para eles.

   Tabela completa no fim de `docs/BANCO-DE-DADOS.md`.

## 14. Emenda após o QA (23/12/2026)

**Critério 6, texto corrigido.** Parear um pagamento importado como despesa não altera `expenseCents`, os saldos nem **o que falta pagar da fatura** (`totalCents − paidCents`). Quando a entrada no cartão tem `statement_id`, `totalCents` e `paidCents` sobem **juntos**, pelo valor do pagamento: antes do par ele era uma receita que abatia o total (ADR-023d); depois, é pagamento. O cálculo (`SumByStatement`) não mudou nesta entrega; errado estava o critério.

## 15. Emenda: pagamento registrado duas vezes na importação (23/12/2026)

**Reprodução.** O extrato da conta já trouxe a saída de R$ 450,00 em 10/09. Ao importar a fatura, a linha "Pagamento recebido" com `transfer` para a mesma conta criava uma segunda saída: Despesas e saldo da conta dobravam. Se o pagamento já estava pareado, o crédito do cartão dobrava também. A deduplicação não pegava porque só compara com a conta do lote. Teste: `internal/importer/pagamento_registrado_duas_vezes_test.go`.

**Regra**, no confirm, dentro da transação e antes de criar lançamento:

1. Para cada `transfer`, procura na conta da outra perna um lançamento **vivo**, de mesmo valor, a até 3 dias (`DedupWindowDays`) e do **mesmo lado do dinheiro**: `expense`/`transfer_out` se o par tiraria dinheiro dela, `income`/`transfer_in` se poria. Vale importando extrato ou fatura e entre quaisquer contas. Uma consulta por conta, nunca por linha.
2. Achou: a confirmação **inteira** é recusada com 422 `IMPORT_TRANSFER_ALREADY_RECORDED`. Nada é gravado e o lote segue pendente. `fields` traz, por linha, `<rowId>.reason` (`existing_transaction` ou `existing_transfer`), `<rowId>.occurredOn` e `<rowId>.amountCents`.
3. **Casamento 1:1.** Um lançamento existente barra no máximo uma linha. O casamento é máximo, dá prioridade à data mais próxima e desempata pela ordem do arquivo. Máximo porque um guloso poderia deixar passar, dobrada, uma linha que tinha par.
4. **Liberação manual.** `allowDuplicate: true` na decisão registra mesmo assim. Em outra ação, o campo presente é 400. A linha liberada continua ocupando o lançamento que a barrou, para ele não barrar o pagamento seguinte. Linha com `link` ocupa do mesmo jeito.
5. **Rastro.** Liberação que passou por cima de um lançamento gera a auditoria `import.duplicate_allowed` no lote; a contagem vai só no log.

**Limites aceitos**
- Pular a linha barrada não a faz ocupar o lançamento. Com dois pagamentos iguais e um já lançado, ao pular o primeiro o segundo passa a ser barrado e precisa de liberação. Deixar a linha pulada ocupar registraria em silêncio uma repetição quando ela tivesse sido paga por outra conta.
- Coincidência legítima (outro lançamento igual na janela) também é barrada; a saída é a liberação.
- O alerta não aparece em `GET /imports/{id}`: a conta da outra perna só é escolhida na revisão.
- Dois confirms **simultâneos**, de lotes diferentes, podem não se enxergar em bancos que não serializam escritas.
