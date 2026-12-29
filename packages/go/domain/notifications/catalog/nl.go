package catalog

// Dutch (nl) order email phrases: informal "je/jouw", as the Dutch storefront.
var Dutch = [...]Phrase{
	{ID: "new_order.heading", Text: "Nieuwe bestelling"},
	// Greeting when the shopper has no first name.
	{ID: "greeting.fallback", Text: "Hallo"},
	// Cancelled order email subject.
	{ID: "cancelled_order.subject", Text: "Bestelling #{number} is geannuleerd"},
	// Cancelled order email preheader.
	{ID: "cancelled_order.preheader", Text: "Bestelling #{order_number} is geannuleerd."},
	// Order number in the header of customer order emails.
	{ID: "order.header_number", Text: "Bestelling #{order_number}"},
	// Cancelled order email heading.
	{ID: "cancelled_order.heading", Text: "Je bestelling is geannuleerd"},
	// Cancelled order email fine print.
	{ID: "cancelled_order.fine_print", Text: "Had je dit niet verwacht? Beantwoord deze e-mail, dan zoeken we het uit."},
	// Cancelled order email button label.
	{ID: "button.visit_our_store", Text: "Naar onze winkel"},
	// Cancelled order opening paragraph.
	{ID: "cancelled_order.intro", Text: "{first_name}, je bestelling is geannuleerd. Als je al hebt betaald, wordt het bedrag terugbetaald via je oorspronkelijke betaalmethode."},
	// Failed order email subject (expired transfer).
	{ID: "failed_order.subject", Text: "Je overschrijving voor bestelling #{number} is niet aangekomen"},
	// Failed order email subject (ordinary payment failure).
	{ID: "failed_order.subject_alternate", Text: "Betaling voor bestelling #{number} is niet gelukt"},
	// Failed order email preheader (expired transfer).
	{ID: "failed_order.preheader", Text: "We hebben je overschrijving voor bestelling #{order_number} niet op tijd ontvangen. Je bent ons niets verschuldigd."},
	// Failed order email preheader (ordinary payment failure).
	{ID: "failed_order.preheader_alternate", Text: "We konden je betaling niet verwerken. Je kunt het opnieuw proberen via je bestelling."},
	// Failed order email heading (expired transfer).
	{ID: "failed_order.heading", Text: "Je overschrijving is niet aangekomen"},
	// Failed order email button label.
	{ID: "button.pay_another_way", Text: "Anders betalen"},
	// Failed order email heading (ordinary payment failure).
	{ID: "failed_order.heading_alternate", Text: "Je betaling is niet gelukt"},
	// Failed-payment action button and unpaid invoice heading.
	{ID: "button.complete_your_payment", Text: "Je betaling afronden"},
	// Failed order opening paragraph (expired transfer).
	{ID: "failed_order.intro", Text: "{first_name}, we hebben je overschrijving niet op tijd ontvangen, dus je bestelling is niet geplaatst. Je bent ons niets verschuldigd. Wil je de artikelen nog steeds? Dan kun je op een andere manier betalen zolang ze beschikbaar zijn."},
	// Failed order opening paragraph (ordinary payment failure).
	{ID: "failed_order.intro_alternate", Text: "{first_name}, we konden de betaling voor je bestelling niet verwerken, dus je bestelling is nog niet geplaatst. Je kunt het opnieuw proberen met dezelfde of een andere betaalmethode."},
	// On hold order email subject (awaiting bank transfer).
	{ID: "on_hold_order.subject", Text: "Rond je overschrijving voor bestelling #{number} af"},
	// On hold order email subject (standard hold).
	{ID: "on_hold_order.subject_alternate", Text: "Bestelling #{number} staat in de wacht"},
	// On hold order email preheader (awaiting bank transfer).
	{ID: "on_hold_order.preheader", Text: "Maak {amount} over met betalingskenmerk {reference} om bestelling #{order_number} af te ronden."},
	// On hold order email preheader (standard hold).
	{ID: "on_hold_order.preheader_alternate", Text: "We maken bestelling #{order_number} klaar zodra je betaling is bevestigd."},
	// On hold order email heading (awaiting bank transfer).
	{ID: "on_hold_order.heading", Text: "Maak het bedrag over om je bestelling af te ronden"},
	// On hold order email heading (standard hold).
	{ID: "on_hold_order.heading_alternate", Text: "Je bestelling staat in de wacht"},
	// On hold order email button label.
	{ID: "button.view_your_order", Text: "Bestelling bekijken"},
	// On hold order opening paragraph (awaiting bank transfer).
	{ID: "on_hold_order.intro", Text: "{first_name}, we hebben je bestelling ontvangen. Maak het bedrag hieronder over met dit betalingskenmerk, zodat we je betaling kunnen koppelen. Zodra het geld binnen is, maken we je bestelling klaar."},
	// On hold order opening paragraph (standard hold).
	{ID: "on_hold_order.intro_alternate", Text: "{first_name}, we hebben je bestelling ontvangen. Zodra je betaling is bevestigd, maken we je bestelling klaar."},
	// Processing order email subject (transfer received).
	{ID: "processing_order.subject", Text: "Betaling ontvangen voor bestelling #{number}"},
	// Processing order email subject (standard confirmation).
	{ID: "processing_order.subject_alternate", Text: "Bestelling #{number} bevestigd"},
	// Processing order email preheader.
	{ID: "processing_order.preheader", Text: "We maken bestelling #{order_number} klaar en laten je weten wanneer die is verzonden."},
	// Processing order email heading (transfer received).
	{ID: "processing_order.heading", Text: "We hebben je betaling ontvangen"},
	// Processing order email heading (standard confirmation).
	{ID: "processing_order.heading_alternate", Text: "Bedankt voor je aankoop"},
	// Processing order email link label.
	{ID: "link.visit_our_store", Text: "naar onze winkel"},
	// Processing order opening paragraph (transfer received).
	{ID: "processing_order.intro", Text: "{first_name}, je overschrijving is binnen. We maken je bestelling klaar en mailen je zodra die is verzonden."},
	// Processing order opening paragraph (standard confirmation).
	{ID: "processing_order.intro_alternate", Text: "{first_name}, we maken je bestelling klaar. We mailen je zodra die is verzonden."},
	// Completed order email subject.
	{ID: "completed_order.subject", Text: "Bestelling #{number} is afgerond"},
	// Completed order email preheader.
	{ID: "completed_order.preheader", Text: "Bestelling #{order_number} is afgerond. We hopen dat je er blij mee bent."},
	// Completed order email heading.
	{ID: "completed_order.heading", Text: "Je bestelling is afgerond"},
	// Completed order email link label.
	{ID: "link.shop_again", Text: "opnieuw winkelen"},
	// Completed order opening paragraph.
	{ID: "completed_order.intro", Text: "{first_name}, je bestelling is afgerond. Bedankt voor je aankoop, we hopen dat je er blij mee bent."},
	// Refunded order email subject (partial refund).
	{ID: "refunded_order.subject", Text: "Gedeeltelijke terugbetaling"},
	// Refunded order email subject (full refund).
	{ID: "refunded_order.subject_alternate", Text: "Terugbetaling"},
	// Refunded order email subject.
	{ID: "refunded_order.subject_suffix", Text: "voor bestelling #{number}"},
	// Refunded order email preheader.
	{ID: "refunded_order.preheader", Text: "We hebben {refund} terugbetaald voor bestelling #{order_number}."},
	// Refunded order email heading (partial refund).
	{ID: "refunded_order.heading", Text: "We hebben een deel terugbetaald"},
	// Refunded order email heading (full refund).
	{ID: "refunded_order.heading_alternate", Text: "Je bestelling is terugbetaald"},
	// Refunded order opening paragraph.
	{ID: "refunded_order.intro", Text: "{first_name}, we hebben {emphasized_refund} terugbetaald via je oorspronkelijke betaalmethode. Afhankelijk van je bank kan het een paar werkdagen duren voordat je het bedrag ziet."},
	// Invoice email subject (payment due).
	{ID: "invoice.subject", Text: "Factuur voor bestelling #{number}"},
	// Invoice email subject (already paid).
	{ID: "invoice.subject_alternate", Text: "Je betaalbewijs voor bestelling #{number}"},
	// Invoice email preheader (payment due).
	{ID: "invoice.preheader", Text: "Je bestelling #{order_number} staat klaar om te betalen."},
	// Invoice email preheader (already paid).
	{ID: "invoice.preheader_alternate", Text: "Je betaalbewijs voor bestelling #{order_number}."},
	// Invoice email button label.
	{ID: "button.pay_now", Text: "Nu betalen"},
	// Invoice email heading.
	{ID: "invoice.heading", Text: "Je betaalbewijs"},
	// Invoice opening paragraph (payment due).
	{ID: "invoice.intro", Text: "{first_name}, hier zijn de gegevens van je bestelling. Betaal veilig online wanneer het jou uitkomt."},
	// Invoice opening paragraph (already paid).
	{ID: "invoice.intro_alternate", Text: "{first_name}, hier is het betaalbewijs voor je bestelling. Bedankt voor je aankoop."},
	// Note email subject.
	{ID: "note.subject", Text: "Update over je bestelling #{number}"},
	// Note email preheader.
	{ID: "note.preheader", Text: "We hebben een notitie toegevoegd aan bestelling #{order_number}."},
	// Note email heading.
	{ID: "note.heading", Text: "Update over je bestelling"},
	// Note opening paragraph.
	{ID: "note.intro", Text: "{first_name}, we hebben een notitie aan je bestelling toegevoegd:"},
	// Fulfillment created email subject.
	{ID: "fulfillment_created.subject", Text: "Bestelling #{number} is onderweg"},
	// Fulfillment created email preheader (partial shipment).
	{ID: "fulfillment_created.preheader", Text: "Enkele artikelen uit bestelling #{order_number} zijn verzonden."},
	// Fulfillment created email preheader (whole order shipped).
	{ID: "fulfillment_created.preheader_alternate", Text: "Bestelling #{order_number} is verzonden."},
	// Fulfillment created email heading (partial shipment).
	{ID: "fulfillment_created.heading", Text: "Enkele van je artikelen zijn onderweg"},
	// Fulfillment created email heading (whole order shipped).
	{ID: "fulfillment_created.heading_alternate", Text: "Je bestelling is onderweg"},
	// Fulfillment created email button label.
	{ID: "button.track_your_package", Text: "Pakket volgen"},
	// Fulfillment created email link label.
	{ID: "link.view_your_order", Text: "je bestelling bekijken"},
	// Fulfillment created email summary heading.
	{ID: "summary.items_in_this_shipment", Text: "Artikelen in deze zending"},
	// Fulfillment created opening paragraph (partial shipment).
	{ID: "fulfillment_created.intro", Text: "{first_name}, een deel van je bestelling is verzonden. We mailen je opnieuw zodra de rest onderweg is."},
	// Fulfillment created opening paragraph (whole order shipped).
	{ID: "fulfillment_created.intro_alternate", Text: "{first_name}, je bestelling is verzonden. Met de trackinggegevens hieronder kun je de zending volgen."},
	// Fulfillment updated email subject.
	{ID: "fulfillment_updated.subject", Text: "Verzendupdate voor bestelling #{number}"},
	// Fulfillment updated email preheader.
	{ID: "fulfillment_updated.preheader", Text: "De trackinggegevens van je zending zijn gewijzigd."},
	// Fulfillment updated email heading.
	{ID: "fulfillment_updated.heading", Text: "Je zending is bijgewerkt"},
	// Fulfillment updated opening paragraph.
	{ID: "fulfillment_updated.intro", Text: "{first_name}, de trackinggegevens van een zending uit je bestelling zijn gewijzigd. Dit zijn de nieuwste gegevens."},
	// Fulfillment deleted email subject.
	{ID: "fulfillment_deleted.subject", Text: "Een zending uit bestelling #{number} is geannuleerd"},
	// Fulfillment deleted email preheader.
	{ID: "fulfillment_deleted.preheader", Text: "Een zending uit bestelling #{order_number} is geannuleerd."},
	// Fulfillment deleted email heading.
	{ID: "fulfillment_deleted.heading", Text: "Een zending is geannuleerd"},
	// Fulfillment deleted email fine print.
	{ID: "fulfillment_deleted.fine_print", Text: "Vragen over deze wijziging? Beantwoord deze e-mail, dan helpen we je verder."},
	// Fulfillment deleted email summary heading.
	{ID: "summary.items_in_the_cancelled_shipment", Text: "Artikelen in de geannuleerde zending"},
	// Fulfillment deleted opening paragraph.
	{ID: "fulfillment_deleted.intro", Text: "{first_name}, een zending uit je bestelling is geannuleerd. We sturen je nieuwe trackinggegevens zodra deze artikelen worden verzonden."},
	// Withdrawal acknowledgement subject and main heading.
	{ID: "withdrawal.subject", Text: "We hebben je herroepingsverklaring ontvangen"},
	// Withdrawal email preheader.
	{ID: "withdrawal.preheader", Text: "We hebben je herroepingsverklaring ontvangen."},
	// Withdrawal email intro.
	{ID: "withdrawal.intro", Text: "Bewaar deze ontvangstbevestiging voor je administratie."},
	// Connector before secondary link.
	{ID: "hero.or", Text: "of"},
	// Customer email reply footer.
	{ID: "footer_customer.reply", Text: "Heb je vragen? Beantwoord deze e-mail, we helpen je graag."},
	// Order summary heading or totals label.
	{ID: "order_summary.order_summary", Text: "Besteloverzicht"},
	// Order summary heading or totals label.
	{ID: "order_summary.subtotal", Text: "Subtotaal"},
	// Order summary heading or totals label.
	{ID: "order_summary.discount", Text: "Korting"},
	// Order summary heading or totals label.
	{ID: "order_summary.shipping", Text: "Verzending"},
	// Order summary heading or totals label.
	{ID: "order_summary.taxes", Text: "Btw"},
	// Order summary label of the tax a tax-inclusive total already holds.
	{ID: "order_summary.taxes_included", Text: "Incl. btw"},
	// Order summary heading or totals label.
	{ID: "order_summary.total", Text: "Totaal"},
	// Order summary heading or totals label.
	{ID: "order_summary.refunded", Text: "Terugbetaald"},
	// Order summary heading or totals label.
	{ID: "order_summary.you_saved", Text: "Je hebt {discount} bespaard"},
	// Customer details heading or field label.
	{ID: "customer_info.customer_information", Text: "Klantgegevens"},
	// Customer details heading or field label.
	{ID: "customer_info.customer", Text: "Klant"},
	// Customer details heading or field label.
	{ID: "customer_info.contact", Text: "Contact"},
	// Customer details heading or field label.
	{ID: "customer_info.note_from_customer", Text: "Opmerking bij bestelling"},
	// Customer details heading or field label.
	{ID: "customer_info.pickup_point", Text: "Afhaalpunt"},
	// Customer details heading or field label.
	{ID: "customer_info.shipping_address", Text: "Bezorgadres"},
	// Customer details heading or field label.
	{ID: "customer_info.billing_address", Text: "Factuuradres"},
	// Customer details heading or field label.
	{ID: "customer_info.shipping_method", Text: "Verzendmethode"},
	// Customer details heading or field label.
	{ID: "customer_info.payment_method", Text: "Betaalmethode"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bank_transfer_details", Text: "Gegevens voor de overschrijving"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.amount", Text: "Bedrag"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.reference", Text: "Betalingskenmerk"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_holder", Text: "Rekeninghouder"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.iban", Text: "IBAN"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bic", Text: "BIC"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.how_to_pay", Text: "Zo betaal je"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_name", Text: "Naam rekeninghouder"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bank", Text: "Bank"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_number", Text: "Rekeningnummer"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.sort_code", Text: "Sort code"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.tracking", Text: "Zending volgen"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.carrier", Text: "Vervoerder"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.tracking_number", Text: "Trackingnummer"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.track_package", Text: "Pakket volgen"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.statement", Text: "Hierbij herroep ik de hieronder genoemde overeenkomst."},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.name", Text: "Naam"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.contract_reference", Text: "Overeenkomstnummer"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.scope", Text: "Omvang"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.whole_contract", Text: "Hele overeenkomst"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.acknowledgement_email", Text: "E-mailadres voor de ontvangstbevestiging"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.received_utc", Text: "Ontvangen (UTC)"},
	// Customer sign-in code email subject.
	{ID: "customer_code.subject", Text: "{code} is je inlogcode voor {shop_name}"},
	// Customer sign-in code email preheader.
	{ID: "customer_code.preheader", Text: "Je inlogcode verloopt over 10 minuten."},
	// Customer sign-in code email heading.
	{ID: "customer_code.heading", Text: "Je inlogcode"},
	// Customer sign-in code email introduction.
	{ID: "customer_code.intro", Text: "Voer deze code in om in te loggen bij {shop}. De code verloopt over 10 minuten."},
	// Customer sign-in code email fine print.
	{ID: "customer_code.fine_print", Text: "Deel deze code met niemand. Heb je niet geprobeerd in te loggen? Dan kun je deze e-mail negeren."},
}
