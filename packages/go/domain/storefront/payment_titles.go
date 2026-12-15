package storefront

import (
	"strings"

	"golang.org/x/text/language"
)

// builtInPayments are the titles of the payment methods Merqa itself names, by method id: the
// offline methods a store settles itself, the test gateway and the card method of the Stripe
// provider. The English title is what a checkout offers and an order keeps when the merchant set
// none; PaymentTitle shows it in the shopper's language. PayPal is a name and stays as it is.
var builtInPayments = map[string]map[string]string{
	"cod": {
		"en": "Cash on delivery", "ar": "الدفع عند الاستلام", "cs": "Dobírka", "da": "Efterkrav", "de": "Nachnahme",
		"es": "Contra reembolso", "fi": "Maksu toimituksen yhteydessä", "fr": "Paiement à la livraison", "it": "Pagamento alla consegna",
		"ja": "代金引換", "nb": "Betaling ved levering", "nl": "Rembours", "pl": "Płatność przy odbiorze", "pt": "Pagamento na entrega",
		"sv": "Betalning vid leverans", "zh": "货到付款",
	},
	"bacs": {
		"en": "Direct bank transfer", "ar": "تحويل بنكي مباشر", "cs": "Bankovní převod", "da": "Direkte bankoverførsel",
		"de": "Direkte Banküberweisung", "es": "Transferencia bancaria directa", "fi": "Suora pankkisiirto", "fr": "Virement bancaire",
		"it": "Bonifico bancario diretto", "ja": "銀行振込", "nb": "Direkte bankoverføring", "nl": "Directe bankoverschrijving",
		"pl": "Przelew bankowy", "pt": "Transferência bancária direta", "sv": "Direkt banköverföring", "zh": "银行转账",
	},
	"cheque": {
		"en": "Check payments", "ar": "الدفع بشيك", "cs": "Platba šekem", "da": "Checkbetaling", "de": "Scheckzahlung",
		"es": "Pago con cheque", "fi": "Shekkimaksu", "fr": "Paiement par chèque", "it": "Pagamento con assegno", "ja": "小切手払い",
		"nb": "Sjekkbetaling", "nl": "Betaling per cheque", "pl": "Płatność czekiem", "pt": "Pagamento por cheque", "sv": "Checkbetalning",
		"zh": "支票付款",
	},
	"merqa_test": {
		"en": "Test payment — no charge", "ar": "دفع تجريبي — دون خصم أي مبلغ", "cs": "Testovací platba — nic se neúčtuje",
		"da": "Testbetaling — intet trækkes", "de": "Testzahlung — keine Abbuchung", "es": "Pago de prueba — sin cargo",
		"fi": "Testimaksu — ei veloitusta", "fr": "Paiement test — aucun débit", "it": "Pagamento di prova — nessun addebito",
		"ja": "テスト決済 — 請求なし", "nb": "Testbetaling — ingenting belastes", "nl": "Testbetaling — geen afschrijving",
		"pl": "Płatność testowa — bez obciążenia", "pt": "Pagamento de teste — sem cobrança", "sv": "Testbetalning — inget debiteras",
		"zh": "测试付款 — 不扣款",
	},
	"merqa_stripe": {
		"en": "Credit / debit card", "ar": "بطاقة ائتمان / خصم", "cs": "Kreditní / debetní karta", "da": "Kredit- / betalingskort",
		"de": "Kredit- / Debitkarte", "es": "Tarjeta de crédito / débito", "fi": "Luotto- / pankkikortti", "fr": "Carte de crédit / débit",
		"it": "Carta di credito / debito", "ja": "クレジットカード / デビットカード", "nb": "Kreditt- / debetkort", "nl": "Creditcard / betaalkaart",
		"pl": "Karta kredytowa / debetowa", "pt": "Cartão de crédito / débito", "sv": "Kredit- / betalkort", "zh": "信用卡 / 借记卡",
	},
}

// DefaultPaymentTitle is the English title a built-in method carries when the merchant set none ("" for
// any other method).
func DefaultPaymentTitle(method string) string {
	return builtInPayments[method]["en"]
}

// PaymentTitle is a payment method's title as a page or mail in this locale shows it. A title the
// merchant wrote is theirs and is kept; a built-in method's default title (or none) reads in the
// shopper's language. An order that only kept its title (method "") is matched by that title.
func PaymentTitle(method, title, locale string) string {
	title = strings.TrimSpace(title)
	names, ok := builtInPayments[method]
	if !ok && method == "" {
		for _, candidate := range builtInPayments {
			if candidate["en"] == title {
				names, ok = candidate, true
				break
			}
		}
	}
	if !ok || (title != "" && title != names["en"]) {
		return title
	}
	tag, err := language.Parse(strings.ReplaceAll(strings.TrimSpace(locale), "_", "-"))
	if err == nil {
		base, _ := tag.Base()
		if name := names[base.String()]; name != "" {
			return name
		}
	}
	return names["en"]
}
