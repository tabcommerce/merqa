package bootstrap

import (
	"net/http"
	"testing"

	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/rendertest"
)

// Direct router tests bypass the production server's BaseContext.
func withTestWorker(t *testing.T, handler http.Handler) http.Handler {
	t.Helper()
	pool := rendertest.New(t)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(client.WithExecutor(r.Context(), pool.Run)))
	})
}
