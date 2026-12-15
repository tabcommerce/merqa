package email

import (
	"strings"
	"testing"
)

// notifications.md "Plain-text part": the text part is derived from the rendered HTML.
func TestPlainText(t *testing.T) {
	for _, tc := range []struct{ name, html, want string }{
		{"empty", "", ""},
		{"plain text", "Hello  world\n\n", "Hello world\n"},
		{"hidden preheader is not repeated",
			`<body><div style="display:none;max-height:0;overflow:hidden;opacity:0;">We're getting order #1001 ready.</div><p>Thanks</p><span style="DISPLAY: none !important">x</span><p hidden>secret</p><p style="visibility:hidden">invisible</p></body>`,
			"Thanks\n"},
		{"head, style, script and comments are dropped",
			`<html><head><title>T</title><style>p{color:red}</style></head><body><!-- note --><script>alert(1)</script><p>Body</p><noscript>no</noscript></body></html>`,
			"Body\n"},
		{"headings and paragraphs",
			`<h1>Thank you</h1><p>First paragraph.</p><h2>Order summary</h2><p>Second<br>line</p>`,
			"Thank you\n=========\n\nFirst paragraph.\n\nOrder summary\n-------------\n\nSecond\nline\n"},
		{"entities decode", `<p>Fish &amp; chips &times;&nbsp;2 &minus;$1 &lt;b&gt; &#8364;5 &quot;q&quot;</p>`,
			"Fish & chips × 2 −$1 <b> €5 \"q\"\n"},
		{"inline link shows its address", `<p>Read our <a href="https://shop.example/terms">terms</a>.</p>`,
			"Read our terms (https://shop.example/terms).\n"},
		{"link whose label is its address", `<p><a href="https://shop.example/">https://shop.example</a> and <a href="https://shop.example/a">shop.example/a</a></p>`,
			"https://shop.example/ and https://shop.example/a\n"},
		{"mailto shows the address", `<p><a href="mailto:alex@example.test">alex@example.test</a> or <a href="mailto:help@example.test?subject=Hi">write to us</a></p>`,
			"alex@example.test or write to us (help@example.test)\n"},
		{"unsafe and relative targets show only the label",
			`<p><a href="javascript:alert(1)">Click</a> <a href="/orders">Orders</a> <a href="tel:+14155550100">Call</a> <a>Bare</a></p>`,
			"Click Orders Call Bare\n"},
		{"button becomes its own line",
			`<table><tr><td style="background-color:#18181b"><a href="https://shop.example/orders/1001" style="display:inline-block;padding:11px 20px;color:#fff">View your order</a></td><td>or <a href="https://shop.example">visit our store</a></td></tr></table>`,
			"View your order: https://shop.example/orders/1001\nor visit our store (https://shop.example)\n"},
		{"images, pixels and linked images",
			`<p><img src="https://cdn.example/logo.png" alt="Northwind Goods"> <img src="https://cdn.example/x.png" alt=""><img src="https://cdn.example/y.png"><img src="https://t.example/open.gif" width="1" height="1" alt="pixel"><img src="https://t.example/o2.gif" style="width:1px;height:1px" alt="pixel2"></p><p><a href="https://shop.example/sale"><img src="https://cdn.example/b.png" alt="Summer sale"></a></p><p><a href="https://shop.example/new"><img src="https://cdn.example/c.png"></a><a href="https://shop.example/empty"></a></p><p>Visible</p>`,
			"Northwind Goods\n\nSummer sale (https://shop.example/sale)\n\nVisible\n"},
		{"lists nest",
			`<ul><li>One</li><li>Two<ol><li>Alpha</li><li>Beta</li></ol></li></ul><ol start="3"><li>Three</li></ol>`,
			"- One\n- Two\n  1. Alpha\n  2. Beta\n\n3. Three\n"},
		{"alignment groups rows with the same columns",
			`<table><tr><td>Filterpapier</td><td>1</td><td>8,70 €</td></tr><tr><td>Zwischensumme</td><td>38,50 €</td></tr><tr><td>Gesamt</td><td>43,40 €</td></tr></table>`,
			"Filterpapier  1  8,70 €\nZwischensumme  38,50 €\nGesamt         43,40 €\n"},
		{"fact table aligns its columns",
			`<table><tr><td>Subtotal</td><td align="right">$116.00</td></tr><tr><td>Discount</td><td>&minus;$11.60</td></tr><tr><td>Total</td><td><span>USD</span> $121.70</td></tr><tr><td colspan="2">You saved $11.60</td></tr></table>`,
			"Subtotal  $116.00\nDiscount  −$11.60\nTotal     USD $121.70\nYou saved $11.60\n"},
		{"row with a multi-line cell keeps single cells on its first line",
			`<table><tr><td width="60"><img src="x" alt=""></td><td><div>Linen shirt <span>&times;&nbsp;1</span></div><div>Size: M</div></td><td align="right">$68.00</td></tr><tr><td></td><td><div>Canvas tote &times;&nbsp;2</div></td><td>$48.00</td></tr></table>`,
			"Linen shirt × 1  $68.00\nSize: M\n\nCanvas tote × 2  $48.00\n"},
		{"two multi-line cells stack",
			`<table><tr><td><div>Shipping address</div>Alex Chen<br>123 Market Street</td><td><div>Billing address</div>Alex Chen<br>1 Other Road</td></tr></table>`,
			"Shipping address\nAlex Chen\n123 Market Street\n\nBilling address\nAlex Chen\n1 Other Road\n"},
		{"copyable values keep their own unbroken line",
			`<table><tr><td>IBAN</td></tr><tr><td style="word-break:break-all">DE89 3704 0044 0532 0130 00</td></tr><tr><td>Reference</td></tr><tr><td>RF18 5390 0754 7034</td></tr></table><div style="font:600 28px/36px Menlo">482913</div>`,
			"IBAN\nDE89 3704 0044 0532 0130 00\nReference\nRF18 5390 0754 7034\n\n482913\n"},
		{"long lines wrap at 78 without breaking words",
			`<p>` + strings.Repeat("word ", 20) + `https://shop.example/a/very/long/path/that/must/never/be/broken/even/when/it/is/longer/than/the/width</p>`,
			strings.TrimSpace(strings.Repeat("word ", 15)) + "\n" + strings.TrimSpace(strings.Repeat("word ", 5)) + "\nhttps://shop.example/a/very/long/path/that/must/never/be/broken/even/when/it/is/longer/than/the/width\n"},
		{"CJK wraps between characters", `<p>` + strings.Repeat("订单已确认", 10) + `</p>`,
			strings.Repeat("订单已确认", 7) + "订单已确\n认" + strings.Repeat("订单已确认", 2) + "\n"},
		{"Arabic right-to-left text survives", `<p dir="rtl">شكراً لطلبك رقم 1001</p>`, "شكراً لطلبك رقم 1001\n"},
		{"German umlauts survive", `<p>Grüße aus Köln – Größe: M</p>`, "Grüße aus Köln – Größe: M\n"},
		{"pre keeps its lines", "<pre>a  b\n  c</pre>", "a  b\n  c\n"},
		{"blank lines collapse", `<p>a</p><p></p><div><br><br></div><p>b</p>`, "a\n\nb\n"},
		{"markup in text never survives", `<p>a<b>b</b><i>c</i><u>d</u><sup>e</sup></p><hr><p>f</p>`, "abcde\n\n----------\n\nf\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := PlainText(tc.html); got != tc.want {
				t.Errorf("PlainText()\n got: %q\nwant: %q", got, tc.want)
			}
		})
	}
}

