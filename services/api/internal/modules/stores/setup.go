package stores

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/text/currency"
	"golang.org/x/text/language"
	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/markets"
	"tabcommerce.io/api/internal/modules/runtime"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/catalogstock"
	"tabcommerce.io/platform/storeidentity"
	"tabcommerce.io/starter"
)

var ErrSetupInput = errors.New("invalid setup field")
var ErrSetupAccess = errors.New("store setup requires the owner")

type SetupSettings struct {
	Languages     []string `json:"languages"`
	Prefilled     []string `json:"prefilled"`
	CompletedAt   *string  `json:"completed_at"`
	Name          string   `json:"name"`
	PrimaryDomain string   `json:"primary_domain"`
	ThemeVersion  string   `json:"theme_version"`
	ContactEmail  string   `json:"contact_email"`
	Timezone      string   `json:"timezone"`
	Currency      string   `json:"currency"`
	Country       string   `json:"country"`
	Locale        string   `json:"locale"`
	Sample        bool     `json:"sample" doc:"The store was installed with the sample store"`
	OwnProducts   bool     `json:"own_products" doc:"A product was added beside the sample store's"`
}

type SetupPatch struct {
	WizardSetupPatch
	PrimaryDomain *string
	ThemeVersion  *string
}
type WizardSetupPatch struct {
	Languages    *[]string `json:"languages,omitempty" minItems:"1" maxItems:"10" uniqueItems:"true"`
	Complete     *bool     `json:"complete,omitempty"`
	Name         *string   `json:"name,omitempty"`
	ContactEmail *string   `json:"contact_email,omitempty"`
	Timezone     *string   `json:"timezone,omitempty"`
	Currency     *string   `json:"currency,omitempty"`
	Country      *string   `json:"country,omitempty"`
	Locale       *string   `json:"locale,omitempty"`
}

type SetupResult struct {
	Settings  SetupSettings `json:"setup"`
	Changed   []string      `json:"changed"`
	Unchanged []string      `json:"unchanged"`
}

var hostname = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var setupLocale = regexp.MustCompile(`^[a-z]{2,3}(_[A-Z]{2})?$`)

func validSetupField(key, value string) bool {
	switch key {
	case "name":
		return value != "" && utf8.RuneCountInString(value) <= 100 && !strings.ContainsRune(value, 0)
	case "primary_domain":
		return value == "localhost" || hostname.MatchString(value) && len(value) <= 253 && net.ParseIP(value) == nil && value != "starter.invalid"
	case "country":
		r, e := language.ParseRegion(value)
		return e == nil && r.IsCountry() && len(value) == 2 && value == r.String()
	case "currency":
		unit, e := currency.ParseISO(value)
		return e == nil && unit.String() == value && unit != currency.XXX
	case "locale":
		_, e := language.Parse(value)
		return setupLocale.MatchString(value) && e == nil
	case "timezone":
		_, e := time.LoadLocation(value)
		return value != "" && value != "Local" && e == nil
	case "contact_email":
		a, e := mail.ParseAddress(value)
		return e == nil && a.Address == value && len(value) <= 254
	case "theme_version":
		return value == starter.Version
	}
	return false
}

func (s *Service) SetupPrefill(ctx context.Context, user uuid.UUID, manager bool) (SetupSettings, error) {
	q := sqlc.New(s.deps.DB)
	if !manager {
		ok, err := q.FirstUserCanReadSetup(ctx, user)
		if err != nil {
			return SetupSettings{}, err
		}
		if !ok.Bool {
			return SetupSettings{}, ErrSetupAccess
		}
	}
	row, err := q.ReadSetup(ctx)
	if err != nil {
		return SetupSettings{}, err
	}
	return setupState(row), nil
}

// SetupFieldError identifies an input rejected by the shared command and API validator.
type SetupFieldError struct{ Field string }

func (e *SetupFieldError) Error() string { return "invalid setup field: " + e.Field }
func (e *SetupFieldError) Unwrap() error { return ErrSetupInput }

func setupState(row sqlc.ReadSetupRow) SetupSettings {
	out := SetupSettings{Name: row.Name, PrimaryDomain: row.PrimaryDomain, ThemeVersion: row.ThemeVersion, ContactEmail: row.ContactEmail,
		Timezone: row.Timezone, Currency: row.Currency, Country: row.Country, Locale: row.Locale, Languages: row.Languages, Prefilled: []string{}, Sample: row.SamplesInstalled, OwnProducts: row.OwnProducts}
	if row.CompletedAt != "" {
		out.CompletedAt = &row.CompletedAt
	}
	var hashes map[string]string
	_ = json.Unmarshal(row.Prefilled, &hashes)
	for _, f := range (SetupPatch{}).fields(row) {
		if f.key != "theme_version" && f.key != "primary_domain" && hashes[f.key] == setupHash(f.current) {
			out.Prefilled = append(out.Prefilled, f.key)
		}
	}
	return out
}

