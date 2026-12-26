package samplestore

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html"
	"io/fs"
	"math"
	"mime"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/themeproto/refs"
)

func (i *importer) content(ctx context.Context, s *content.Service) error {
	for _, group := range []struct {
		kind string
		rows []entry
	}{{"page", i.Pages}, {"blog", i.Blogs}, {"article", i.Articles}, {"collection", i.Collections}} {
		for _, e := range group.rows {
			key := group.kind + ":" + e.Slug
			if e.Slug == "" || i.ids[key] != 0 {
				return fmt.Errorf("invalid slug %s", key)
			}
			e.ImageID = i.images[e.Image]
			switch group.kind {
			case "article":
				blog := i.ids["blog:"+e.Blog]
				if blog == 0 {
					return fmt.Errorf("unknown blog %s", e.Blog)
				}
				e.BlogID = &blog
			case "collection":
				e.Collection = &content.CollectionSettings{Mode: "manual", StorefrontVisible: true}
				for _, slug := range e.Products {
					id := i.ids["product:"+slug]
					if id == 0 {
						return fmt.Errorf("unknown product %s", slug)
					}
					e.Collection.ProductIDs = append(e.Collection.ProductIDs, id)
				}
			}
			if err := i.validate(e.ContentInput); err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
			saved, err := s.Save(ctx, i.actor, group.kind+"s", 0, "", uuid.NewString(), e.ContentInput)
			if err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
			i.ids[key] = saved.ID
		}
	}
	for _, m := range i.Menus {
		in := content.MenuInput{Title: m.Title, Slug: m.Slug}
		for _, item := range m.Items {
			if item.Kind != "custom" {
				item.ResourceID = i.ids[item.Kind+":"+item.Resource]
				if item.ResourceID == 0 {
					return fmt.Errorf("unknown menu target %s", item.Resource)
				}
			}
			in.Items = append(in.Items, item.MenuItem)
		}
		if err := i.validate(in); err != nil {
			return fmt.Errorf("menu %s: %w", m.Slug, err)
		}
		saved, err := s.SaveMenu(ctx, i.actor, 0, "", uuid.NewString(), in)
		if err != nil {
			return fmt.Errorf("menu %s: %w", m.Slug, err)
		}
		i.ids["menu:"+m.Slug] = saved.ID
	}
	return nil
}

// Keep custom ZIPs and catalogs without short descriptions unchanged.
// Base's short block falls back to the full description when a summary is absent.
func sampleSummary(body []byte) (map[string]any, error) {
	var template map[string]any
	if err := json.Unmarshal(body, &template); err != nil {
		return nil, err
	}
	sections, _ := template["sections"].(map[string]any)
	main, _ := sections["main"].(map[string]any)
	blocks, _ := main["blocks"].(map[string]any)
	order, _ := main["block_order"].([]any)
	at := slices.Index(order, any("price"))
	if blocks == nil || at < 0 || blocks["summary"] != nil {
		return template, nil
	}
	blocks["summary"] = map[string]any{"type": "_product-description", "settings": map[string]any{"source": "short"}}
	main["block_order"] = slices.Insert(order, at+1, any("summary"))
	return template, nil
}

func (i *importer) themeEdits() (map[string]themes.LocalEdit, error) {
	edits := map[string]themes.LocalEdit{}
	if os.Getenv("SAMPLE_THEME_ZIP") == "" && len(i.Products) > 0 && !slices.ContainsFunc(i.Products, func(p product) bool {
		return p.ShortDescription == nil || strings.TrimSpace(*p.ShortDescription) == ""
	}) {
		edits["templates/product.json"] = sampleSummary
	}
	if i.Home != nil {
		if err := i.resolve(i.Home); err != nil {
			return nil, err
		}
		edits["templates/index.json"] = func([]byte) (map[string]any, error) { return i.Home, nil }
	}
	// Bind all the settings of a section group in one edit.
	const header, footer = "sections/header-group.json", "sections/footer-group.json"
	type setting struct {
		path  string
		value any
	}
	files := map[string][]setting{}
	for _, place := range []struct{ slug, file, path string }{
		{"main-menu", header, "sections.header.settings.menu"},
		{"footer", footer, "sections.footer.blocks.shop.settings.menu"},
		{"customer-care", footer, "sections.footer.blocks.care.settings.menu"},
	} {
		if slices.ContainsFunc(i.Menus, func(m menu) bool { return m.Slug == place.slug }) {
			files[place.file] = append(files[place.file], setting{place.path, catalogRef{i, "menu", place.slug}})
		}
	}
	if text := strings.TrimSpace(i.Footer.Description); text != "" {
		files[footer] = append(files[footer], setting{"sections.footer.blocks.brand.blocks.title.settings.text", text})
	}
	if text := strings.TrimSpace(i.Footer.Signup); text != "" {
		files[footer] = append(files[footer], setting{"sections.footer.blocks.signup.settings.text", "<p>" + html.EscapeString(text) + "</p>"})
	}
	for file, changes := range files {
		edits[file] = func(body []byte) (map[string]any, error) {
			var group map[string]any
			if err := json.Unmarshal(body, &group); err != nil {
				return nil, err
			}
			for _, change := range changes {
				node := group
				keys := strings.Split(change.path, ".")
				for _, key := range keys[:len(keys)-1] {
					next, ok := node[key].(map[string]any)
					if !ok {
						return nil, fmt.Errorf("%s: missing %s in %s", file, key, change.path)
					}
					node = next
				}
				node[keys[len(keys)-1]] = change.value
			}
			return group, nil
		}
	}
	return edits, nil
}

