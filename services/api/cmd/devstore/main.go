// Command devstore sets up local development: sealing keys, stores for an
// account (the same path as the Admin's "Create store"), store access, and
// demo content wired into a theme. Never run it against production.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"tabcommerce.io/api/internal/bootstrap"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/sealedbox"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "devstore:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: devstore keygen | public-key | create --owner EMAIL [--name N] | grant --email EMAIL | demo-theme")
	}
	switch args[0] {
	case "keygen":
		return keygen()
	case "public-key":
		return publicKey(os.Getenv("SEALING_KEY"))
	case "create":
		return create(ctx, args[1:])
	case "grant":
		return grant(ctx, args[1:])
	case "demo-theme":
		return demoTheme(ctx, args[1:])
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func keygen() error {
	api, err := sealedbox.GenerateKey()
	if err != nil {
		return err
	}
	storefront, err := sealedbox.GenerateKey()
	if err != nil {
		return err
	}
	fmt.Println("# services/api/.env")
	fmt.Println("SEALING_KEY=" + api.Encode())
	fmt.Println("STOREFRONT_SEALING_PUBLIC_KEY=" + storefront.Public().Encode())
	fmt.Println("# services/storefront/.env")
	fmt.Println("SEALING_KEY=" + storefront.Encode())
	return nil
}

// publicKey prints the public half of a sealing key (SEALING_KEY in the environment): for the Storefront's
// key, the API's STOREFRONT_SEALING_PUBLIC_KEY (docs/ops/live-environment.md "密钥轮换").
func publicKey(private string) error {
	key, err := sealedbox.ParsePrivateKey(private)
	if err != nil {
		return fmt.Errorf("SEALING_KEY: %w", err)
	}
	fmt.Println(key.Public().Encode())
	return nil
}

func load(ctx context.Context) (*svc.ServiceContext, error) {
	cfg, err := svc.NewConfig()
	if err != nil {
		return nil, err
	}
	if cfg.Environment != "development" {
		return nil, errors.New("devstore runs only with APP_ENV=development")
	}
	return svc.NewServiceContext(ctx, cfg)
}

func create(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("create", flag.ExitOnError)
	owner := fs.String("owner", "", "email of the account that owns the store (sign up in the Admin first)")
	name := fs.String("name", "Atelier Demo", "store name; its handle becomes the platform host")
	_ = fs.Parse(args)

	sc, err := load(ctx)
	if err != nil {
		return err
	}
	defer sc.Close()
	user, err := sqlc.New(sc.DB).GetUserByEmail(ctx, accounts.NormalizeEmail(*owner))
	if err != nil {
		return fmt.Errorf("--owner %q: %w (sign up in the Admin first)", *owner, err)
	}
	store, err := bootstrap.NewModules(sc).Stores.Create(ctx, user.ID, *name)
	if err != nil {
		return err
	}
	fmt.Printf("store %s (%s) at %s\n", store.ID, store.Name, store.Domains[0].URL)
	fmt.Printf("\n# then wire demo content into the theme:\ngo run -trimpath ./cmd/devstore demo-theme\n")
	return nil
}

// grant makes an account the sole owner of an existing store, e.g. stores made
// before sign-in existed.
func grant(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("grant", flag.ExitOnError)
	email := fs.String("email", "", "account email")
	_ = fs.Parse(args)
	sc, err := load(ctx)
	if err != nil {
		return err
	}
	defer sc.Close()
	storeID, err := sqlc.New(sc.DB).InstanceID(ctx)
	if err != nil {
		return err
	}
	q := sqlc.New(sc.DB)
	user, err := q.GetUserByEmail(ctx, accounts.NormalizeEmail(*email))
	if err != nil {
		return fmt.Errorf("--email %q: %w", *email, err)
	}
	// A store has exactly one owner (billing refuses to pick between two), so
	// granting transfers ownership instead of adding a second owner.
	tx, err := sc.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qt := q.WithTx(tx)
	if err := qt.RemoveOtherOwners(ctx, user.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO memberships (user_id, role) VALUES ($1, $2) ON CONFLICT DO NOTHING`, user.ID, stores.RoleOwner); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	fmt.Printf("%s now owns store %s (any previous owner was replaced)\n", user.Email, storeID)
	return nil
}

// demoTheme points the live theme's resource settings at the seeded demo
// catalog (apps/bridge/scripts/seed-demo.sh), found through Bridge search.
func demoTheme(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("demo-theme", flag.ExitOnError)
	_ = fs.Parse(args)
	sc, err := load(ctx)
	if err != nil {
		return err
	}
	defer sc.Close()
	storeID, err := sqlc.New(sc.DB).InstanceID(ctx)
	if err != nil {
		return err
	}
	services := bootstrap.NewModules(sc)

	find := func(kind, query string) (map[string]any, error) {
		items, _, err := services.Resources.Search(ctx, storeID, kind, query, 1)
		if err != nil {
			return nil, fmt.Errorf("search %s %q: %w", kind, query, err)
		}
		if len(items) == 0 {
			return nil, fmt.Errorf("no %s matching %q; run apps/bridge/scripts/seed-demo.sh", kind, query)
		}
		return map[string]any{"kind": items[0].Kind, "id": items[0].ID}, nil
	}
	refs := map[string]map[string]any{}
	for key, q := range map[string][2]string{
		"menu": {"menu", "Main menu"}, "footer": {"menu", "Footer"}, "home": {"collection", "Home"},
		"apparel": {"collection", "Apparel"}, "accessories": {"collection", "Accessories"},
		"hero": {"image", "Spring collection"}, "story": {"image", "Our workshop"},
	} {
		ref, err := find(q[0], q[1])
		if err != nil {
			return err
		}
		refs[key] = ref
	}
	items, _, err := services.Resources.Search(ctx, storeID, "collection", "Studio Favorites", 1)
	if err != nil {
		return fmt.Errorf("search collection %q: %w", "Studio Favorites", err)
	}
	if len(items) > 0 {
		refs["favorites"] = map[string]any{"kind": items[0].Kind, "id": items[0].ID}
	}

	list, err := services.Themes.List(ctx, storeID)
	if err != nil {
		return err
	}
	var live *themes.Theme
	for i := range list {
		if list[i].Role == "main" {
			live = &list[i]
		}
	}
	if live == nil {
		return errors.New("the store has no live theme")
	}
	_, docs, err := services.Themes.Documents(ctx, storeID, live.ID)
	if err != nil {
		return err
	}
	current := map[string]themes.Document{}
	for _, d := range docs {
		current[d.Path] = d
	}

	edit := func(path string, mutate func(doc map[string]any)) (themes.Change, error) {
		var doc map[string]any
		if err := json.Unmarshal(current[path].Content, &doc); err != nil {
			return themes.Change{}, fmt.Errorf("%s: %w", path, err)
		}
		mutate(doc)
		body, err := json.MarshalIndent(doc, "", "  ")
		return themes.Change{Path: path, Content: append(body, '\n'), ExpectedSHA256: current[path].SHA256}, err
	}
	var changes []themes.Change
	for path, mutate := range map[string]func(map[string]any){
		"templates/index.json": func(doc map[string]any) { wireDemoHomepage(doc, refs) },
		"sections/header-group.json": func(doc map[string]any) {
			setDemoResource(demoChild(doc, "sections", "header"), "menu", refs["menu"])
		},
		"sections/footer-group.json": func(doc map[string]any) { wireDemoFooter(doc, refs["footer"]) },
	} {
		change, err := edit(path, mutate)
		if err != nil {
			return err
		}
		changes = append(changes, change)
	}
	saved, _, err := services.Themes.Save(ctx, storeID, live.ID, changes)
	var invalid *themes.InvalidError
	if errors.As(err, &invalid) {
		for _, issue := range invalid.Issues {
			fmt.Fprintf(os.Stderr, "  %s%s: %s\n", issue.Path, issue.Pointer, issue.Message)
		}
	}
	if err != nil {
		return err
	}
	fmt.Printf("demo content wired into %s (version %d)\n", live.Name, saved.Version)
	return nil
}

func demoChild(parent map[string]any, group, id string) map[string]any {
	items, _ := parent[group].(map[string]any)
	node, _ := items[id].(map[string]any)
	return node
}

func setDemoResource(node map[string]any, key string, ref map[string]any) {
	if node == nil || ref == nil {
		return
	}
	settings, _ := node["settings"].(map[string]any)
	if settings == nil {
		settings = map[string]any{}
		node["settings"] = settings
	}
	settings[key] = ref
}

func wireDemoHomepage(doc map[string]any, refs map[string]map[string]any) {
	hero := demoChild(doc, "sections", "hero")
	if hero["type"] == "slideshow" {
		setDemoResource(demoChild(hero, "blocks", "slide_1"), "image", refs["hero"])
		setDemoResource(demoChild(hero, "blocks", "slide_2"), "image", refs["story"])
	} else {
		setDemoResource(hero, "image", refs["hero"])
	}
	setDemoResource(demoChild(doc, "sections", "featured"), "collection", refs["home"])
	setDemoResource(demoChild(doc, "sections", "story"), "image", refs["story"])

	collections := demoChild(doc, "sections", "collections")
	for id, name := range map[string]string{"c1": "apparel", "c2": "home", "c3": "accessories", "c4": "favorites"} {
		card := demoChild(collections, "blocks", id)
		if card["type"] == "_collection-card" && refs[name] != nil {
			setDemoResource(card, "collection", refs[name])
			delete(card["settings"].(map[string]any), "title")
		}
	}
}

func wireDemoFooter(doc map[string]any, ref map[string]any) {
	footer := demoChild(doc, "sections", "footer")
	menu := demoChild(footer, "blocks", "shop")
	if menu["type"] == "menu" {
		setDemoResource(menu, "menu", ref)
	} else {
		setDemoResource(footer, "menu", ref)
	}
}
