package catalog

// German (de) order email phrases: "Sie", as the German storefront, checkout and order status page.
var German = [...]Phrase{
	{ID: "new_order.heading", Text: "Neue Bestellung"},
	// Greeting when the shopper has no first name.
	{ID: "greeting.fallback", Text: "Hallo"},
	// Cancelled order email subject.
	{ID: "cancelled_order.subject", Text: "Bestellung #{number} wurde storniert"},
	// Cancelled order email preheader.
	{ID: "cancelled_order.preheader", Text: "Bestellung #{order_number} wurde storniert."},
	// Order number in the header of customer order emails.
	{ID: "order.header_number", Text: "Bestellung #{order_number}"},
	// Cancelled order email heading.
	{ID: "cancelled_order.heading", Text: "Ihre Bestellung wurde storniert"},
	// Cancelled order email fine print.
	{ID: "cancelled_order.fine_print", Text: "Falls Sie damit nicht gerechnet haben, antworten Sie einfach auf diese E-Mail. Wir sehen uns das an."},
	// Cancelled order email button label.
	{ID: "button.visit_our_store", Text: "Unseren Shop besuchen"},
	// Cancelled order opening paragraph.
	{ID: "cancelled_order.intro", Text: "{first_name}, Ihre Bestellung wurde storniert. Falls Sie schon bezahlt haben, wird der Betrag auf Ihre ursprüngliche Zahlungsart erstattet."},
	// Failed order email subject (expired transfer).
	{ID: "failed_order.subject", Text: "Ihre Überweisung für Bestellung #{number} ist nicht eingegangen"},
	// Failed order email subject (ordinary payment failure).
	{ID: "failed_order.subject_alternate", Text: "Zahlung für Bestellung #{number} fehlgeschlagen"},
	// Failed order email preheader (expired transfer).
	{ID: "failed_order.preheader", Text: "Ihre Überweisung für Bestellung #{order_number} ist nicht rechtzeitig eingegangen. Sie schulden uns nichts."},
	// Failed order email preheader (ordinary payment failure).
	{ID: "failed_order.preheader_alternate", Text: "Wir konnten Ihre Zahlung nicht verarbeiten. Sie können es in Ihrer Bestellung erneut versuchen."},
	// Failed order email heading (expired transfer).
	{ID: "failed_order.heading", Text: "Ihre Überweisung ist nicht eingegangen"},
	// Failed order email button label.
	{ID: "button.pay_another_way", Text: "Andere Zahlungsart wählen"},
	// Failed order email heading (ordinary payment failure).
	{ID: "failed_order.heading_alternate", Text: "Ihre Zahlung ist nicht durchgegangen"},
	// Failed-payment action button and unpaid invoice heading.
	{ID: "button.complete_your_payment", Text: "Zahlung abschließen"},
	// Failed order opening paragraph (expired transfer).
	{ID: "failed_order.intro", Text: "{first_name}, Ihre Überweisung ist nicht rechtzeitig eingegangen, deshalb wurde Ihre Bestellung nicht abgeschlossen. Sie schulden uns nichts. Wenn Sie die Artikel noch möchten, können Sie anders bezahlen, solange sie verfügbar sind."},
	// Failed order opening paragraph (ordinary payment failure).
	{ID: "failed_order.intro_alternate", Text: "{first_name}, wir konnten die Zahlung für Ihre Bestellung nicht verarbeiten, deshalb ist sie noch nicht abgeschlossen. Sie können es mit derselben oder einer anderen Zahlungsart erneut versuchen."},
	// On hold order email subject (awaiting bank transfer).
	{ID: "on_hold_order.subject", Text: "Bitte überweisen Sie den Betrag für Bestellung #{number}"},
	// On hold order email subject (standard hold).
	{ID: "on_hold_order.subject_alternate", Text: "Bestellung #{number} ist zurückgestellt"},
	// On hold order email preheader (awaiting bank transfer).
	{ID: "on_hold_order.preheader", Text: "Überweisen Sie {amount} mit dem Verwendungszweck {reference}, um Bestellung #{order_number} abzuschließen."},
	// On hold order email preheader (standard hold).
	{ID: "on_hold_order.preheader_alternate", Text: "Wir bereiten Bestellung #{order_number} vor, sobald Ihre Zahlung bestätigt ist."},
	// On hold order email heading (awaiting bank transfer).
	{ID: "on_hold_order.heading", Text: "Überweisen Sie den Betrag, um Ihre Bestellung abzuschließen"},
	// On hold order email heading (standard hold).
	{ID: "on_hold_order.heading_alternate", Text: "Ihre Bestellung ist zurückgestellt"},
	// On hold order email button label.
	{ID: "button.view_your_order", Text: "Bestellung ansehen"},
	// On hold order opening paragraph (awaiting bank transfer).
	{ID: "on_hold_order.intro", Text: "{first_name}, wir haben Ihre Bestellung erhalten. Überweisen Sie den unten stehenden Betrag mit diesem Verwendungszweck, damit wir Ihre Zahlung zuordnen können. Sobald das Geld eingegangen ist, bereiten wir Ihre Bestellung vor."},
	// On hold order opening paragraph (standard hold).
	{ID: "on_hold_order.intro_alternate", Text: "{first_name}, wir haben Ihre Bestellung erhalten. Sobald Ihre Zahlung bestätigt ist, bereiten wir sie vor."},
	// Processing order email subject (transfer received).
	{ID: "processing_order.subject", Text: "Zahlung für Bestellung #{number} erhalten"},
	// Processing order email subject (standard confirmation).
	{ID: "processing_order.subject_alternate", Text: "Bestellung #{number} bestätigt"},
	// Processing order email preheader.
	{ID: "processing_order.preheader", Text: "Wir bereiten Bestellung #{order_number} vor und melden uns, sobald sie versandt ist."},
	// Processing order email heading (transfer received).
	{ID: "processing_order.heading", Text: "Wir haben Ihre Zahlung erhalten"},
	// Processing order email heading (standard confirmation).
	{ID: "processing_order.heading_alternate", Text: "Vielen Dank für Ihren Einkauf"},
	// Processing order email link label.
	{ID: "link.visit_our_store", Text: "zum Shop"},
	// Processing order opening paragraph (transfer received).
	{ID: "processing_order.intro", Text: "{first_name}, Ihre Überweisung ist eingegangen. Wir bereiten Ihre Bestellung vor und schreiben Ihnen, sobald sie versandt ist."},
	// Processing order opening paragraph (standard confirmation).
	{ID: "processing_order.intro_alternate", Text: "{first_name}, wir bereiten Ihre Bestellung vor. Sobald sie versandt ist, schreiben wir Ihnen."},
	// Completed order email subject.
	{ID: "completed_order.subject", Text: "Bestellung #{number} ist abgeschlossen"},
	// Completed order email preheader.
	{ID: "completed_order.preheader", Text: "Bestellung #{order_number} ist abgeschlossen. Wir hoffen, Sie haben Freude daran."},
	// Completed order email heading.
	{ID: "completed_order.heading", Text: "Ihre Bestellung ist abgeschlossen"},
	// Completed order email link label.
	{ID: "link.shop_again", Text: "zum Shop"},
	// Completed order opening paragraph.
	{ID: "completed_order.intro", Text: "{first_name}, Ihre Bestellung ist abgeschlossen. Danke für Ihren Einkauf bei uns, wir hoffen, Sie haben Freude daran."},
	// Refunded order email subject (partial refund).
	{ID: "refunded_order.subject", Text: "Teilerstattung"},
	// Refunded order email subject (full refund).
	{ID: "refunded_order.subject_alternate", Text: "Erstattung"},
	// Refunded order email subject.
	{ID: "refunded_order.subject_suffix", Text: "für Bestellung #{number}"},
	// Refunded order email preheader.
	{ID: "refunded_order.preheader", Text: "Wir haben Ihnen {refund} für Bestellung #{order_number} erstattet."},
	// Refunded order email heading (partial refund).
	{ID: "refunded_order.heading", Text: "Wir haben Ihnen einen Teilbetrag erstattet"},
	// Refunded order email heading (full refund).
	{ID: "refunded_order.heading_alternate", Text: "Ihre Bestellung wurde erstattet"},
	// Refunded order opening paragraph.
	{ID: "refunded_order.intro", Text: "{first_name}, wir haben Ihnen {emphasized_refund} auf Ihre ursprüngliche Zahlungsart erstattet. Je nach Bank kann es einige Werktage dauern, bis der Betrag sichtbar ist."},
	// Invoice email subject (payment due).
	{ID: "invoice.subject", Text: "Rechnung zu Bestellung #{number}"},
	// Invoice email subject (already paid).
	{ID: "invoice.subject_alternate", Text: "Ihr Beleg für Bestellung #{number}"},
	// Invoice email preheader (payment due).
	{ID: "invoice.preheader", Text: "Ihre Bestellung #{order_number} kann jetzt bezahlt werden."},
	// Invoice email preheader (already paid).
	{ID: "invoice.preheader_alternate", Text: "Ihr Beleg für Bestellung #{order_number}."},
	// Invoice email button label.
	{ID: "button.pay_now", Text: "Jetzt bezahlen"},
	// Invoice email heading.
	{ID: "invoice.heading", Text: "Ihr Beleg"},
	// Invoice opening paragraph (payment due).
	{ID: "invoice.intro", Text: "{first_name}, hier sind die Details Ihrer Bestellung. Bezahlen Sie sicher online, wann immer es Ihnen passt."},
	// Invoice opening paragraph (already paid).
	{ID: "invoice.intro_alternate", Text: "{first_name}, hier ist der Beleg für Ihre Bestellung. Danke für Ihren Einkauf bei uns."},
	// Note email subject.
	{ID: "note.subject", Text: "Neuigkeiten zu Ihrer Bestellung #{number}"},
	// Note email preheader.
	{ID: "note.preheader", Text: "Wir haben Bestellung #{order_number} eine Notiz hinzugefügt."},
	// Note email heading.
	{ID: "note.heading", Text: "Neuigkeiten zu Ihrer Bestellung"},
	// Note opening paragraph.
	{ID: "note.intro", Text: "{first_name}, wir haben Ihrer Bestellung eine Notiz hinzugefügt:"},
	// Fulfillment created email subject.
	{ID: "fulfillment_created.subject", Text: "Bestellung #{number} ist unterwegs"},
	// Fulfillment created email preheader (partial shipment).
	{ID: "fulfillment_created.preheader", Text: "Einige Artikel aus Bestellung #{order_number} wurden versandt."},
	// Fulfillment created email preheader (whole order shipped).
	{ID: "fulfillment_created.preheader_alternate", Text: "Bestellung #{order_number} wurde versandt."},
	// Fulfillment created email heading (partial shipment).
	{ID: "fulfillment_created.heading", Text: "Einige Ihrer Artikel sind unterwegs"},
	// Fulfillment created email heading (whole order shipped).
	{ID: "fulfillment_created.heading_alternate", Text: "Ihre Bestellung ist unterwegs"},
	// Fulfillment created email button label.
	{ID: "button.track_your_package", Text: "Sendung verfolgen"},
	// Fulfillment created email link label.
	{ID: "link.view_your_order", Text: "zur Bestellung"},
	// Fulfillment created email summary heading.
	{ID: "summary.items_in_this_shipment", Text: "Artikel in dieser Sendung"},
	// Fulfillment created opening paragraph (partial shipment).
	{ID: "fulfillment_created.intro", Text: "{first_name}, ein Teil Ihrer Bestellung wurde versandt. Wir schreiben Ihnen wieder, sobald der Rest unterwegs ist."},
	// Fulfillment created opening paragraph (whole order shipped).
	{ID: "fulfillment_created.intro_alternate", Text: "{first_name}, Ihre Bestellung wurde versandt. Mit den Sendungsdaten unten können Sie ihren Weg verfolgen."},
	// Fulfillment updated email subject.
	{ID: "fulfillment_updated.subject", Text: "Versand-Update zu Bestellung #{number}"},
	// Fulfillment updated email preheader.
	{ID: "fulfillment_updated.preheader", Text: "Die Sendungsdaten Ihrer Sendung haben sich geändert."},
	// Fulfillment updated email heading.
	{ID: "fulfillment_updated.heading", Text: "Ihre Sendung wurde aktualisiert"},
	// Fulfillment updated opening paragraph.
	{ID: "fulfillment_updated.intro", Text: "{first_name}, die Sendungsdaten einer Sendung aus Ihrer Bestellung haben sich geändert. Hier ist der aktuelle Stand."},
	// Fulfillment deleted email subject.
	{ID: "fulfillment_deleted.subject", Text: "Eine Sendung aus Bestellung #{number} wurde storniert"},
	// Fulfillment deleted email preheader.
	{ID: "fulfillment_deleted.preheader", Text: "Eine Sendung aus Bestellung #{order_number} wurde storniert."},
	// Fulfillment deleted email heading.
	{ID: "fulfillment_deleted.heading", Text: "Eine Sendung wurde storniert"},
	// Fulfillment deleted email fine print.
	{ID: "fulfillment_deleted.fine_print", Text: "Fragen zu dieser Änderung? Antworten Sie auf diese E-Mail, wir helfen Ihnen gern."},
	// Fulfillment deleted email summary heading.
	{ID: "summary.items_in_the_cancelled_shipment", Text: "Artikel in der stornierten Sendung"},
	// Fulfillment deleted opening paragraph.
	{ID: "fulfillment_deleted.intro", Text: "{first_name}, eine Sendung aus Ihrer Bestellung wurde storniert. Sobald diese Artikel versandt werden, schicken wir Ihnen neue Sendungsdaten."},
	// Withdrawal acknowledgement subject and main heading.
	{ID: "withdrawal.subject", Text: "Wir haben Ihre Widerrufserklärung erhalten"},
	// Withdrawal email preheader.
	{ID: "withdrawal.preheader", Text: "Wir haben Ihre Widerrufserklärung erhalten."},
	// Withdrawal email intro.
	{ID: "withdrawal.intro", Text: "Bewahren Sie diese Eingangsbestätigung für Ihre Unterlagen auf."},
	// Connector before secondary link.
	{ID: "hero.or", Text: "oder"},
	// Customer email reply footer.
	{ID: "footer_customer.reply", Text: "Bei Fragen antworten Sie einfach auf diese E-Mail. Wir helfen Ihnen gern weiter."},
	// Order summary heading or totals label.
	{ID: "order_summary.order_summary", Text: "Bestellübersicht"},
	// Order summary heading or totals label.
	{ID: "order_summary.subtotal", Text: "Zwischensumme"},
	// Order summary heading or totals label.
	{ID: "order_summary.discount", Text: "Rabatt"},
	// Order summary heading or totals label.
	{ID: "order_summary.shipping", Text: "Versand"},
	// Order summary heading or totals label.
	{ID: "order_summary.taxes", Text: "Steuern"},
	// Order summary label of the tax a tax-inclusive total already holds.
	{ID: "order_summary.taxes_included", Text: "Inkl. MwSt."},
	// Order summary heading or totals label.
	{ID: "order_summary.total", Text: "Gesamt"},
	// Order summary heading or totals label.
	{ID: "order_summary.refunded", Text: "Erstattet"},
	// Order summary heading or totals label.
	{ID: "order_summary.you_saved", Text: "Sie haben {discount} gespart"},
	// Customer details heading or field label.
	{ID: "customer_info.customer_information", Text: "Kundendaten"},
	// Customer details heading or field label.
	{ID: "customer_info.customer", Text: "Kundendaten"},
	// Customer details heading or field label.
	{ID: "customer_info.contact", Text: "Kontakt"},
	// Customer details heading or field label.
	{ID: "customer_info.note_from_customer", Text: "Bestellnotiz"},
	// Customer details heading or field label.
	{ID: "customer_info.pickup_point", Text: "Abholstation"},
	// Customer details heading or field label.
	{ID: "customer_info.shipping_address", Text: "Lieferadresse"},
	// Customer details heading or field label.
	{ID: "customer_info.billing_address", Text: "Rechnungsadresse"},
	// Customer details heading or field label.
	{ID: "customer_info.shipping_method", Text: "Versandart"},
	// Customer details heading or field label.
	{ID: "customer_info.payment_method", Text: "Zahlungsart"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bank_transfer_details", Text: "Überweisungsdaten"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.amount", Text: "Betrag"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.reference", Text: "Verwendungszweck"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_holder", Text: "Kontoinhaber"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.iban", Text: "IBAN"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bic", Text: "BIC"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.how_to_pay", Text: "So bezahlen Sie"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_name", Text: "Kontoinhaber"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bank", Text: "Bank"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_number", Text: "Kontonummer"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.sort_code", Text: "Bankleitzahl"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.tracking", Text: "Sendungsverfolgung"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.carrier", Text: "Versanddienstleister"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.tracking_number", Text: "Sendungsnummer"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.track_package", Text: "Sendung verfolgen"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.statement", Text: "Hiermit widerrufe ich den unten bezeichneten Vertrag im angegebenen Umfang."},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.name", Text: "Name"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.contract_reference", Text: "Vertragsnummer"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.scope", Text: "Umfang"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.whole_contract", Text: "Gesamter Vertrag"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.acknowledgement_email", Text: "E-Mail-Adresse für die Eingangsbestätigung"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.received_utc", Text: "Eingegangen (UTC)"},
	// Customer sign-in code email subject.
	{ID: "customer_code.subject", Text: "{code} ist Ihr Anmeldecode für {shop_name}"},
	// Customer sign-in code email preheader.
	{ID: "customer_code.preheader", Text: "Ihr Anmeldecode ist 10 Minuten lang gültig."},
	// Customer sign-in code email heading.
	{ID: "customer_code.heading", Text: "Ihr Anmeldecode"},
	// Customer sign-in code email introduction.
	{ID: "customer_code.intro", Text: "Geben Sie diesen Code ein, um sich bei {shop} anzumelden. Er ist 10 Minuten lang gültig."},
	// Customer sign-in code email fine print.
	{ID: "customer_code.fine_print", Text: "Geben Sie diesen Code niemals weiter. Wenn Sie nicht versucht haben, sich anzumelden, können Sie diese E-Mail ignorieren."},
}
