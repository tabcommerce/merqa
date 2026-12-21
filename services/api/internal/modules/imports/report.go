package imports

type SkippedRecord struct {
	Reason string `json:"reason" enum:"unsupported_menu,unsupported_product,unsupported_review,protected_content,missing_email,slug_exists,email_exists,parent_skipped,too_many_options,too_many_option_values,missing_option_values,variant_any_unexpanded,too_many_variants,variant_fully_covered"`
	Detail string `json:"detail"`
}
type ReconciliationReport struct {
	Skipped map[string]SkippedRecord `json:"skipped,omitempty"`
	Counts  map[string]int64         `json:"counts"`
	Amounts map[string]string        `json:"amounts_by_currency"`
	URLs    int64                    `json:"public_urls"`
	Covered int64                    `json:"covered_urls"`
}

func (r *ReconciliationReport) skip(resource, id, reason, detail string) {
	if r.Skipped == nil {
		r.Skipped = make(map[string]SkippedRecord)
	}
	r.Skipped[resource+"/"+id] = SkippedRecord{Reason: reason, Detail: detail}
	r.Counts[resource+"_skipped"]++
}
