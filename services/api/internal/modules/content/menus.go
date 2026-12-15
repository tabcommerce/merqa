package content

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content/command"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type MenuItem struct {
	ID         int64  `json:"id" minimum:"0"`
	Key        string `json:"key" minLength:"1" maxLength:"100"`
	ParentKey  string `json:"parent_key" maxLength:"100"`
	Title      string `json:"title" minLength:"1" maxLength:"200"`
	Kind       string `json:"kind" enum:"custom,product,collection,page,blog,article,unsupported"`
	ResourceID int64  `json:"resource_id" minimum:"0"`
	URL        string `json:"url" maxLength:"2000"`
}
type MenuInput struct {
	Title string     `json:"title" minLength:"1" maxLength:"200"`
	Slug  string     `json:"slug" maxLength:"200"`
	Items []MenuItem `json:"items" maxItems:"200"`
}
type MenuEntry struct {
	MenuInput
	ID      int64  `json:"id"`
	Version string `json:"version"`
}
type MenuList struct {
	Items []MenuEntry `json:"items"`
	Total int         `json:"total"`
	Pages int         `json:"pages"`
}

func (s *Service) ListMenus(ctx context.Context, store uuid.UUID, q string, page, per int) (MenuList, error) {
	return readMenus(ctx, sqlc.New(s.deps.DB), sqlc.ReadNativeMenusParams{Search: q, PageSize: int32(per), PageOffset: int64(page-1) * int64(per)})
}
func readMenus(ctx context.Context, queries *sqlc.Queries, in sqlc.ReadNativeMenusParams) (MenuList, error) {
	row, err := queries.ReadNativeMenus(ctx, in)
	if err != nil {
		return MenuList{}, err
	}
	out := MenuList{Total: int(row.Total), Pages: int((row.Total + int64(in.PageSize) - 1) / int64(in.PageSize))}
	err = json.Unmarshal(row.Items, &out.Items)
	return out, err
}
func (s *Service) GetMenu(ctx context.Context, store uuid.UUID, id int64) (MenuEntry, error) {
	out, err := readMenus(ctx, sqlc.New(s.deps.DB), sqlc.ReadNativeMenusParams{MenuID: id, PageSize: 1})
	if err != nil {
		return MenuEntry{}, err
	}
	if id < 1 || len(out.Items) == 0 {
		return MenuEntry{}, &adminerr.Error{Status: 404, Message: "Menu not found."}
	}
	return out.Items[0], nil
}

var itemKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
var slugSeparators = regexp.MustCompile(`[^\pL\pN]+`)

func handle(value string) string {
	return strings.Trim(slugSeparators.ReplaceAllString(strings.ToLower(value), "-"), "-")
}

