package svc

import "testing"

func TestAccountMailConfiguration(t *testing.T) {
	valid := Config{Environment: "production", ResendKey: "re_test", ResendFrom: "Merqa <accounts@example.test>"}
	if e := validateAccountMail(valid); e != nil {
		t.Fatal(e)
	}
	if e := validateAccountMail(Config{}); e != nil {
		t.Fatal("mail is optional", e)
	}
	c := valid
	c.ResendFrom = "accounts@example.test\r\nBcc:other@example.test"
	if validateAccountMail(c) == nil {
		t.Fatal("header injection")
	}
	c = valid
	c.ResendKey = ""
	if validateAccountMail(c) == nil {
		t.Fatal("partial config")
	}
	c = valid
	c.ResendKey = "sk_not_resend"
	if validateAccountMail(c) == nil {
		t.Fatal("wrong key kind")
	}
}
