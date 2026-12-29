package catalog

// Polish (pl) order email phrases: informal second person with capitalised "Twój/Ci", as the Polish storefront.
var Polish = [...]Phrase{
	{ID: "new_order.heading", Text: "Nowe zamówienie"},
	// Greeting when the shopper has no first name.
	{ID: "greeting.fallback", Text: "Cześć"},
	// Cancelled order email subject.
	{ID: "cancelled_order.subject", Text: "Zamówienie nr {number} zostało anulowane"},
	// Cancelled order email preheader.
	{ID: "cancelled_order.preheader", Text: "Zamówienie nr {order_number} zostało anulowane."},
	// Order number in the header of customer order emails.
	{ID: "order.header_number", Text: "Zamówienie nr {order_number}"},
	// Cancelled order email heading.
	{ID: "cancelled_order.heading", Text: "Twoje zamówienie zostało anulowane"},
	// Cancelled order email fine print.
	{ID: "cancelled_order.fine_print", Text: "Jeśli to dla Ciebie zaskoczenie, odpowiedz na tę wiadomość, a sprawdzimy, co się stało."},
	// Cancelled order email button label.
	{ID: "button.visit_our_store", Text: "Odwiedź nasz sklep"},
	// Cancelled order opening paragraph.
	{ID: "cancelled_order.intro", Text: "{first_name}, Twoje zamówienie zostało anulowane. Jeśli płatność została już dokonana, zwrot trafi na metodę płatności użytą przy zamówieniu."},
	// Failed order email subject (expired transfer).
	{ID: "failed_order.subject", Text: "Przelew za zamówienie nr {number} nie dotarł"},
	// Failed order email subject (ordinary payment failure).
	{ID: "failed_order.subject_alternate", Text: "Płatność za zamówienie nr {number} nie powiodła się"},
	// Failed order email preheader (expired transfer).
	{ID: "failed_order.preheader", Text: "Nie otrzymaliśmy na czas przelewu za zamówienie nr {order_number}. Nie musisz nic płacić."},
	// Failed order email preheader (ordinary payment failure).
	{ID: "failed_order.preheader_alternate", Text: "Nie udało się przetworzyć płatności. Możesz spróbować ponownie z poziomu zamówienia."},
	// Failed order email heading (expired transfer).
	{ID: "failed_order.heading", Text: "Przelew nie dotarł"},
	// Failed order email button label.
	{ID: "button.pay_another_way", Text: "Zapłać w inny sposób"},
	// Failed order email heading (ordinary payment failure).
	{ID: "failed_order.heading_alternate", Text: "Płatność nie powiodła się"},
	// Failed-payment action button and unpaid invoice heading.
	{ID: "button.complete_your_payment", Text: "Dokończ płatność"},
	// Failed order opening paragraph (expired transfer).
	{ID: "failed_order.intro", Text: "{first_name}, nie otrzymaliśmy Twojego przelewu na czas, więc zamówienie nie zostało złożone. Nie musisz nic płacić. Jeśli nadal chcesz te produkty, możesz zapłacić w inny sposób, dopóki są dostępne."},
	// Failed order opening paragraph (ordinary payment failure).
	{ID: "failed_order.intro_alternate", Text: "{first_name}, nie udało się przetworzyć płatności za Twoje zamówienie, więc nie zostało jeszcze złożone. Możesz spróbować ponownie tą samą lub inną metodą płatności."},
	// On hold order email subject (awaiting bank transfer).
	{ID: "on_hold_order.subject", Text: "Dokończ przelew za zamówienie nr {number}"},
	// On hold order email subject (standard hold).
	{ID: "on_hold_order.subject_alternate", Text: "Zamówienie nr {number} jest wstrzymane"},
	// On hold order email preheader (awaiting bank transfer).
	{ID: "on_hold_order.preheader", Text: "Przelej {amount} z tytułem przelewu {reference}, aby dokończyć zamówienie nr {order_number}."},
	// On hold order email preheader (standard hold).
	{ID: "on_hold_order.preheader_alternate", Text: "Zaczniemy przygotowywać zamówienie nr {order_number}, gdy tylko Twoja płatność zostanie potwierdzona."},
	// On hold order email heading (awaiting bank transfer).
	{ID: "on_hold_order.heading", Text: "Przelej kwotę, aby dokończyć zamówienie"},
	// On hold order email heading (standard hold).
	{ID: "on_hold_order.heading_alternate", Text: "Twoje zamówienie jest wstrzymane"},
	// On hold order email button label.
	{ID: "button.view_your_order", Text: "Zobacz zamówienie"},
	// On hold order opening paragraph (awaiting bank transfer).
	{ID: "on_hold_order.intro", Text: "{first_name}, otrzymaliśmy Twoje zamówienie. Przelej poniższą kwotę z tym tytułem przelewu, abyśmy mogli przypisać Twoją płatność. Zaczniemy przygotowywać zamówienie, gdy pieniądze dotrą."},
	// On hold order opening paragraph (standard hold).
	{ID: "on_hold_order.intro_alternate", Text: "{first_name}, otrzymaliśmy Twoje zamówienie. Zaczniemy je przygotowywać, gdy tylko Twoja płatność zostanie potwierdzona."},
	// Processing order email subject (transfer received).
	{ID: "processing_order.subject", Text: "Otrzymaliśmy płatność za zamówienie nr {number}"},
	// Processing order email subject (standard confirmation).
	{ID: "processing_order.subject_alternate", Text: "Zamówienie nr {number} zostało potwierdzone"},
	// Processing order email preheader.
	{ID: "processing_order.preheader", Text: "Przygotowujemy zamówienie nr {order_number} i damy Ci znać, gdy je wyślemy."},
	// Processing order email heading (transfer received).
	{ID: "processing_order.heading", Text: "Otrzymaliśmy Twoją płatność"},
	// Processing order email heading (standard confirmation).
	{ID: "processing_order.heading_alternate", Text: "Dziękujemy za zakupy"},
	// Processing order email link label.
	{ID: "link.visit_our_store", Text: "odwiedź sklep"},
	// Processing order opening paragraph (transfer received).
	{ID: "processing_order.intro", Text: "{first_name}, Twój przelew dotarł. Przygotowujemy zamówienie i napiszemy do Ciebie, gdy tylko je wyślemy."},
	// Processing order opening paragraph (standard confirmation).
	{ID: "processing_order.intro_alternate", Text: "{first_name}, przygotowujemy Twoje zamówienie. Napiszemy do Ciebie, gdy tylko je wyślemy."},
	// Completed order email subject.
	{ID: "completed_order.subject", Text: "Zamówienie nr {number} zostało zrealizowane"},
	// Completed order email preheader.
	{ID: "completed_order.preheader", Text: "Zamówienie nr {order_number} zostało zrealizowane. Mamy nadzieję, że zakupy Ci się spodobają."},
	// Completed order email heading.
	{ID: "completed_order.heading", Text: "Twoje zamówienie zostało zrealizowane"},
	// Completed order email link label.
	{ID: "link.shop_again", Text: "wróć do sklepu"},
	// Completed order opening paragraph.
	{ID: "completed_order.intro", Text: "{first_name}, Twoje zamówienie zostało zrealizowane. Dziękujemy za zakupy i mamy nadzieję, że Ci się spodobają."},
	// Refunded order email subject (partial refund).
	{ID: "refunded_order.subject", Text: "Częściowy zwrot pieniędzy"},
	// Refunded order email subject (full refund).
	{ID: "refunded_order.subject_alternate", Text: "Zwrot pieniędzy"},
	// Refunded order email subject.
	{ID: "refunded_order.subject_suffix", Text: "za zamówienie nr {number}"},
	// Refunded order email preheader.
	{ID: "refunded_order.preheader", Text: "Zwróciliśmy {refund} za zamówienie nr {order_number}."},
	// Refunded order email heading (partial refund).
	{ID: "refunded_order.heading", Text: "Zwróciliśmy część pieniędzy"},
	// Refunded order email heading (full refund).
	{ID: "refunded_order.heading_alternate", Text: "Pieniądze za zamówienie zostały zwrócone"},
	// Refunded order opening paragraph.
	{ID: "refunded_order.intro", Text: "{first_name}, zwróciliśmy {emphasized_refund} na metodę płatności użytą przy zamówieniu. W zależności od banku pieniądze mogą pojawić się dopiero po kilku dniach roboczych."},
	// Invoice email subject (payment due).
	{ID: "invoice.subject", Text: "Zapłać za zamówienie nr {number}"},
	// Invoice email subject (already paid).
	{ID: "invoice.subject_alternate", Text: "Potwierdzenie płatności za zamówienie nr {number}"},
	// Invoice email preheader (payment due).
	{ID: "invoice.preheader", Text: "Twoje zamówienie nr {order_number} czeka na płatność."},
	// Invoice email preheader (already paid).
	{ID: "invoice.preheader_alternate", Text: "Potwierdzenie płatności za zamówienie nr {order_number}."},
	// Invoice email button label.
	{ID: "button.pay_now", Text: "Zapłać teraz"},
	// Invoice email heading.
	{ID: "invoice.heading", Text: "Potwierdzenie płatności"},
	// Invoice opening paragraph (payment due).
	{ID: "invoice.intro", Text: "{first_name}, oto szczegóły Twojego zamówienia. Zapłać bezpiecznie online, kiedy chcesz."},
	// Invoice opening paragraph (already paid).
	{ID: "invoice.intro_alternate", Text: "{first_name}, oto potwierdzenie płatności za Twoje zamówienie. Dziękujemy za zakupy."},
	// Note email subject.
	{ID: "note.subject", Text: "Informacja o Twoim zamówieniu nr {number}"},
	// Note email preheader.
	{ID: "note.preheader", Text: "Dodaliśmy notatkę do zamówienia nr {order_number}."},
	// Note email heading.
	{ID: "note.heading", Text: "Informacja o Twoim zamówieniu"},
	// Note opening paragraph.
	{ID: "note.intro", Text: "{first_name}, dodaliśmy notatkę do Twojego zamówienia:"},
	// Fulfillment created email subject.
	{ID: "fulfillment_created.subject", Text: "Zamówienie nr {number} jest w drodze"},
	// Fulfillment created email preheader (partial shipment).
	{ID: "fulfillment_created.preheader", Text: "Część produktów z zamówienia nr {order_number} została wysłana."},
	// Fulfillment created email preheader (whole order shipped).
	{ID: "fulfillment_created.preheader_alternate", Text: "Zamówienie nr {order_number} zostało wysłane."},
	// Fulfillment created email heading (partial shipment).
	{ID: "fulfillment_created.heading", Text: "Część Twoich produktów jest w drodze"},
	// Fulfillment created email heading (whole order shipped).
	{ID: "fulfillment_created.heading_alternate", Text: "Twoje zamówienie jest w drodze"},
	// Fulfillment created email button label.
	{ID: "button.track_your_package", Text: "Śledź przesyłkę"},
	// Fulfillment created email link label.
	{ID: "link.view_your_order", Text: "zobacz zamówienie"},
	// Fulfillment created email summary heading.
	{ID: "summary.items_in_this_shipment", Text: "Produkty w tej przesyłce"},
	// Fulfillment created opening paragraph (partial shipment).
	{ID: "fulfillment_created.intro", Text: "{first_name}, część Twojego zamówienia została wysłana. Napiszemy ponownie, gdy reszta będzie w drodze."},
	// Fulfillment created opening paragraph (whole order shipped).
	{ID: "fulfillment_created.intro_alternate", Text: "{first_name}, Twoje zamówienie zostało wysłane. Możesz śledzić przesyłkę, korzystając z poniższych danych."},
	// Fulfillment updated email subject.
	{ID: "fulfillment_updated.subject", Text: "Zmiana w wysyłce zamówienia nr {number}"},
	// Fulfillment updated email preheader.
	{ID: "fulfillment_updated.preheader", Text: "Zmieniły się dane do śledzenia Twojej przesyłki."},
	// Fulfillment updated email heading.
	{ID: "fulfillment_updated.heading", Text: "Twoja przesyłka została zaktualizowana"},
	// Fulfillment updated opening paragraph.
	{ID: "fulfillment_updated.intro", Text: "{first_name}, zmieniły się dane do śledzenia przesyłki z Twojego zamówienia. Oto najnowsze informacje."},
	// Fulfillment deleted email subject.
	{ID: "fulfillment_deleted.subject", Text: "Przesyłka z zamówienia nr {number} została anulowana"},
	// Fulfillment deleted email preheader.
	{ID: "fulfillment_deleted.preheader", Text: "Przesyłka z zamówienia nr {order_number} została anulowana."},
	// Fulfillment deleted email heading.
	{ID: "fulfillment_deleted.heading", Text: "Przesyłka została anulowana"},
	// Fulfillment deleted email fine print.
	{ID: "fulfillment_deleted.fine_print", Text: "Masz pytania dotyczące tej zmiany? Odpowiedz na tę wiadomość, a chętnie pomożemy."},
	// Fulfillment deleted email summary heading.
	{ID: "summary.items_in_the_cancelled_shipment", Text: "Produkty z anulowanej przesyłki"},
	// Fulfillment deleted opening paragraph.
	{ID: "fulfillment_deleted.intro", Text: "{first_name}, przesyłka z Twojego zamówienia została anulowana. Gdy te produkty zostaną wysłane, prześlemy Ci nowe dane do śledzenia."},
	// Withdrawal acknowledgement subject and main heading.
	{ID: "withdrawal.subject", Text: "Otrzymaliśmy Twoje oświadczenie o odstąpieniu od umowy"},
	// Withdrawal email preheader.
	{ID: "withdrawal.preheader", Text: "Otrzymaliśmy Twoje oświadczenie o odstąpieniu od umowy."},
	// Withdrawal email intro.
	{ID: "withdrawal.intro", Text: "Zachowaj to potwierdzenie w swojej dokumentacji."},
	// Connector before secondary link.
	{ID: "hero.or", Text: "lub"},
	// Customer email reply footer.
	{ID: "footer_customer.reply", Text: "Jeśli masz pytania, odpowiedz na tę wiadomość. Chętnie pomożemy."},
	// Order summary heading or totals label.
	{ID: "order_summary.order_summary", Text: "Podsumowanie zamówienia"},
	// Order summary heading or totals label.
	{ID: "order_summary.subtotal", Text: "Wartość produktów"},
	// Order summary heading or totals label.
	{ID: "order_summary.discount", Text: "Rabat"},
	// Order summary heading or totals label.
	{ID: "order_summary.shipping", Text: "Dostawa"},
	// Order summary heading or totals label.
	{ID: "order_summary.taxes", Text: "VAT"},
	// Order summary label of the tax a tax-inclusive total already holds.
	{ID: "order_summary.taxes_included", Text: "W tym VAT"},
	// Order summary heading or totals label.
	{ID: "order_summary.total", Text: "Razem"},
	// Order summary heading or totals label.
	{ID: "order_summary.refunded", Text: "Zwrócono"},
	// Order summary heading or totals label.
	{ID: "order_summary.you_saved", Text: "Oszczędzasz {discount}"},
	// Customer details heading or field label.
	{ID: "customer_info.customer_information", Text: "Dane klienta"},
	// Customer details heading or field label.
	{ID: "customer_info.customer", Text: "Klient"},
	// Customer details heading or field label.
	{ID: "customer_info.contact", Text: "Kontakt"},
	// Customer details heading or field label.
	{ID: "customer_info.note_from_customer", Text: "Uwagi do zamówienia"},
	// Customer details heading or field label.
	{ID: "customer_info.pickup_point", Text: "Punkt odbioru"},
	// Customer details heading or field label.
	{ID: "customer_info.shipping_address", Text: "Adres dostawy"},
	// Customer details heading or field label.
	{ID: "customer_info.billing_address", Text: "Adres rozliczeniowy"},
	// Customer details heading or field label.
	{ID: "customer_info.shipping_method", Text: "Sposób dostawy"},
	// Customer details heading or field label.
	{ID: "customer_info.payment_method", Text: "Metoda płatności"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bank_transfer_details", Text: "Dane do przelewu"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.amount", Text: "Kwota"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.reference", Text: "Tytuł przelewu"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_holder", Text: "Odbiorca"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.iban", Text: "IBAN"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bic", Text: "BIC"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.how_to_pay", Text: "Jak zapłacić"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_name", Text: "Nazwa odbiorcy"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bank", Text: "Bank"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_number", Text: "Numer konta"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.sort_code", Text: "Numer rozliczeniowy"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.tracking", Text: "Śledzenie przesyłki"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.carrier", Text: "Przewoźnik"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.tracking_number", Text: "Numer przesyłki"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.track_package", Text: "Śledź przesyłkę"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.statement", Text: "Niniejszym odstępuję od umowy wskazanej poniżej."},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.name", Text: "Imię i nazwisko"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.contract_reference", Text: "Numer umowy"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.scope", Text: "Zakres"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.whole_contract", Text: "Cała umowa"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.acknowledgement_email", Text: "E-mail do potwierdzenia"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.received_utc", Text: "Data otrzymania (UTC)"},
	// Customer sign-in code email subject.
	{ID: "customer_code.subject", Text: "{code} to Twój kod logowania do {shop_name}"},
	// Customer sign-in code email preheader.
	{ID: "customer_code.preheader", Text: "Twój kod logowania wygaśnie za 10 minut."},
	// Customer sign-in code email heading.
	{ID: "customer_code.heading", Text: "Twój kod logowania"},
	// Customer sign-in code email introduction.
	{ID: "customer_code.intro", Text: "Wpisz ten kod, aby zalogować się do {shop}. Kod wygaśnie za 10 minut."},
	// Customer sign-in code email fine print.
	{ID: "customer_code.fine_print", Text: "Nie udostępniaj tego kodu nikomu. Jeśli to nie Ty próbujesz się zalogować, zignoruj tę wiadomość."},
}
