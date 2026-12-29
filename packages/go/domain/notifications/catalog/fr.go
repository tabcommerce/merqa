package catalog

// French (fr) order email phrases: "vous", as the French storefront.
var French = [...]Phrase{
	{ID: "new_order.heading", Text: "Nouvelle commande"},
	// Greeting when the shopper has no first name.
	{ID: "greeting.fallback", Text: "à vous"},
	// Cancelled order email subject.
	{ID: "cancelled_order.subject", Text: "Votre commande n° {number} a été annulée"},
	// Cancelled order email preheader.
	{ID: "cancelled_order.preheader", Text: "Votre commande n° {order_number} a été annulée."},
	// Order number in the header of customer order emails.
	{ID: "order.header_number", Text: "Commande n° {order_number}"},
	// Cancelled order email heading.
	{ID: "cancelled_order.heading", Text: "Votre commande a été annulée"},
	// Cancelled order email fine print.
	{ID: "cancelled_order.fine_print", Text: "Si vous ne vous y attendiez pas, répondez à cet e-mail et nous examinerons la situation."},
	// Cancelled order email button label.
	{ID: "button.visit_our_store", Text: "Visiter notre boutique"},
	// Cancelled order opening paragraph.
	{ID: "cancelled_order.intro", Text: "Bonjour {first_name}, votre commande a été annulée. Si vous avez déjà payé, le remboursement est effectué sur votre moyen de paiement d’origine."},
	// Failed order email subject (expired transfer).
	{ID: "failed_order.subject", Text: "Votre virement pour la commande n° {number} n’est pas arrivé"},
	// Failed order email subject (ordinary payment failure).
	{ID: "failed_order.subject_alternate", Text: "Le paiement de la commande n° {number} n’a pas abouti"},
	// Failed order email preheader (expired transfer).
	{ID: "failed_order.preheader", Text: "Nous n’avons pas reçu à temps votre virement pour la commande n° {order_number}. Vous ne nous devez rien."},
	// Failed order email preheader (ordinary payment failure).
	{ID: "failed_order.preheader_alternate", Text: "Nous n’avons pas pu traiter votre paiement. Vous pouvez réessayer depuis votre commande."},
	// Failed order email heading (expired transfer).
	{ID: "failed_order.heading", Text: "Votre virement n’est pas arrivé"},
	// Failed order email button label.
	{ID: "button.pay_another_way", Text: "Payer autrement"},
	// Failed order email heading (ordinary payment failure).
	{ID: "failed_order.heading_alternate", Text: "Votre paiement n’a pas abouti"},
	// Failed-payment action button and unpaid invoice heading.
	{ID: "button.complete_your_payment", Text: "Finaliser votre paiement"},
	// Failed order opening paragraph (expired transfer).
	{ID: "failed_order.intro", Text: "Bonjour {first_name}, nous n’avons pas reçu votre virement à temps, votre commande n’a donc pas été validée. Vous ne nous devez rien. Si vous la souhaitez toujours, vous pouvez payer autrement tant que les articles sont disponibles."},
	// Failed order opening paragraph (ordinary payment failure).
	{ID: "failed_order.intro_alternate", Text: "Bonjour {first_name}, nous n’avons pas pu traiter le paiement de votre commande, elle n’est donc pas encore validée. Vous pouvez réessayer avec le même moyen de paiement ou un autre."},
	// On hold order email subject (awaiting bank transfer).
	{ID: "on_hold_order.subject", Text: "Finalisez votre virement pour la commande n° {number}"},
	// On hold order email subject (standard hold).
	{ID: "on_hold_order.subject_alternate", Text: "Votre commande n° {number} est en attente"},
	// On hold order email preheader (awaiting bank transfer).
	{ID: "on_hold_order.preheader", Text: "Virez {amount} avec la référence {reference} pour finaliser la commande n° {order_number}."},
	// On hold order email preheader (standard hold).
	{ID: "on_hold_order.preheader_alternate", Text: "Nous commencerons à préparer la commande n° {order_number} dès que votre paiement sera confirmé."},
	// On hold order email heading (awaiting bank transfer).
	{ID: "on_hold_order.heading", Text: "Virez le montant pour finaliser votre commande"},
	// On hold order email heading (standard hold).
	{ID: "on_hold_order.heading_alternate", Text: "Votre commande est en attente"},
	// On hold order email button label.
	{ID: "button.view_your_order", Text: "Voir la commande"},
	// On hold order opening paragraph (awaiting bank transfer).
	{ID: "on_hold_order.intro", Text: "Bonjour {first_name}, nous avons bien reçu votre commande. Virez le montant ci-dessous avec cette référence afin que nous puissions identifier votre paiement. Nous commencerons à préparer votre commande dès réception des fonds."},
	// On hold order opening paragraph (standard hold).
	{ID: "on_hold_order.intro_alternate", Text: "Bonjour {first_name}, nous avons bien reçu votre commande. Nous commencerons à la préparer dès que votre paiement sera confirmé."},
	// Processing order email subject (transfer received).
	{ID: "processing_order.subject", Text: "Paiement reçu pour la commande n° {number}"},
	// Processing order email subject (standard confirmation).
	{ID: "processing_order.subject_alternate", Text: "Commande n° {number} confirmée"},
	// Processing order email preheader.
	{ID: "processing_order.preheader", Text: "Nous préparons la commande n° {order_number} et vous préviendrons dès son expédition."},
	// Processing order email heading (transfer received).
	{ID: "processing_order.heading", Text: "Nous avons bien reçu votre paiement"},
	// Processing order email heading (standard confirmation).
	{ID: "processing_order.heading_alternate", Text: "Merci pour votre achat"},
	// Processing order email link label.
	{ID: "link.visit_our_store", Text: "notre boutique"},
	// Processing order opening paragraph (transfer received).
	{ID: "processing_order.intro", Text: "Bonjour {first_name}, votre virement est bien arrivé. Nous préparons votre commande et vous enverrons un e-mail dès son expédition."},
	// Processing order opening paragraph (standard confirmation).
	{ID: "processing_order.intro_alternate", Text: "Bonjour {first_name}, nous préparons votre commande. Nous vous enverrons un e-mail dès son expédition."},
	// Completed order email subject.
	{ID: "completed_order.subject", Text: "Votre commande n° {number} est terminée"},
	// Completed order email preheader.
	{ID: "completed_order.preheader", Text: "La commande n° {order_number} est terminée. Nous espérons qu’elle vous plaira."},
	// Completed order email heading.
	{ID: "completed_order.heading", Text: "Votre commande est terminée"},
	// Completed order email link label.
	{ID: "link.shop_again", Text: "notre boutique"},
	// Completed order opening paragraph.
	{ID: "completed_order.intro", Text: "Bonjour {first_name}, votre commande est terminée. Merci pour votre achat, nous espérons qu’il vous plaira."},
	// Refunded order email subject (partial refund).
	{ID: "refunded_order.subject", Text: "Remboursement partiel"},
	// Refunded order email subject (full refund).
	{ID: "refunded_order.subject_alternate", Text: "Remboursement"},
	// Refunded order email subject.
	{ID: "refunded_order.subject_suffix", Text: "de la commande n° {number}"},
	// Refunded order email preheader.
	{ID: "refunded_order.preheader", Text: "Nous avons remboursé {refund} pour la commande n° {order_number}."},
	// Refunded order email heading (partial refund).
	{ID: "refunded_order.heading", Text: "Nous avons effectué un remboursement partiel"},
	// Refunded order email heading (full refund).
	{ID: "refunded_order.heading_alternate", Text: "Votre commande a été remboursée"},
	// Refunded order opening paragraph.
	{ID: "refunded_order.intro", Text: "Bonjour {first_name}, nous avons remboursé {emphasized_refund} sur votre moyen de paiement d’origine. Selon votre banque, le montant peut mettre quelques jours ouvrés à apparaître."},
	// Invoice email subject (payment due).
	{ID: "invoice.subject", Text: "Facture de la commande n° {number}"},
	// Invoice email subject (already paid).
	{ID: "invoice.subject_alternate", Text: "Votre reçu pour la commande n° {number}"},
	// Invoice email preheader (payment due).
	{ID: "invoice.preheader", Text: "Votre commande n° {order_number} est prête à être payée."},
	// Invoice email preheader (already paid).
	{ID: "invoice.preheader_alternate", Text: "Votre reçu pour la commande n° {order_number}."},
	// Invoice email button label.
	{ID: "button.pay_now", Text: "Payer maintenant"},
	// Invoice email heading.
	{ID: "invoice.heading", Text: "Votre reçu"},
	// Invoice opening paragraph (payment due).
	{ID: "invoice.intro", Text: "Bonjour {first_name}, voici le détail de votre commande. Payez en ligne en toute sécurité, quand vous le souhaitez."},
	// Invoice opening paragraph (already paid).
	{ID: "invoice.intro_alternate", Text: "Bonjour {first_name}, voici le reçu de votre commande. Merci pour votre achat."},
	// Note email subject.
	{ID: "note.subject", Text: "Du nouveau sur votre commande n° {number}"},
	// Note email preheader.
	{ID: "note.preheader", Text: "Nous avons ajouté une note à la commande n° {order_number}."},
	// Note email heading.
	{ID: "note.heading", Text: "Du nouveau sur votre commande"},
	// Note opening paragraph.
	{ID: "note.intro", Text: "Bonjour {first_name}, nous avons ajouté une note à votre commande :"},
	// Fulfillment created email subject.
	{ID: "fulfillment_created.subject", Text: "Votre commande n° {number} est en route"},
	// Fulfillment created email preheader (partial shipment).
	{ID: "fulfillment_created.preheader", Text: "Certains articles de la commande n° {order_number} ont été expédiés."},
	// Fulfillment created email preheader (whole order shipped).
	{ID: "fulfillment_created.preheader_alternate", Text: "La commande n° {order_number} a été expédiée."},
	// Fulfillment created email heading (partial shipment).
	{ID: "fulfillment_created.heading", Text: "Certains de vos articles sont en route"},
	// Fulfillment created email heading (whole order shipped).
	{ID: "fulfillment_created.heading_alternate", Text: "Votre commande est en route"},
	// Fulfillment created email button label.
	{ID: "button.track_your_package", Text: "Suivre le colis"},
	// Fulfillment created email link label.
	{ID: "link.view_your_order", Text: "voir la commande"},
	// Fulfillment created email summary heading.
	{ID: "summary.items_in_this_shipment", Text: "Articles de cet envoi"},
	// Fulfillment created opening paragraph (partial shipment).
	{ID: "fulfillment_created.intro", Text: "Bonjour {first_name}, une partie de votre commande a été expédiée. Nous vous écrirons à nouveau quand le reste sera en route."},
	// Fulfillment created opening paragraph (whole order shipped).
	{ID: "fulfillment_created.intro_alternate", Text: "Bonjour {first_name}, votre commande a été expédiée. Vous pouvez suivre son acheminement grâce aux informations de suivi ci-dessous."},
	// Fulfillment updated email subject.
	{ID: "fulfillment_updated.subject", Text: "Mise à jour de l’expédition de la commande n° {number}"},
	// Fulfillment updated email preheader.
	{ID: "fulfillment_updated.preheader", Text: "Les informations de suivi de votre envoi ont changé."},
	// Fulfillment updated email heading.
	{ID: "fulfillment_updated.heading", Text: "Votre envoi a été mis à jour"},
	// Fulfillment updated opening paragraph.
	{ID: "fulfillment_updated.intro", Text: "Bonjour {first_name}, les informations de suivi d’un envoi de votre commande ont changé. Voici les dernières informations."},
	// Fulfillment deleted email subject.
	{ID: "fulfillment_deleted.subject", Text: "Un envoi de la commande n° {number} a été annulé"},
	// Fulfillment deleted email preheader.
	{ID: "fulfillment_deleted.preheader", Text: "Un envoi de la commande n° {order_number} a été annulé."},
	// Fulfillment deleted email heading.
	{ID: "fulfillment_deleted.heading", Text: "Un envoi a été annulé"},
	// Fulfillment deleted email fine print.
	{ID: "fulfillment_deleted.fine_print", Text: "Des questions sur ce changement ? Répondez à cet e-mail, nous vous aiderons volontiers."},
	// Fulfillment deleted email summary heading.
	{ID: "summary.items_in_the_cancelled_shipment", Text: "Articles de l’envoi annulé"},
	// Fulfillment deleted opening paragraph.
	{ID: "fulfillment_deleted.intro", Text: "Bonjour {first_name}, un envoi de votre commande a été annulé. Nous vous enverrons de nouvelles informations de suivi lorsque ces articles seront expédiés."},
	// Withdrawal acknowledgement subject and main heading.
	{ID: "withdrawal.subject", Text: "Nous avons bien reçu votre déclaration de rétractation"},
	// Withdrawal email preheader.
	{ID: "withdrawal.preheader", Text: "Nous avons bien reçu votre déclaration de rétractation."},
	// Withdrawal email intro.
	{ID: "withdrawal.intro", Text: "Conservez cet accusé de réception pour vos archives."},
	// Connector before secondary link.
	{ID: "hero.or", Text: "ou"},
	// Customer email reply footer.
	{ID: "footer_customer.reply", Text: "Pour toute question, répondez à cet e-mail, nous vous aiderons volontiers."},
	// Order summary heading or totals label.
	{ID: "order_summary.order_summary", Text: "Récapitulatif de la commande"},
	// Order summary heading or totals label.
	{ID: "order_summary.subtotal", Text: "Sous-total"},
	// Order summary heading or totals label.
	{ID: "order_summary.discount", Text: "Réduction"},
	// Order summary heading or totals label.
	{ID: "order_summary.shipping", Text: "Livraison"},
	// Order summary heading or totals label.
	{ID: "order_summary.taxes", Text: "Taxes"},
	// Order summary label of the tax a tax-inclusive total already holds.
	{ID: "order_summary.taxes_included", Text: "Dont TVA"},
	// Order summary heading or totals label.
	{ID: "order_summary.total", Text: "Total"},
	// Order summary heading or totals label.
	{ID: "order_summary.refunded", Text: "Remboursé"},
	// Order summary heading or totals label.
	{ID: "order_summary.you_saved", Text: "Vous avez économisé {discount}"},
	// Customer details heading or field label.
	{ID: "customer_info.customer_information", Text: "Informations client"},
	// Customer details heading or field label.
	{ID: "customer_info.customer", Text: "Client"},
	// Customer details heading or field label.
	{ID: "customer_info.contact", Text: "Contact"},
	// Customer details heading or field label.
	{ID: "customer_info.note_from_customer", Text: "Note de commande"},
	// Customer details heading or field label.
	{ID: "customer_info.pickup_point", Text: "Point relais"},
	// Customer details heading or field label.
	{ID: "customer_info.shipping_address", Text: "Adresse de livraison"},
	// Customer details heading or field label.
	{ID: "customer_info.billing_address", Text: "Adresse de facturation"},
	// Customer details heading or field label.
	{ID: "customer_info.shipping_method", Text: "Mode de livraison"},
	// Customer details heading or field label.
	{ID: "customer_info.payment_method", Text: "Moyen de paiement"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bank_transfer_details", Text: "Coordonnées pour le virement"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.amount", Text: "Montant"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.reference", Text: "Référence"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_holder", Text: "Titulaire du compte"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.iban", Text: "IBAN"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bic", Text: "BIC"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.how_to_pay", Text: "Comment payer"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_name", Text: "Titulaire du compte"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bank", Text: "Banque"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_number", Text: "Numéro de compte"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.sort_code", Text: "Code guichet"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.tracking", Text: "Suivi du colis"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.carrier", Text: "Transporteur"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.tracking_number", Text: "Numéro de suivi"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.track_package", Text: "Suivre le colis"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.statement", Text: "Je me rétracte du contrat désigné ci-dessous."},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.name", Text: "Nom"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.contract_reference", Text: "Référence du contrat"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.scope", Text: "Étendue"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.whole_contract", Text: "Contrat entier"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.acknowledgement_email", Text: "Adresse e-mail pour l’accusé de réception"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.received_utc", Text: "Date de réception (UTC)"},
	// Customer sign-in code email subject.
	{ID: "customer_code.subject", Text: "{code} est votre code de connexion à {shop_name}"},
	// Customer sign-in code email preheader.
	{ID: "customer_code.preheader", Text: "Votre code de connexion expire dans 10 minutes."},
	// Customer sign-in code email heading.
	{ID: "customer_code.heading", Text: "Votre code de connexion"},
	// Customer sign-in code email introduction.
	{ID: "customer_code.intro", Text: "Saisissez ce code pour vous connecter à {shop}. Il expire dans 10 minutes."},
	// Customer sign-in code email fine print.
	{ID: "customer_code.fine_print", Text: "Ne communiquez ce code à personne. Si vous n’avez pas essayé de vous connecter, vous pouvez ignorer cet e-mail."},
}
