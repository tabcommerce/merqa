package platformhttp

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestThrottleEnvelopeKeepsRetryInterval(t *testing.T) {
	for _, e := range []*HumaErrorEnvelope{NewHumaError(429, "busy", "Wait").(*HumaErrorEnvelope), newHumaErrorEnvelope(429, "Wait").(*HumaErrorEnvelope)} {
		if len(e.ErrorBody.Details) == 0 || e.ErrorBody.Details[0].Details["retry_after"] != 60 {
			t.Errorf("missing retry interval: %+v", e.ErrorBody)
		}
	}
	w := httptest.NewRecorder()
	w.Header().Set("Retry-After", "7")
	WriteError(w, 429, "busy", "Wait")
	var e ErrorEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	if len(e.Error.Details) == 0 || e.Error.Details[0].Details["retry_after"] != float64(7) {
		t.Error(e)
	}
}