func setupHash(value string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(value))) }

type setupField struct {
	key     string
	input   *string
	current string
}

func (p SetupPatch) fields(row sqlc.ReadSetupRow) []setupField {
	return []setupField{
		{"name", p.Name, row.Name}, {"primary_domain", p.PrimaryDomain, row.PrimaryDomain},
		{"theme_version", p.ThemeVersion, row.ThemeVersion}, {"locale", p.Locale, row.Locale},
		{"currency", p.Currency, row.Currency}, {"country", p.Country, row.Country},
		{"timezone", p.Timezone, row.Timezone}, {"contact_email", p.ContactEmail, row.ContactEmail},
	}
}

func (p SetupPatch) marketLanguages(row sqlc.ReadSetupRow, locale string, result *SetupResult) ([]string, error) {
	var languages []string
	if p.Languages != nil {
		languages = slices.Clone(*p.Languages)
		seen := map[string]bool{}
		if len(languages) == 0 || len(languages) > 10 {
			return nil, &SetupFieldError{"languages"}
		}
		for _, l := range languages {
			if seen[l] || !validSetupField("locale", l) {
				return nil, &SetupFieldError{"languages"}
			}
			seen[l] = true
		}
		if p.Locale != nil && languages[0] != strings.TrimSpace(*p.Locale) {
			return nil, &SetupFieldError{"locale"}
		}
		if slices.Equal(languages, row.Languages) {
			result.Unchanged = append(result.Unchanged, "languages")
			languages = nil
		} else {
			result.Changed = append(result.Changed, "languages")
		}
	} else if l := locale; l != "" {
		languages = []string{l}
		if row.HasMarkets {
			for _, old := range row.Languages {
				if old != l {
					languages = append(languages, old)
				}
			}
		}
	}
	return languages, nil
}

func (s *Service) ApplySetup(ctx context.Context, expected uuid.UUID, p SetupPatch, host bool) (SetupResult, error) {
	result := SetupResult{Changed: []string{}, Unchanged: []string{}}
	err := s.inTx(ctx, func(q *sqlc.Queries) error {
		if err := q.LockSetup(ctx); err != nil {
			return err
		}
		id, err := q.InstanceID(ctx)
		if err != nil {
			return err
		}
		if id != expected {
			return storeidentity.ErrIdentity
		}
		row, err := q.ReadSetup(ctx)
		if err != nil {
			return err
		}
		changes := map[string]string{}
		var hashes map[string]string
		if err = json.Unmarshal(row.Prefilled, &hashes); err != nil {
			return err
		}
		metaChanged := false
		for _, f := range p.fields(row) {
			if f.input == nil {
				continue
			}
			value := strings.TrimSpace(*f.input)
			if !validSetupField(f.key, value) {
				return &SetupFieldError{f.key}
			}
			if host && hashes[f.key] != setupHash(value) {
				hashes[f.key] = setupHash(value)
				metaChanged = true
			}
			if _, ok := hashes[f.key]; !host && value != f.current && ok {
				delete(hashes, f.key)
				metaChanged = true
			}
			if value == f.current || f.key == "primary_domain" && keepsPrimary(ctx, q, value) {
				result.Unchanged = append(result.Unchanged, f.key)
				continue
			}
			changes[f.key] = value
			result.Changed = append(result.Changed, f.key)
		}
		languages, err := p.marketLanguages(row, changes["locale"], &result)
		if err != nil {
			return err
		}
		if _, ok := hashes["locale"]; !host && len(languages) > 0 && languages[0] != row.Locale && ok {
			delete(hashes, "locale")
			metaChanged = true
		}
		if p.Complete != nil {
			if !*p.Complete {
				return &SetupFieldError{"complete"}
			}
			if row.CompletedAt == "" {
				row.CompletedAt = time.Now().UTC().Format(time.RFC3339Nano)
				result.Changed = append(result.Changed, "complete")
				metaChanged = true
			} else {
				result.Unchanged = append(result.Unchanged, "complete")
			}
		}
		if metaChanged {
			metadata, err := json.Marshal(struct {
				Prefilled   map[string]string `json:"prefilled"`
				CompletedAt string            `json:"completed_at,omitempty"`
			}{hashes, row.CompletedAt})
			if err != nil {
				return err
			}
			if err = q.SaveSetupMetadata(ctx, metadata); err != nil {
				return err
			}
		}
		if len(result.Changed)+len(result.Unchanged) == 0 {
			return fmt.Errorf("%w: supply at least one field", ErrSetupInput)
		}
		country := changes["country"]
		marketChange := slices.Contains(result.Changed, "complete") || len(languages) > 0 || country != "" || changes["currency"] != ""
		delete(changes, "locale")
		if err := writeSetup(ctx, q, changes); err != nil {
			return err
		}
		if p.Complete != nil {
			if err := q.LockInventoryLocations(ctx); err != nil {
				return err
			}
			if err := q.SeedSetupLocation(ctx); err != nil {
				return err
			}
			if err := q.SeedSetupBrandName(ctx); err != nil {
				return err
			}
		}
		if marketChange {
			if err := markets.ApplySetup(ctx, q, id, languages, country, row.Country); err != nil {
				var problem *adminerr.Error
				if errors.As(err, &problem) {
					return fmt.Errorf("%w: %s", ErrSetupInput, problem.Message)
				}
				return err
			}
		}
		row, err = q.ReadSetup(ctx)
		if err != nil {
			return err
		}
		result.Settings = setupState(row)
		return nil
	})
	if err == nil && (slices.Contains(result.Changed, "complete") || p.Languages != nil || p.Locale != nil || p.Country != nil || p.Currency != nil) {
		_, err = runtime.New(runtime.Deps{DB: s.deps.DB}).Settle(ctx, expected)
	}
	return result, err
}

