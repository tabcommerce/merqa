package catalog

// Spanish (es) order email phrases: "tú", as the Spanish checkout and order pages.
var Spanish = [...]Phrase{
	{ID: "new_order.heading", Text: "Nuevo pedido"},
	// Greeting when the shopper has no first name.
	{ID: "greeting.fallback", Text: "Hola"},
	// Cancelled order email subject.
	{ID: "cancelled_order.subject", Text: "Tu pedido #{number} se ha cancelado"},
	// Cancelled order email preheader.
	{ID: "cancelled_order.preheader", Text: "Tu pedido #{order_number} se ha cancelado."},
	// Order number in the header of customer order emails.
	{ID: "order.header_number", Text: "Pedido #{order_number}"},
	// Cancelled order email heading.
	{ID: "cancelled_order.heading", Text: "Tu pedido se ha cancelado"},
	// Cancelled order email fine print.
	{ID: "cancelled_order.fine_print", Text: "Si no lo esperabas, responde a este correo y lo revisaremos."},
	// Cancelled order email button label.
	{ID: "button.visit_our_store", Text: "Visitar nuestra tienda"},
	// Cancelled order opening paragraph.
	{ID: "cancelled_order.intro", Text: "{first_name}, tu pedido se ha cancelado. Si ya lo habías pagado, el reembolso se hará en tu método de pago original."},
	// Failed order email subject (expired transfer).
	{ID: "failed_order.subject", Text: "No hemos recibido tu transferencia para el pedido #{number}"},
	// Failed order email subject (ordinary payment failure).
	{ID: "failed_order.subject_alternate", Text: "El pago del pedido #{number} no se ha completado"},
	// Failed order email preheader (expired transfer).
	{ID: "failed_order.preheader", Text: "No hemos recibido a tiempo tu transferencia para el pedido #{order_number}. No nos debes nada."},
	// Failed order email preheader (ordinary payment failure).
	{ID: "failed_order.preheader_alternate", Text: "No hemos podido procesar tu pago. Puedes volver a intentarlo desde tu pedido."},
	// Failed order email heading (expired transfer).
	{ID: "failed_order.heading", Text: "No hemos recibido tu transferencia"},
	// Failed order email button label.
	{ID: "button.pay_another_way", Text: "Pagar de otra forma"},
	// Failed order email heading (ordinary payment failure).
	{ID: "failed_order.heading_alternate", Text: "Tu pago no se ha completado"},
	// Failed-payment action button and unpaid invoice heading.
	{ID: "button.complete_your_payment", Text: "Completa tu pago"},
	// Failed order opening paragraph (expired transfer).
	{ID: "failed_order.intro", Text: "{first_name}, no hemos recibido tu transferencia a tiempo, así que tu pedido no se ha realizado. No nos debes nada. Si todavía lo quieres, puedes pagar de otra forma mientras los artículos estén disponibles."},
	// Failed order opening paragraph (ordinary payment failure).
	{ID: "failed_order.intro_alternate", Text: "{first_name}, no hemos podido procesar el pago de tu pedido, así que todavía no se ha realizado. Puedes volver a intentarlo con el mismo método de pago o con otro."},
	// On hold order email subject (awaiting bank transfer).
	{ID: "on_hold_order.subject", Text: "Completa la transferencia del pedido #{number}"},
	// On hold order email subject (standard hold).
	{ID: "on_hold_order.subject_alternate", Text: "Tu pedido #{number} está en espera"},
	// On hold order email preheader (awaiting bank transfer).
	{ID: "on_hold_order.preheader", Text: "Transfiere {amount} con la referencia {reference} para completar el pedido #{order_number}."},
	// On hold order email preheader (standard hold).
	{ID: "on_hold_order.preheader_alternate", Text: "Empezaremos a preparar el pedido #{order_number} en cuanto se confirme tu pago."},
	// On hold order email heading (awaiting bank transfer).
	{ID: "on_hold_order.heading", Text: "Transfiere el importe para completar tu pedido"},
	// On hold order email heading (standard hold).
	{ID: "on_hold_order.heading_alternate", Text: "Tu pedido está en espera"},
	// On hold order email button label.
	{ID: "button.view_your_order", Text: "Ver pedido"},
	// On hold order opening paragraph (awaiting bank transfer).
	{ID: "on_hold_order.intro", Text: "{first_name}, hemos recibido tu pedido. Transfiere el importe indicado abajo con esta referencia para que podamos identificar tu pago. Empezaremos a preparar tu pedido cuando llegue el dinero."},
	// On hold order opening paragraph (standard hold).
	{ID: "on_hold_order.intro_alternate", Text: "{first_name}, hemos recibido tu pedido. Empezaremos a prepararlo en cuanto se confirme tu pago."},
	// Processing order email subject (transfer received).
	{ID: "processing_order.subject", Text: "Hemos recibido el pago del pedido #{number}"},
	// Processing order email subject (standard confirmation).
	{ID: "processing_order.subject_alternate", Text: "Pedido #{number} confirmado"},
	// Processing order email preheader.
	{ID: "processing_order.preheader", Text: "Estamos preparando el pedido #{order_number} y te avisaremos cuando se envíe."},
	// Processing order email heading (transfer received).
	{ID: "processing_order.heading", Text: "Hemos recibido tu pago"},
	// Processing order email heading (standard confirmation).
	{ID: "processing_order.heading_alternate", Text: "Gracias por tu compra"},
	// Processing order email link label.
	{ID: "link.visit_our_store", Text: "visitar nuestra tienda"},
	// Processing order opening paragraph (transfer received).
	{ID: "processing_order.intro", Text: "{first_name}, ha llegado tu transferencia. Estamos preparando tu pedido y te avisaremos por correo en cuanto se envíe."},
	// Processing order opening paragraph (standard confirmation).
	{ID: "processing_order.intro_alternate", Text: "{first_name}, estamos preparando tu pedido. Te avisaremos por correo en cuanto se envíe."},
	// Completed order email subject.
	{ID: "completed_order.subject", Text: "Tu pedido #{number} se ha completado"},
	// Completed order email preheader.
	{ID: "completed_order.preheader", Text: "Tu pedido #{order_number} se ha completado. Esperamos que te encante."},
	// Completed order email heading.
	{ID: "completed_order.heading", Text: "Tu pedido se ha completado"},
	// Completed order email link label.
	{ID: "link.shop_again", Text: "volver a comprar"},
	// Completed order opening paragraph.
	{ID: "completed_order.intro", Text: "{first_name}, tu pedido se ha completado. Gracias por comprar con nosotros, esperamos que te encante."},
	// Refunded order email subject (partial refund).
	{ID: "refunded_order.subject", Text: "Reembolso parcial"},
	// Refunded order email subject (full refund).
	{ID: "refunded_order.subject_alternate", Text: "Reembolso"},
	// Refunded order email subject.
	{ID: "refunded_order.subject_suffix", Text: "del pedido #{number}"},
	// Refunded order email preheader.
	{ID: "refunded_order.preheader", Text: "Te hemos reembolsado {refund} del pedido #{order_number}."},
	// Refunded order email heading (partial refund).
	{ID: "refunded_order.heading", Text: "Te hemos hecho un reembolso parcial"},
	// Refunded order email heading (full refund).
	{ID: "refunded_order.heading_alternate", Text: "Tu pedido se ha reembolsado"},
	// Refunded order opening paragraph.
	{ID: "refunded_order.intro", Text: "{first_name}, te hemos reembolsado {emphasized_refund} en tu método de pago original. Según tu banco, puede tardar unos días hábiles en aparecer."},
	// Invoice email subject (payment due).
	{ID: "invoice.subject", Text: "Factura del pedido #{number}"},
	// Invoice email subject (already paid).
	{ID: "invoice.subject_alternate", Text: "Tu recibo del pedido #{number}"},
	// Invoice email preheader (payment due).
	{ID: "invoice.preheader", Text: "Tu pedido #{order_number} está listo para pagar."},
	// Invoice email preheader (already paid).
	{ID: "invoice.preheader_alternate", Text: "Tu recibo del pedido #{order_number}."},
	// Invoice email button label.
	{ID: "button.pay_now", Text: "Pagar ahora"},
	// Invoice email heading.
	{ID: "invoice.heading", Text: "Tu recibo"},
	// Invoice opening paragraph (payment due).
	{ID: "invoice.intro", Text: "{first_name}, aquí tienes los detalles de tu pedido. Paga online de forma segura cuando quieras."},
	// Invoice opening paragraph (already paid).
	{ID: "invoice.intro_alternate", Text: "{first_name}, aquí tienes el recibo de tu pedido. Gracias por comprar con nosotros."},
	// Note email subject.
	{ID: "note.subject", Text: "Novedades sobre tu pedido #{number}"},
	// Note email preheader.
	{ID: "note.preheader", Text: "Hemos añadido una nota al pedido #{order_number}."},
	// Note email heading.
	{ID: "note.heading", Text: "Novedades sobre tu pedido"},
	// Note opening paragraph.
	{ID: "note.intro", Text: "{first_name}, hemos añadido una nota a tu pedido:"},
	// Fulfillment created email subject.
	{ID: "fulfillment_created.subject", Text: "Tu pedido #{number} está en camino"},
	// Fulfillment created email preheader (partial shipment).
	{ID: "fulfillment_created.preheader", Text: "Hemos enviado algunos artículos del pedido #{order_number}."},
	// Fulfillment created email preheader (whole order shipped).
	{ID: "fulfillment_created.preheader_alternate", Text: "Hemos enviado el pedido #{order_number}."},
	// Fulfillment created email heading (partial shipment).
	{ID: "fulfillment_created.heading", Text: "Algunos de tus artículos están en camino"},
	// Fulfillment created email heading (whole order shipped).
	{ID: "fulfillment_created.heading_alternate", Text: "Tu pedido está en camino"},
	// Fulfillment created email button label.
	{ID: "button.track_your_package", Text: "Seguir el paquete"},
	// Fulfillment created email link label.
	{ID: "link.view_your_order", Text: "ver tu pedido"},
	// Fulfillment created email summary heading.
	{ID: "summary.items_in_this_shipment", Text: "Artículos de este envío"},
	// Fulfillment created opening paragraph (partial shipment).
	{ID: "fulfillment_created.intro", Text: "{first_name}, hemos enviado una parte de tu pedido. Te escribiremos de nuevo cuando el resto esté en camino."},
	// Fulfillment created opening paragraph (whole order shipped).
	{ID: "fulfillment_created.intro_alternate", Text: "{first_name}, hemos enviado tu pedido. Puedes seguir su recorrido con los datos de seguimiento de abajo."},
	// Fulfillment updated email subject.
	{ID: "fulfillment_updated.subject", Text: "Novedades del envío del pedido #{number}"},
	// Fulfillment updated email preheader.
	{ID: "fulfillment_updated.preheader", Text: "Los datos de seguimiento de tu envío han cambiado."},
	// Fulfillment updated email heading.
	{ID: "fulfillment_updated.heading", Text: "Tu envío se ha actualizado"},
	// Fulfillment updated opening paragraph.
	{ID: "fulfillment_updated.intro", Text: "{first_name}, los datos de seguimiento de un envío de tu pedido han cambiado. Esta es la información más reciente."},
	// Fulfillment deleted email subject.
	{ID: "fulfillment_deleted.subject", Text: "Se ha cancelado un envío del pedido #{number}"},
	// Fulfillment deleted email preheader.
	{ID: "fulfillment_deleted.preheader", Text: "Se ha cancelado un envío del pedido #{order_number}."},
	// Fulfillment deleted email heading.
	{ID: "fulfillment_deleted.heading", Text: "Se ha cancelado un envío"},
	// Fulfillment deleted email fine print.
	{ID: "fulfillment_deleted.fine_print", Text: "¿Tienes preguntas sobre este cambio? Responde a este correo y te ayudaremos."},
	// Fulfillment deleted email summary heading.
	{ID: "summary.items_in_the_cancelled_shipment", Text: "Artículos del envío cancelado"},
	// Fulfillment deleted opening paragraph.
	{ID: "fulfillment_deleted.intro", Text: "{first_name}, se ha cancelado un envío de tu pedido. Te enviaremos nuevos datos de seguimiento cuando estos artículos salgan."},
	// Withdrawal acknowledgement subject and main heading.
	{ID: "withdrawal.subject", Text: "Hemos recibido tu declaración de desistimiento"},
	// Withdrawal email preheader.
	{ID: "withdrawal.preheader", Text: "Hemos recibido tu declaración de desistimiento."},
	// Withdrawal email intro.
	{ID: "withdrawal.intro", Text: "Guarda este acuse de recibo para tus archivos."},
	// Connector before secondary link.
	{ID: "hero.or", Text: "o"},
	// Customer email reply footer.
	{ID: "footer_customer.reply", Text: "Si tienes alguna pregunta, responde a este correo y te ayudaremos encantados."},
	// Order summary heading or totals label.
	{ID: "order_summary.order_summary", Text: "Resumen del pedido"},
	// Order summary heading or totals label.
	{ID: "order_summary.subtotal", Text: "Subtotal"},
	// Order summary heading or totals label.
	{ID: "order_summary.discount", Text: "Descuento"},
	// Order summary heading or totals label.
	{ID: "order_summary.shipping", Text: "Envío"},
	// Order summary heading or totals label.
	{ID: "order_summary.taxes", Text: "Impuestos"},
	// Order summary label of the tax a tax-inclusive total already holds.
	{ID: "order_summary.taxes_included", Text: "IVA incluido"},
	// Order summary heading or totals label.
	{ID: "order_summary.total", Text: "Total"},
	// Order summary heading or totals label.
	{ID: "order_summary.refunded", Text: "Reembolsado"},
	// Order summary heading or totals label.
	{ID: "order_summary.you_saved", Text: "Has ahorrado {discount}"},
	// Customer details heading or field label.
	{ID: "customer_info.customer_information", Text: "Información del cliente"},
	// Customer details heading or field label.
	{ID: "customer_info.customer", Text: "Cliente"},
	// Customer details heading or field label.
	{ID: "customer_info.contact", Text: "Contacto"},
	// Customer details heading or field label.
	{ID: "customer_info.note_from_customer", Text: "Nota del pedido"},
	// Customer details heading or field label.
	{ID: "customer_info.pickup_point", Text: "Punto de recogida"},
	// Customer details heading or field label.
	{ID: "customer_info.shipping_address", Text: "Dirección de envío"},
	// Customer details heading or field label.
	{ID: "customer_info.billing_address", Text: "Dirección de facturación"},
	// Customer details heading or field label.
	{ID: "customer_info.shipping_method", Text: "Método de envío"},
	// Customer details heading or field label.
	{ID: "customer_info.payment_method", Text: "Método de pago"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bank_transfer_details", Text: "Datos para la transferencia"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.amount", Text: "Importe"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.reference", Text: "Referencia"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_holder", Text: "Titular de la cuenta"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.iban", Text: "IBAN"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bic", Text: "BIC"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.how_to_pay", Text: "Cómo pagar"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_name", Text: "Titular de la cuenta"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bank", Text: "Banco"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_number", Text: "Número de cuenta"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.sort_code", Text: "Código de sucursal"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.tracking", Text: "Seguimiento"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.carrier", Text: "Transportista"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.tracking_number", Text: "Número de seguimiento"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.track_package", Text: "Seguir paquete"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.statement", Text: "Desisto del contrato identificado a continuación."},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.name", Text: "Nombre"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.contract_reference", Text: "Referencia del contrato"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.scope", Text: "Alcance"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.whole_contract", Text: "Contrato completo"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.acknowledgement_email", Text: "Correo electrónico para el acuse de recibo"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.received_utc", Text: "Fecha de recepción (UTC)"},
	// Customer sign-in code email subject.
	{ID: "customer_code.subject", Text: "{code} es tu código para iniciar sesión en {shop_name}"},
	// Customer sign-in code email preheader.
	{ID: "customer_code.preheader", Text: "Tu código de inicio de sesión caduca en 10 minutos."},
	// Customer sign-in code email heading.
	{ID: "customer_code.heading", Text: "Tu código de inicio de sesión"},
	// Customer sign-in code email introduction.
	{ID: "customer_code.intro", Text: "Introduce este código para iniciar sesión en {shop}. Caduca en 10 minutos."},
	// Customer sign-in code email fine print.
	{ID: "customer_code.fine_print", Text: "No compartas este código con nadie. Si no has intentado iniciar sesión, puedes ignorar este correo."},
}
