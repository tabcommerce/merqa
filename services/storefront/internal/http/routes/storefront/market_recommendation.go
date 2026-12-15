package storefront

import (
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	policy "tabcommerce.io/domain/storefront"
)

//go:embed market-recommendation.js
var marketRecommendationScript []byte

func (h *Handler) marketRecommendationJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Write(marketRecommendationScript)
}
func (h *Handler) marketRecommendation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if _, preview := h.previewToken(r); preview {
		http.NotFound(w, r)
		return
	}
	site, err := h.deps.Sites.Host(r.Context(), requestHost(r))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var in struct {
		Path string `json:"path"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || len(in.Path) > 1024 || !strings.HasPrefix(in.Path, "/") || strings.ContainsAny(in.Path, "?#\\\r\n") {
		http.Error(w, "Invalid path", 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	dir, err := h.deps.Sites.MarketDirectory(r.Context(), site.StoreID)
	if err != nil || dir == nil {
		http.Error(w, "Market settings unavailable", 503)
		return
	}
	sel, _, _ := policy.Resolve(dir, in.Path)
	if !policy.ReadConsent(r, site.StoreID.String(), sel.ConsentRequired(), h.deps.Secure, time.Now()).Analytics {
		json.NewEncoder(w).Encode(map[string]any{"data": nil})
		return
	}
	country := ""
	if h.deps.EdgeCountry {
		country = r.Header.Get("X-Merqa-Edge-Country")
	}
	suggestion, err := h.deps.Pages.RecommendMarket(r.Context(), site.StoreID, country, in.Path)
	if err != nil {
		http.Error(w, "Market recommendation unavailable", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"data": suggestion})
}
