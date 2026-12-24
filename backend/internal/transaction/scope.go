package transaction

import "errors"

// AccountScope é o LADO de que uma leitura fala: movimentação ou cartão
// (spec 0011).
//
// O lado é decidido pelo TIPO da conta, lido no próprio comando SQL —
// `credit_card` é cartão, todo o resto é movimentação — e nunca pelo cliente:
// cada rota fixa o seu. Conta órfã (o lançamento aponta uma conta que a casa
// não tem) não é de lado nenhum e some dos dois.
//
// O valor ZERO é inválido DE PROPÓSITO. Quem esquece de preencher o escopo
// recebe ErrMissingAccountScope, e não "os dois lados": misturar os lados em
// silêncio é exatamente o defeito que o isolamento existe para impedir.
type AccountScope string

// Os dois lados. Conjunto FECHADO.
const (
	// ScopeLedger é a movimentação: toda conta que não é cartão.
	ScopeLedger AccountScope = "ledger"

	// ScopeCard é o cartão: só contas credit_card, arquivadas incluídas.
	ScopeCard AccountScope = "card"
)

// Valid informa se o escopo é um dos dois lados. Vazio NÃO é válido.
func (s AccountScope) Valid() bool { return s == ScopeLedger || s == ScopeCard }

// ErrMissingAccountScope — a leitura chegou ao repositório sem dizer de que
// lado fala, ou com um lado desconhecido. É defeito de ligação, nunca entrada
// do usuário: a resposta é 500 genérico.
var ErrMissingAccountScope = errors.New("leitura de lançamentos sem escopo de conta")

// FlowCardPayment é o pagamento de fatura no vocabulário de FLUXO das leituras
// agregadas (Summary.ByKind, painel e relatório).
//
// Pagamento de fatura é projeção de LEITURA, nunca coluna: a perna
// `transfer_out` viva, em conta que não é cartão, cujo grupo tem um
// `transfer_in` vivo em conta `credit_card`. O `kind` gravado continua
// `transfer_out`. Os demais fluxos são os próprios Kind*.
const FlowCardPayment = "card_payment"

// KindGroupCardPayment é o recorte `kindGroup=card_payment`: só os pagamentos
// de fatura. Está CONTIDO em KindGroupExpense, então não entra na partição dos
// outros quatro grupos. Só existe em ScopeLedger.
const KindGroupCardPayment = "card_payment"