func walk(v any, visit func(map[string]any, string, string) error) error {
	switch value := v.(type) {
	case map[string]any:
		for k, x := range value {
			if str, ok := x.(string); ok {
				if err := visit(value, k, str); err != nil {
					return err
				}
			} else if err := walk(x, visit); err != nil {
				return err
			}
		}
	case []any:
		for _, x := range value {
			if err := walk(x, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

// catalogRef validates with the widest legal ID. Binding can only shrink
// the document, and cannot change the reference kind or any other setting.
type catalogRef struct {
	source     *importer
	kind, slug string
}

func (r catalogRef) MarshalJSON() ([]byte, error) {
	id := int64(math.MaxInt64)
	if r.source.bindRefs {
		id = r.source.ids[r.kind+":"+r.slug]
		if id <= 0 {
			return nil, fmt.Errorf("missing home reference %s", r.slug)
		}
	}
	return json.Marshal(refs.Ref{Kind: r.kind, ID: strconv.FormatInt(id, 10)})
}

func (i *importer) resolve(home any) error {
	return walk(home, func(obj map[string]any, k, str string) error {
		var id int64
		if file, ok := strings.CutPrefix(str, "sample:"); ok {
			id = i.images[file]
			obj[k] = refs.Ref{Kind: "image", ID: strconv.FormatInt(id, 10)}
		} else if (k == "collection" || k == "product" || k == "blog" || k == "page" || k == "menu") && str != "" {
			obj[k] = catalogRef{i, k, str}
			return nil
		} else {
			return nil
		}
		if id == 0 {
			return fmt.Errorf("missing home reference %s", str)
		}
		return nil
	})
}

func (i *importer) checkFiles(root *os.Root) error {
	var files []string
	for _, p := range i.Products {
		files = append(files, p.Images...)
		for _, v := range p.Variations {
			files = append(files, v.Image)
		}
	}
	for _, group := range [][]entry{i.Pages, i.Blogs, i.Articles, i.Collections} {
		for _, e := range group {
			files = append(files, e.Image)
		}
	}
	if err := walk(i.Home, func(_ map[string]any, _ string, str string) error {
		if file, ok := strings.CutPrefix(str, "sample:"); ok {
			files = append(files, file)
		}
		return nil
	}); err != nil {
		return err
	}
	for file := range i.Alt {
		files = append(files, file)
	}
	seen := map[string]bool{}
	for _, name := range files {
		if name == "" || seen[name] {
			continue
		}
		typ := mime.TypeByExtension(path.Ext(name))
		if !fs.ValidPath(name) || (typ != "image/jpeg" && typ != "image/png" && typ != "image/webp") {
			return fmt.Errorf("invalid image %q", name)
		}
		info, err := root.Stat(name)
		if err != nil {
			return fmt.Errorf("sample image %q: %w", name, err)
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("invalid sample image %q", name)
		}
		seen[name] = true
		i.files = append(i.files, name)
	}
	return nil
}

func (i *importer) upload(ctx context.Context, root *os.Root, s *content.Service) error {
	for _, name := range i.files {
		typ := mime.TypeByExtension(path.Ext(name))
		f, err := root.Open(name)
		if err != nil {
			return err
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			return err
		}
		key := fmt.Sprintf("%x", sha256.Sum256([]byte("sample/"+name)))
		saved, err := s.UploadFile(ctx, i.actor, path.Base(name), typ, key, f, info.Size())
		f.Close()
		if err != nil {
			return fmt.Errorf("upload %s: %w", name, err)
		}
		if alt := i.Alt[name]; alt != "" && alt != saved.AltText {
			_, err = s.SaveFile(ctx, i.actor, saved.ID, saved.Version, content.FileInput{Name: saved.Name, AltText: alt})
			if err != nil {
				return err
			}
		}
		i.images[name] = saved.ID
	}
	return nil
}
