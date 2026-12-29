// Package catalog holds the phrases used to assemble the built-in customer order emails.
package catalog

// English is the reference for phrase IDs, placeholders and catalog length.
var English = [...]Phrase{
	{ID: "new_order.heading", Text: "New order"},
	// Greeting when the shopper has no first name.
	{ID: "greeting.fallback", Text: "there"},
	// Cancelled order email subject.
	{ID: "cancelled_order.subject", Text: "Order #{number} has been cancelled"},
	// Cancelled order email preheader.
	{ID: "cancelled_order.preheader", Text: "Order #{order_number} has been cancelled."},
	// Order number in the header of customer order emails.
	{ID: "order.header_number", Text: "Order #{order_number}"},
	// Cancelled order email heading.
	{ID: "cancelled_order.heading", Text: "Your order has been cancelled"},
	// Cancelled order email fine print.
	{ID: "cancelled_order.fine_print", Text: "If you didn't expect this, reply to this email and we'll look into it."},
	// Cancelled order email button label.
	{ID: "button.visit_our_store", Text: "Visit our store"},
	// Cancelled order opening paragraph.
	{ID: "cancelled_order.intro", Text: "Hi {first_name}, your order has been cancelled. If you\n  already paid, the refund goes back to your original payment method."},
	// Failed order email subject (expired transfer).
	{ID: "failed_order.subject", Text: "Your bank transfer for order #{number} didn't arrive"},
	// Failed order email subject (ordinary payment failure).
	{ID: "failed_order.subject_alternate", Text: "Payment for order #{number} didn't go through"},
	// Failed order email preheader (expired transfer).
	{ID: "failed_order.preheader", Text: "We didn't receive your bank transfer for order #{order_number} in time. You don't owe anything."},
	// Failed order email preheader (ordinary payment failure).
	{ID: "failed_order.preheader_alternate", Text: "We couldn't process your payment. You can try again from your order."},
	// Failed order email heading (expired transfer).
	{ID: "failed_order.heading", Text: "Your bank transfer didn't arrive"},
	// Failed order email button label.
	{ID: "button.pay_another_way", Text: "Pay another way"},
	// Failed order email heading (ordinary payment failure).
	{ID: "failed_order.heading_alternate", Text: "Your payment didn't go through"},
	// Failed-payment action button and unpaid invoice heading.
	{ID: "button.complete_your_payment", Text: "Complete your payment"},
	// Failed order opening paragraph (expired transfer).
	{ID: "failed_order.intro", Text: "Hi {first_name}, we didn't receive your bank transfer in time, so your\n    order hasn't been placed. You don't owe anything. If you still want it, you can pay another way while the items\n    are available."},
	// Failed order opening paragraph (ordinary payment failure).
	{ID: "failed_order.intro_alternate", Text: "Hi {first_name}, we couldn't process the payment for\n    your order, so it hasn't been placed yet. You can try again with the same or a different payment\n    method."},
	// On hold order email subject (awaiting bank transfer).
	{ID: "on_hold_order.subject", Text: "Complete your bank transfer for order #{number}"},
	// On hold order email subject (standard hold).
	{ID: "on_hold_order.subject_alternate", Text: "Order #{number} is on hold"},
	// On hold order email preheader (awaiting bank transfer).
	{ID: "on_hold_order.preheader", Text: "Transfer {amount} with reference {reference} to complete order #{order_number}."},
	// On hold order email preheader (standard hold).
	{ID: "on_hold_order.preheader_alternate", Text: "We'll start preparing order #{order_number} as soon as your payment is confirmed."},
	// On hold order email heading (awaiting bank transfer).
	{ID: "on_hold_order.heading", Text: "Transfer the amount to complete your order"},
	// On hold order email heading (standard hold).
	{ID: "on_hold_order.heading_alternate", Text: "Your order is on hold"},
	// On hold order email button label.
	{ID: "button.view_your_order", Text: "View your order"},
	// On hold order opening paragraph (awaiting bank transfer).
	{ID: "on_hold_order.intro", Text: "Hi {first_name}, we've received your order. Transfer the amount below\n    with this reference so we can match your payment. We'll start preparing your order once the money arrives."},
	// On hold order opening paragraph (standard hold).
	{ID: "on_hold_order.intro_alternate", Text: "Hi {first_name}, we've received your order. We'll start\n    preparing it as soon as your payment is confirmed."},
	// Processing order email subject (transfer received).
	{ID: "processing_order.subject", Text: "Payment received for order #{number}"},
	// Processing order email subject (standard confirmation).
	{ID: "processing_order.subject_alternate", Text: "Order #{number} confirmed"},
	// Processing order email preheader.
	{ID: "processing_order.preheader", Text: "We're getting order #{order_number} ready and will let you know when it ships."},
	// Processing order email heading (transfer received).
	{ID: "processing_order.heading", Text: "We've received your payment"},
	// Processing order email heading (standard confirmation).
	{ID: "processing_order.heading_alternate", Text: "Thank you for your purchase"},
	// Processing order email link label.
	{ID: "link.visit_our_store", Text: "visit our store"},
	// Processing order opening paragraph (transfer received).
	{ID: "processing_order.intro", Text: "Hi {first_name}, your bank transfer arrived. We're getting your\n    order ready and will email you as soon as it ships."},
	// Processing order opening paragraph (standard confirmation).
	{ID: "processing_order.intro_alternate", Text: "Hi {first_name}, we're getting your order ready. We'll\n    email you as soon as it ships."},
	// Completed order email subject.
	{ID: "completed_order.subject", Text: "Order #{number} is complete"},
	// Completed order email preheader.
	{ID: "completed_order.preheader", Text: "Order #{order_number} is complete. We hope you love it."},
	// Completed order email heading.
	{ID: "completed_order.heading", Text: "Your order is complete"},
	// Completed order email link label.
	{ID: "link.shop_again", Text: "shop again"},
	// Completed order opening paragraph.
	{ID: "completed_order.intro", Text: "Hi {first_name}, your order is complete. Thank you for\n  shopping with us, we hope you love it."},
	// Refunded order email subject (partial refund).
	{ID: "refunded_order.subject", Text: "Partial refund"},
	// Refunded order email subject (full refund).
	{ID: "refunded_order.subject_alternate", Text: "Refund"},
	// Refunded order email subject.
	{ID: "refunded_order.subject_suffix", Text: "for order #{number}"},
	// Refunded order email preheader.
	{ID: "refunded_order.preheader", Text: "We've refunded {refund} for order #{order_number}."},
	// Refunded order email heading (partial refund).
	{ID: "refunded_order.heading", Text: "We've issued a partial refund"},
	// Refunded order email heading (full refund).
	{ID: "refunded_order.heading_alternate", Text: "Your order has been refunded"},
	// Refunded order opening paragraph.
	{ID: "refunded_order.intro", Text: "Hi {first_name}, we've refunded\n  {emphasized_refund}\n  to your original payment method. Depending on your bank, it can take a few business days to\n  appear."},
	// Invoice email subject (payment due).
	{ID: "invoice.subject", Text: "Invoice for order #{number}"},
	// Invoice email subject (already paid).
	{ID: "invoice.subject_alternate", Text: "Your receipt for order #{number}"},
	// Invoice email preheader (payment due).
	{ID: "invoice.preheader", Text: "Your order #{order_number} is ready to pay."},
	// Invoice email preheader (already paid).
	{ID: "invoice.preheader_alternate", Text: "Your receipt for order #{order_number}."},
	// Invoice email button label.
	{ID: "button.pay_now", Text: "Pay now"},
	// Invoice email heading.
	{ID: "invoice.heading", Text: "Your receipt"},
	// Invoice opening paragraph (payment due).
	{ID: "invoice.intro", Text: "Hi {first_name}, here are the details of your order.\n    Pay securely online whenever you're ready."},
	// Invoice opening paragraph (already paid).
	{ID: "invoice.intro_alternate", Text: "Hi {first_name}, here's the receipt for your order.\n    Thank you for shopping with us."},
	// Note email subject.
	{ID: "note.subject", Text: "An update about your order #{number}"},
	// Note email preheader.
	{ID: "note.preheader", Text: "We added a note to order #{order_number}."},
	// Note email heading.
	{ID: "note.heading", Text: "An update about your order"},
	// Note opening paragraph.
	{ID: "note.intro", Text: "Hi {first_name}, we added a note to your order:"},
	// Fulfillment created email subject.
	{ID: "fulfillment_created.subject", Text: "Order #{number} is on its way"},
	// Fulfillment created email preheader (partial shipment).
	{ID: "fulfillment_created.preheader", Text: "Some items from order #{order_number} have shipped."},
	// Fulfillment created email preheader (whole order shipped).
	{ID: "fulfillment_created.preheader_alternate", Text: "Order #{order_number} has shipped."},
	// Fulfillment created email heading (partial shipment).
	{ID: "fulfillment_created.heading", Text: "Some of your items are on the way"},
	// Fulfillment created email heading (whole order shipped).
	{ID: "fulfillment_created.heading_alternate", Text: "Your order is on its way"},
	// Fulfillment created email button label.
	{ID: "button.track_your_package", Text: "Track your package"},
	// Fulfillment created email link label.
	{ID: "link.view_your_order", Text: "view your order"},
	// Fulfillment created email summary heading.
	{ID: "summary.items_in_this_shipment", Text: "Items in this shipment"},
	// Fulfillment created opening paragraph (partial shipment).
	{ID: "fulfillment_created.intro", Text: "Hi {first_name}, part of your order has shipped. We'll\n    email you again when the rest is on its way."},
	// Fulfillment created opening paragraph (whole order shipped).
	{ID: "fulfillment_created.intro_alternate", Text: "Hi {first_name}, your order has shipped. You can follow\n    its journey with the tracking details below."},
	// Fulfillment updated email subject.
	{ID: "fulfillment_updated.subject", Text: "Shipping update for order #{number}"},
	// Fulfillment updated email preheader.
	{ID: "fulfillment_updated.preheader", Text: "The tracking details for your shipment have changed."},
	// Fulfillment updated email heading.
	{ID: "fulfillment_updated.heading", Text: "Your shipment has been updated"},
	// Fulfillment updated opening paragraph.
	{ID: "fulfillment_updated.intro", Text: "Hi {first_name}, the tracking details for a shipment\n  from your order have changed. Here's the latest."},
	// Fulfillment deleted email subject.
	{ID: "fulfillment_deleted.subject", Text: "A shipment for order #{number} was cancelled"},
	// Fulfillment deleted email preheader.
	{ID: "fulfillment_deleted.preheader", Text: "A shipment from order #{order_number} was cancelled."},
	// Fulfillment deleted email heading.
	{ID: "fulfillment_deleted.heading", Text: "A shipment was cancelled"},
	// Fulfillment deleted email fine print.
	{ID: "fulfillment_deleted.fine_print", Text: "Questions about this change? Reply to this email and we'll help."},
	// Fulfillment deleted email summary heading.
	{ID: "summary.items_in_the_cancelled_shipment", Text: "Items in the cancelled shipment"},
	// Fulfillment deleted opening paragraph.
	{ID: "fulfillment_deleted.intro", Text: "Hi {first_name}, a shipment from your order was\n  cancelled. We'll send new tracking details when these items ship."},
	// Withdrawal acknowledgement subject and main heading.
	{ID: "withdrawal.subject", Text: "We received your withdrawal statement"},
	// Withdrawal email preheader.
	{ID: "withdrawal.preheader", Text: "We received your withdrawal statement."},
	// Withdrawal email intro.
	{ID: "withdrawal.intro", Text: "Keep this acknowledgement for your records."},
	// Connector before secondary link.
	{ID: "hero.or", Text: "or"},
	// Customer email reply footer.
	{ID: "footer_customer.reply", Text: "If you have any questions, reply to this email and we'll be happy to help."},
	// Order summary heading or totals label.
	{ID: "order_summary.order_summary", Text: "Order summary"},
	// Order summary heading or totals label.
	{ID: "order_summary.subtotal", Text: "Subtotal"},
	// Order summary heading or totals label.
	{ID: "order_summary.discount", Text: "Discount"},
	// Order summary heading or totals label.
	{ID: "order_summary.shipping", Text: "Shipping"},
	// Order summary heading or totals label.
	{ID: "order_summary.taxes", Text: "Taxes"},
	// Order summary label of the tax a tax-inclusive total already holds.
	{ID: "order_summary.taxes_included", Text: "Taxes (included)"},
	// Order summary heading or totals label.
	{ID: "order_summary.total", Text: "Total"},
	// Order summary heading or totals label.
	{ID: "order_summary.refunded", Text: "Refunded"},
	// Order summary heading or totals label.
	{ID: "order_summary.you_saved", Text: "You saved {discount}"},
	// Customer details heading or field label.
	{ID: "customer_info.customer_information", Text: "Customer information"},
	// Customer details heading or field label.
	{ID: "customer_info.customer", Text: "Customer"},
	// Customer details heading or field label.
	{ID: "customer_info.contact", Text: "Contact"},
	// Customer details heading or field label.
	{ID: "customer_info.note_from_customer", Text: "Note from customer"},
	// Customer details heading or field label.
	{ID: "customer_info.pickup_point", Text: "Pickup point"},
	// Customer details heading or field label.
	{ID: "customer_info.shipping_address", Text: "Shipping address"},
	// Customer details heading or field label.
	{ID: "customer_info.billing_address", Text: "Billing address"},
	// Customer details heading or field label.
	{ID: "customer_info.shipping_method", Text: "Shipping method"},
	// Customer details heading or field label.
	{ID: "customer_info.payment_method", Text: "Payment method"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bank_transfer_details", Text: "Bank transfer details"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.amount", Text: "Amount"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.reference", Text: "Reference"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_holder", Text: "Account holder"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.iban", Text: "IBAN"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bic", Text: "BIC"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.how_to_pay", Text: "How to pay"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_name", Text: "Account name"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.bank", Text: "Bank"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.account_number", Text: "Account number"},
	// Payment instructions heading or bank field label.
	{ID: "payment_details.sort_code", Text: "Sort code"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.tracking", Text: "Tracking"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.carrier", Text: "Carrier"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.tracking_number", Text: "Tracking number"},
	// Shipment tracking heading, field or link.
	{ID: "shipment.track_package", Text: "Track package"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.statement", Text: "I withdraw from the contract identified below."},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.name", Text: "Name"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.contract_reference", Text: "Contract reference"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.scope", Text: "Scope"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.whole_contract", Text: "Whole contract"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.acknowledgement_email", Text: "Acknowledgement email"},
	// Withdrawal acknowledgement statement or field label.
	{ID: "withdrawal.received_utc", Text: "Received (UTC)"},
	// Customer sign-in code email subject.
	{ID: "customer_code.subject", Text: "{code} is your {shop_name} sign-in code"},
	// Customer sign-in code email preheader.
	{ID: "customer_code.preheader", Text: "Your sign-in code expires in 10 minutes."},
	// Customer sign-in code email heading.
	{ID: "customer_code.heading", Text: "Your sign-in code"},
	// Customer sign-in code email introduction.
	{ID: "customer_code.intro", Text: "Enter this code to sign in to {shop}. It expires in 10 minutes."},
	// Customer sign-in code email fine print.
	{ID: "customer_code.fine_print", Text: "Never share this code with anyone. If you didn't try to sign in, you can ignore this email."},
}