// Every derived line stays within 78 columns unless it is a single unbreakable token.
func TestPlainTextWidth(t *testing.T) {
	text := PlainText(`<p>` + strings.Repeat("Grüße 订单 مرحبا ", 40) + `</p>`)
	for _, line := range strings.Split(text, "\n") {
		if displayWidth(line) > 78 {
			t.Fatalf("line too wide (%d): %q", displayWidth(line), line)
		}
	}
}

// Deeply nested markup neither crashes nor loses text.
func TestPlainTextDeepNesting(t *testing.T) {
	html := strings.Repeat("<div><span>", 5000) + "deep" + strings.Repeat("</span></div>", 5000)
	if got := PlainText(html); got != "deep\n" {
		t.Fatalf("got %q", got)
	}
}

// Markup the parser refuses still yields its visible text, without hidden content.
func TestPlainTextTooDeepForTheParser(t *testing.T) {
	html := `<div style="display:none">preheader <b>x</b></div><p>Start</p>` + strings.Repeat("<div>", 600) + "Inside" + strings.Repeat("</div>", 600) + `<style>p{}</style><img src="p.gif" width="1" alt="pixel"><img src="l.png" alt="Logo">`
	if got := PlainText(html); got != "Start\nInside\nLogo\n" {
		t.Fatalf("got %q", got)
	}
}
