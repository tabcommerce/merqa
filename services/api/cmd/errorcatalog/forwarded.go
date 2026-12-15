package main

import (
	"go/ast"
	"strings"

	"tabcommerce.io/domain/interception"
)

// Dynamic Huma calls must have a known producer. A new call with an
// unrecognized status/code expression fails generation rather than disappearing.
func dynamicHuma(path string, call *ast.CallExpr, add func(int, string)) bool {
	status, code := call.Args[0], call.Args[1]
	switch literal(code) {
	case "authorization_unavailable":
		add(503, "authorization_unavailable")
	case "stripe_method_choice":
		add(409, "stripe_method_choice")
		add(422, "stripe_method_choice")
	case "out_of_stock":
		add(400, "out_of_stock")
		add(409, "out_of_stock")
	default:
		if joined, ok := code.(*ast.BinaryExpr); ok {
			switch literal(joined.X) {
			case "scan_origin_":
				for _, s := range []string{interception.BasicAuth, interception.Cloudflare, interception.Sucuri, interception.AWSWAF, interception.Wordfence, interception.HostSecurity, interception.Maintenance, interception.Unidentified} {
					add(statusOf(status), "scan_origin_"+s)
				}
			case "feeds_":
				// The English message is selected from the same closed map.
				ast.Inspect(call.Args[2], func(n ast.Node) bool {
					if kv, ok := n.(*ast.KeyValueExpr); ok {
						add(statusOf(status), "feeds_"+literal(kv.Key))
					}
					return true
				})
			default:
				return false
			}
			return true
		}
		// These forwarding sites are covered by the source declarations
		// (typed errors, status/code tables, or the Bridge producers below).
		if name(code) == "code" {
			// map entries m.status/m.code, or a local status,code assignment.
			if _, ok := code.(*ast.SelectorExpr); ok {
				return name(status) == "status"
			}
			return strings.HasSuffix(path, "/customerevents/handler.go") || strings.HasSuffix(path, "/account/handler.go") || strings.HasSuffix(path, "/publicapi/appdata.go")
		}
		if sel, ok := code.(*ast.SelectorExpr); ok && sel.Sel.Name == "Code" {
			switch name(sel.X) {
			case "store", "rows", "refusal", "extRefusal", "upstream", "native", "we", "e":
				return true
			}
		}
		return false
	}
	return true
}
