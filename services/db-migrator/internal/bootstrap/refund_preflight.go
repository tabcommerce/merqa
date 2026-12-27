package bootstrap

import _ "embed"

// The migrator selects the source under the migration lock. The offline
// report uses the same fragments, checked by TestRefundAuditSQL.
var (
	//go:embed refund_legacy.sql
	legacyRefunds string
	//go:embed refund_current.sql
	currentRefunds string
	//go:embed refund_frozen.sql
	frozenRefunds string
	//go:embed refund_sources.sql
	refundSources string
	//go:embed refund_checks.sql
	refundChecks string
)

const noFrozenRefunds = ", frozen_invalid AS (SELECT NULL::bigint AS order_id WHERE false)\n"

const noRefundSources = ", source_invalid AS (SELECT NULL::bigint AS order_id WHERE false)\n"

// Migration 86 materializes the per-posting quantities needed by refundSources.
const refundSourceVersion = 86

func refundPreflight(version int) string {
	lines, frozen, sources := legacyRefunds, noFrozenRefunds, noRefundSources
	if version >= 76 {
		lines = currentRefunds
	}
	if version >= 83 {
		frozen = frozenRefunds
	}
	if version >= refundSourceVersion {
		sources = refundSources
	}
	return lines + frozen + sources + refundChecks
}