// keepsPrimary: provisioning names the platform domain. Once the owner has made a custom domain
// primary (custom-domains.md "Primary domain"), repeating the provisioning with the same platform
// domain leaves that choice alone.
func keepsPrimary(ctx context.Context, q *sqlc.Queries, host string) bool {
	rows, err := q.ListDomains(ctx)
	if err != nil {
		return false
	}
	platform, custom := false, false
	for _, d := range rows {
		platform = platform || d.Kind == "platform" && d.Host == host
		custom = custom || d.Kind == "custom" && d.IsPrimary
	}
	return platform && custom
}

func writeSetup(ctx context.Context, q *sqlc.Queries, changes map[string]string) error {
	if name := changes["name"]; name != "" {
		if _, err := q.RenameStore(ctx, name); err != nil {
			return err
		}
		delete(changes, "name")
	}
	if host := changes["primary_domain"]; host != "" {
		if err := q.ClearSetupPrimary(ctx); err != nil {
			return err
		}
		if err := q.DeleteSetupPlaceholder(ctx); err != nil {
			return err
		}
		if err := q.ReplaceSetupPlatform(ctx, host); err != nil {
			return err
		}
		if err := q.SetSetupDomain(ctx, host); err != nil {
			return err
		}
		if err := q.SelectSetupDomain(ctx, host); err != nil {
			return err
		}
		delete(changes, "primary_domain")
	}
	if len(changes) == 0 {
		return nil
	}
	if changes["currency"] != "" {
		blocked, err := q.CurrencyHasCustomMarket(ctx)
		if err != nil {
			return err
		}
		if blocked {
			return &SetupFieldError{"currency"}
		}
	}
	if catalogstock.EUCountry(changes["country"]) {
		if err := q.SeedInclusiveDisplay(ctx); err != nil {
			return err
		}
	}
	params := sqlc.WriteSetupGeneralParams{Currency: changes["currency"], PriceDecimals: CurrencyDecimals(changes["currency"]), Country: changes["country"]}
	delete(changes, "currency")
	delete(changes, "country")
	params.Extras, _ = json.Marshal(changes)
	return q.WriteSetupGeneral(ctx, params)
}

// currencyExponents lists the ISO 4217 currencies whose minor unit is not two decimal places.
var currencyExponents = map[string]int16{
	"BIF": 0, "CLP": 0, "DJF": 0, "GNF": 0, "ISK": 0, "JPY": 0, "KMF": 0, "KRW": 0, "PYG": 0, "RWF": 0,
	"UGX": 0, "UYI": 0, "VND": 0, "VUV": 0, "XAF": 0, "XOF": 0, "XPF": 0,
	"BHD": 3, "IQD": 3, "JOD": 3, "KWD": 3, "LYD": 3, "OMR": 3, "TND": 3,
	"CLF": 4, "UYW": 4,
}

// CurrencyDecimals is the ISO 4217 number of decimal places of a currency code: what a store that
// has not chosen its own prices in. Migration 000020 fills existing stores from the same list.
func CurrencyDecimals(code string) int16 {
	if n, ok := currencyExponents[code]; ok {
		return n
	}
	return 2
}
