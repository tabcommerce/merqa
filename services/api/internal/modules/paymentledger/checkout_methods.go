package paymentledger

func payableProvider(name string) bool { return name == "stripe" || name == "paypal" }

func checkoutPublicKey(mode, supplied string) string { return supplied }
