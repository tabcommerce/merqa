// Command fonts imports platform fonts into the font library (architecture
// §4.4.1): `seed` imports the first families (packages/go/domain/fonts
// seed.json), `import ID…` named Fontsource families, `retire|activate
// HANDLE` changes whether pickers list one. The ops console runs the same
// operations; this command serves self-hosted editions, first data and
// break-glass use.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"tabcommerce.io/api/internal/bootstrap"
	"tabcommerce.io/api/internal/svc"
	domain "tabcommerce.io/domain/fonts"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "fonts:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: fonts seed | import ID... | retire HANDLE | activate HANDLE")
	}
	cfg, err := svc.NewConfig()
	if err != nil {
		return err
	}
	sc, err := svc.NewServiceContext(ctx, cfg)
	if err != nil {
		return err
	}
	defer sc.Close()
	service := bootstrap.NewModules(sc).Fonts
	source := domain.Fontsource{HTTP: &http.Client{Timeout: 60 * time.Second}}

	switch args[0] {
	case "seed", "import":
		ids := args[1:]
		if args[0] == "seed" {
			ids = domain.Seed()
		}
		if len(ids) == 0 {
			return errors.New("import needs Fontsource ids, e.g. fonts import inter lora")
		}
		failed := 0
		for _, id := range ids {
			status, err := service.ImportFrom(ctx, source, id)
			if err != nil {
				failed++
				fmt.Printf("%-22s failed: %v\n", id, err)
				continue
			}
			fmt.Printf("%-22s %s\n", id, status)
		}
		if failed > 0 {
			return fmt.Errorf("%d of %d families failed", failed, len(ids))
		}
		return nil
	case "retire", "activate":
		if len(args) != 2 {
			return fmt.Errorf("usage: fonts %s HANDLE", args[0])
		}
		status := map[string]string{"retire": "retired", "activate": "active"}[args[0]]
		family, err := service.SetStatus(ctx, args[1], status)
		if err != nil {
			return err
		}
		fmt.Printf("%s is %s\n", family.Handle, family.Status)
		return nil
	}
	return fmt.Errorf("unknown command %q", args[0])
}
