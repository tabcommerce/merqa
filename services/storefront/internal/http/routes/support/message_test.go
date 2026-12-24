package support

import (
	"net/http/httptest"
	"strconv"
	"testing"

	model "tabcommerce.io/domain/support"
)

func TestVisitorUploadBudget(t *testing.T) {
	w := httptest.NewRecorder()
	fail(w, model.ErrDailyQuota)
	n, err := strconv.Atoi(w.Header().Get("Retry-After"))
	if w.Code != 429 || err != nil || n < 1 || n > 86400 {
		t.Fatalf("quota response: %d, retry after %d seconds (%v)", w.Code, n, err)
	}
}
