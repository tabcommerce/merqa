package storefront

import (
	"net/http"

	shared "tabcommerce.io/domain/storefront"
	"tabcommerce.io/storefront/internal/modules/pages"
)

// sections answers the Section Rendering API (packages/contracts/
// section-rendering.md): ?section_id= with one section's HTML, ?sections=
// with a JSON object keyed by id (null for an unknown id). The page's guards,
// redirects and cache rules apply; fragments are never indexed. A preview
// (editor preview host) keeps its no-store headers and redirects with 302,
// as previewPage does.
func (h *Handler) sections(w http.ResponseWriter, r *http.Request, req pages.Request, version string, preview bool, request shared.SectionRequest, parseErr error) {
	if parseErr != nil {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "Invalid section request.", http.StatusBadRequest)
		return
	}
	if !preview {
		req.ThemeKey = version
	}
	result, err := h.deps.Pages.Sections(r.Context(), req, request.IDs)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if result.Redirect != "" {
		if preview {
			http.Redirect(w, r, result.Redirect, http.StatusFound)
			return
		}
		if result.Dynamic {
			pageHeaders(w.Header(), result)
		}
		http.Redirect(w, r, result.Redirect, result.Status)
		return
	}
	if result.Status == http.StatusMethodNotAllowed {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed.", http.StatusMethodNotAllowed)
		return
	}
	header := w.Header()
	var body []byte
	if result.Status == http.StatusOK {
		if preview {
			for id, part := range result.Sections {
				result.Sections[id] = previewMarkup(r, part)
			}
		}
		if request.JSON {
			body = shared.SectionsJSON(request.IDs, result.Sections)
		} else if part, ok := result.Sections[request.IDs[0]]; ok {
			body = part
		} else {
			result.Status = http.StatusNotFound
		}
	}
	if !preview {
		pageHeaders(header, result)
		header.Set("X-Theme-Version", version)
	}
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("X-Robots-Tag", "noindex")
	if result.Status != http.StatusOK {
		header.Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(result.Status)
		_, _ = w.Write([]byte("Section not found.\n"))
		return
	}
	if request.JSON {
		header.Set("Content-Type", "application/json; charset=utf-8")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}