func customMenuURL(raw string) bool {
	if strings.ContainsRune(raw, '\\') || strings.IndexFunc(raw, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.Hostname() != ""
	case "mailto":
		return strings.Contains(u.Opaque, "@")
	case "tel":
		return len(u.Opaque) > 0 && strings.ContainsRune("+0123456789", rune(u.Opaque[0]))
	case "":
		return strings.HasPrefix(raw, "#") || (strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//"))
	}
	return false
}
func invalidMenu(msg string) error { return &adminerr.Error{Status: 422, Message: msg} }

func menuItems(ctx context.Context, q *sqlc.Queries, store uuid.UUID, input, prior []MenuItem) ([]MenuItem, error) {
	items := append([]MenuItem{}, input...)
	owned := map[int64]bool{}
	var next int64
	for _, item := range prior {
		owned[item.ID] = true
		next = max(next, item.ID)
	}
	seen := map[string]bool{}
	active := []string{}
	type ref struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	refs := []ref{}
	for i := range items {
		item := &items[i]
		if !itemKey.MatchString(item.Key) || seen[item.Key] || strings.TrimSpace(item.Title) == "" {
			return nil, invalidMenu("Every item needs a title and a unique key.")
		}
		seen[item.Key] = true
		level := 0
		if item.ParentKey != "" {
			level = slices.Index(active, item.ParentKey) + 1
			if level == 0 || level > 2 {
				return nil, invalidMenu("Group children under their parent, up to three levels deep.")
			}
		}
		active = append(active[:level], item.Key)
		if item.ID != 0 {
			if !owned[item.ID] {
				return nil, invalidMenu("A menu item does not belong to this menu.")
			}
			delete(owned, item.ID)
		} else {
			next++
			item.ID = next
		}
		switch item.Kind {
		case "custom":
			if !customMenuURL(item.URL) {
				return nil, invalidMenu("Enter a valid menu URL.")
			}
			item.ResourceID = 0
		case "product", "page", "collection", "article", "blog":
			refs = append(refs, ref{item.Kind, strconv.FormatInt(item.ResourceID, 10)})
		default:
			return nil, invalidMenu("Choose a supported menu link.")
		}
	}
	if len(refs) > 0 {
		raw, err := json.Marshal(refs)
		if err != nil {
			return nil, err
		}
		rows, err := q.ReadPickerResources(ctx, sqlc.ReadPickerResourcesParams{Refs: raw, PageSize: int32(len(refs))})
		if err != nil {
			return nil, err
		}
		links := map[ref]string{}
		for _, row := range rows {
			links[ref{row.RKind, row.RID}] = row.Url
		}
		for i, item := range items {
			if item.Kind != "custom" {
				link, ok := links[ref{item.Kind, strconv.FormatInt(item.ResourceID, 10)}]
				if !ok {
					return nil, invalidMenu("Choose a published resource in this store.")
				}
				items[i].URL = link
			}
		}
	}
	return items, nil
}

func (s *Service) SaveMenu(ctx context.Context, a audit.Actor, id int64, version, key string, in MenuInput) (MenuEntry, error) {
	var out MenuEntry
	create := id == 0
	action := "menus.update"
	if create {
		action = "menus.create"
	}
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		receipt := command.Receipt{Store: a.StoreID, Operation: "admin.menu.create", Key: key}
		var prior []MenuItem
		if create {
			replay, err := receipt.Claim(ctx, q, in, &out)
			if err != nil || replay {
				return err
			}
		} else {
			old, err := readMenus(ctx, q, sqlc.ReadNativeMenusParams{MenuID: id, PageSize: 1})
			if err != nil {
				return err
			}
			if len(old.Items) == 0 {
				return &adminerr.Error{Status: 404, Message: "Menu not found."}
			}
			if version != old.Items[0].Version {
				return &adminerr.ConflictError{}
			}
			prior = old.Items[0].Items
		}
		title := strings.TrimSpace(in.Title)
		if title == "" || len(in.Items) > 200 {
			return invalidMenu("Enter a menu title and at most 200 items.")
		}
		slug := in.Slug
		if slug == "" {
			slug = title
		}
		slug = handle(slug)
		items, err := menuItems(ctx, q, a.StoreID, in.Items, prior)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(items)
		if err != nil {
			return err
		}
		rev := int64(1)
		if create {
			id, err = q.CreateNativeMenu(ctx, sqlc.CreateNativeMenuParams{Title: title, Slug: slug, Items: raw})
		} else {
			expected, _ := strconv.ParseInt(version, 10, 64)
			rev, err = q.UpdateNativeMenu(ctx, sqlc.UpdateNativeMenuParams{Title: title, Slug: slug, Items: raw, MenuID: id, ExpectedVersion: expected})
			if errors.Is(err, pgx.ErrNoRows) {
				return &adminerr.ConflictError{}
			}
		}
		if err != nil {
			return err
		}
		out = MenuEntry{ID: id, Version: strconv.FormatInt(rev, 10), MenuInput: MenuInput{Title: title, Slug: slug, Items: items}}
		if create {
			return receipt.Finish(ctx, q, id, rev, out)
		}
		return nil
	})
	s.deps.Audit.Record(ctx, a, audit.Write{Action: action, ResourceType: "menus", ResourceID: adminerr.ID(out.ID), Request: map[string]any{"title": in.Title, "item_count": len(in.Items)}, After: map[string]any{"version": out.Version}}, err)
	if err != nil {
		return MenuEntry{}, err
	}
	return out, nil
}
func (s *Service) DeleteMenu(ctx context.Context, a audit.Actor, id int64, version string) error {
	rev, err := strconv.ParseInt(version, 10, 64)
	if err != nil {
		return &adminerr.ConflictError{}
	}
	n, err := sqlc.New(s.deps.DB).DeleteNativeMenu(ctx, sqlc.DeleteNativeMenuParams{MenuID: id, ExpectedVersion: rev})
	if err == nil && n == 0 {
		_, err = s.GetMenu(ctx, a.StoreID, id)
		if err == nil {
			err = &adminerr.ConflictError{}
		}
	}
	s.deps.Audit.Record(ctx, a, audit.Write{Action: "menus.delete", ResourceType: "menus", ResourceID: adminerr.ID(id)}, err)
	return err
}
