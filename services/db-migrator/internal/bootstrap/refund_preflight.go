package bootstrap

import _ "embed"

// The migrator selects the source under the migration lock. The offline
// report uses the same fragments, checked by TestRefundAuditSQL.
var (
	//go:embed refund_legacy.sql
	legacyRefunds string
	//go:embed refund_current.sql
	currentRefunds string
	//go:embed refund_checks.sql
	refundChecks string
)

func refundPreflight(version int) string {
	if version < 76 {
		return legacyRefunds + refundChecks
	}
	return currentRefunds + refundChecks
}
