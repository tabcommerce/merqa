// Package initcmd applies Host provisioning settings to an initialized shop.
package initcmd

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/samplestore"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/platform/storeidentity"
)

func Run(ctx context.Context, db *pgxpool.Pool, expected string, args []string, w io.Writer) error {
	flags := flag.NewFlagSet("store init", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var patch stores.SetupPatch
	base := flags.Bool("base", false, "ensure Base is installed")
	sample := flags.Bool("sample", false, "install the sample store once")
	for name, target := range map[string]**string{
		"name": &patch.Name, "primary-domain": &patch.PrimaryDomain,
		"theme-version": &patch.ThemeVersion, "locale": &patch.Locale,
		"currency": &patch.Currency, "country": &patch.Country,
		"timezone": &patch.Timezone, "contact-email": &patch.ContactEmail,
	} {
		flags.Func(name, "desired setting", func(value string) error { *target = &value; return nil })
	}
	// What only the Host control plane sets (host-sso.md): the merchant's account and the key
	// its sign-in tickets are checked against.
	var host accounts.HostProvision
	hostFlags := map[string]**string{"owner-email": &host.OwnerEmail, "host-sso-public-key": &host.PublicKey}
	for name, target := range hostFlags {
		flags.Func(name, "desired setting", func(value string) error { *target = &value; return nil })
	}
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || flags.NFlag() == 0 || expected == "" {
		return storeidentity.ErrArgument
	}
	settings, hostSettings := 0, 0
	flags.Visit(func(f *flag.Flag) {
		if hostFlags[f.Name] != nil {
			hostSettings++
		} else if f.Name != "sample" && f.Name != "base" {
			settings++
		}
	})
	if err := host.Check(); err != nil {
		return fmt.Errorf("%w: %v", storeidentity.ErrArgument, err)
	}
	id, err := storeidentity.Load(ctx, db, expected)
	if err != nil {
		return err
	}
	result := stores.SetupResult{Changed: []string{}, Unchanged: []string{}}
	if settings > 0 {
		result, err = stores.New(stores.Deps{DB: db}).ApplySetup(ctx, id, patch, true)
		if errors.Is(err, stores.ErrSetupInput) {
			return fmt.Errorf("%w: %v", storeidentity.ErrArgument, err)
		}
		if err != nil {
			return err
		}
	}
	if *sample {
		if err := samplestore.Install(ctx, db, id); err != nil {
			return err
		}
	}
	if *base && !*sample {
		if err := samplestore.Base(ctx, db, id); err != nil {
			return err
		}
	}
	if hostSettings > 0 {
		changed, unchanged, err := accounts.ProvisionHost(ctx, db, host)
		if errors.Is(err, accounts.ErrHostOwner) {
			return fmt.Errorf("%w: %v", storeidentity.ErrArgument, err)
		}
		if err != nil {
			return err
		}
		result.Changed, result.Unchanged = append(result.Changed, changed...), append(result.Unchanged, unchanged...)
	}
	return json.NewEncoder(w).Encode(struct {
		Changed   []string `json:"changed"`
		Unchanged []string `json:"unchanged"`
	}{result.Changed, result.Unchanged})
}
