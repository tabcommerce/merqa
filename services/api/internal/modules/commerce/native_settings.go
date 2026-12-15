package commerce

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/content/command"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/catalogstock"
	"tabcommerce.io/domain/storefront/data"
)

var columns = map[string]string{"currency": "currency", "decimals": "price_decimals", "weight_unit": "weight_unit", "dimension_unit": "dimension_unit", "city": "base_city", "address": "base_address", "postcode": "base_postcode", "prices_include_tax": "prices_include_tax", "based_on": "tax_based_on", "manage_stock": "manage_stock_enabled", "hold_stock": "hold_stock_minutes", "low_stock": "low_stock_threshold"}

func invalid(message string) error { return &adminerr.Error{Status: 422, Message: message} }

func settingsSnapshot(ctx context.Context, q *sqlc.Queries, store uuid.UUID, group string) (Snapshot, error) {
	out := Snapshot{Group: group, Fields: fieldDefinitions(group)}
	if len(out.Fields) == 0 {
		return Snapshot{}, invalid("Unknown settings group.")
	}
	row, err := q.ReadNativeSettings(ctx, group)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Snapshot{}, err
	}
	extras := map[string]string{}
	native := map[string]any{}
	if len(row.Fields) > 0 {
		if err = json.Unmarshal(row.Fields, &native); err != nil {
			return Snapshot{}, err
		}
		if err = json.Unmarshal(row.Extras, &extras); err != nil {
			return Snapshot{}, err
		}
	}
	var zones []string
	var rates []byte
	if group == "general" {
		zones, err = q.NativeTimeZones(ctx)
		if err != nil {
			return Snapshot{}, err
		}
	}
	if group == "taxes" {
		rates, err = q.ReadNativeTaxRates(ctx)
		if err != nil {
			return Snapshot{}, err
		}
	}
	for i := range out.Fields {
		f := &out.Fields[i]
		if country, _ := native["base_country"].(string); group == "taxes" && (f.ID == "display_shop" || f.ID == "display_cart") && catalogstock.EUCountry(country) {
			f.Value = "incl"
		}
		if value, ok := extras[f.ID]; ok {
			f.Value = value
		}
		if v, ok := native[columns[f.ID]]; ok {
			if b, ok := v.(bool); ok {
				f.Value = "no"
				if b {
					f.Value = "yes"
				}
			} else {
				f.Value = fmt.Sprint(v)
			}
		}
		if group == "privacy" {
			f.Value = data.CanonicalPrivacyNotice(f.Value)
		}
		if f.ID == "country" {
			if c, ok := native["base_country"].(string); ok {
				f.Value = c
				if state, _ := native["base_state"].(string); state != "" {
					f.Value += ":" + state
				}
			}
		}
		if f.ID == "timezone" {

			for _, z := range zones {
				f.Choices = append(f.Choices, Choice{z, z})
			}
		}
		if f.ID == "rates" {

			f.Value = string(rates)
		}
	}
	if group == "policies" {
		pages, err := q.CommercePolicyPages(ctx)
		if err != nil {
			return Snapshot{}, err
		}
		for i := range out.Fields {
			f := &out.Fields[i]
			if country, _ := native["base_country"].(string); group == "taxes" && (f.ID == "display_shop" || f.ID == "display_cart") && catalogstock.EUCountry(country) {
				f.Value = "incl"
			}
			if !strings.HasSuffix(f.ID, "_page") {
				continue
			}
			for _, p := range pages {
				if p.Status == "publish" {
					f.Choices = append(f.Choices, Choice{strconv.FormatInt(p.ID, 10), p.Title.String})
				}
			}
			if f.ID == "shipping_page" {
				switch {
				case f.Value == "0":
					f.PublicationState = "none"
				case allowedChoice(f.Choices, f.Value):
					f.PublicationState = "public"
				default:
					f.PublicationState = "unpublished"
				}
			}
		}
	}
	if group == "brand" {
		var ids []int64
		for _, f := range out.Fields {
			if f.Type == "image" && f.Value != "" {
				id, _ := strconv.ParseInt(f.Value, 10, 64)
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			images, err := q.CommerceBrandImages(ctx, ids)
			if err != nil {
				return Snapshot{}, err
			}
			for i := range out.Fields {
				for _, image := range images {
					if out.Fields[i].Type == "image" && out.Fields[i].Value == strconv.FormatInt(image.ID, 10) {
						out.Fields[i].PreviewURL = image.Url.String
					}
				}
			}
		}
	}
	raw, err := json.Marshal(out.Fields)
	if err != nil {
		return Snapshot{}, err
	}
	hash := sha256.Sum256(raw)
	out.Version = hex.EncodeToString(hash[:])
	return out, nil
}

var ratePattern = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,4})?$`)
var colorPattern = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

type taxRate struct {
	ID                                int64
	Country, State, Class, Name, Rate string
	Priority                          int
	Compound, Shipping                bool
	Postcodes, Cities                 []string
}

func validateRates(f Field, text string) (int, error) {
	var rows []json.RawMessage
	if json.Unmarshal([]byte(text), &rows) != nil || rows == nil || len(rows) > 1000 {
		return 0, invalid("Enter up to 1000 tax rates.")
	}
	seen := map[int64]bool{}
	for _, raw := range rows {
		var r taxRate
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || len(fields) != 11 || json.Unmarshal(raw, &r) != nil {
			return 0, invalid("Invalid tax rate fields.")
		}
		for _, key := range strings.Fields("id country state class name rate priority compound shipping postcodes cities") {
			if v, ok := fields[key]; !ok || string(v) == "null" {
				return 0, invalid("Missing tax rate field: " + key)
			}
		}
		value, err := strconv.ParseFloat(r.Rate, 64)
		if r.ID < 0 || r.ID != 0 && seen[r.ID] || r.Priority < 1 || r.Priority > 1000 || !ratePattern.MatchString(r.Rate) || err != nil || value > 100 || !allowedChoice(f.Choices, r.Class) {
			return 0, invalid("Invalid tax rate, ID, priority or class.")
		}
		seen[r.ID] = true
		if r.Country != "" && !allowedChoice(countryChoices, r.Country) || r.State != "" && r.Country == "" || len(r.State) > 200 || strings.TrimSpace(r.Name) == "" || len(r.Name) > 200 || strings.ContainsAny(r.Name, "<>") {
			return 0, invalid("Invalid tax location or name.")
		}
		for _, locations := range [][]string{r.Postcodes, r.Cities} {
			if len(locations) > 100 {
				return 0, invalid("Too many tax locations.")
			}
			for _, loc := range locations {
				if strings.TrimSpace(loc) == "" || len(loc) > 200 || strings.ContainsAny(loc, ";\x00") {
					return 0, invalid("Invalid tax location.")
				}
			}
		}
	}
	return len(rows), nil
}
func validateValue(f Field, value string) error {
	if f.Readonly {
		return invalid("This field is read-only.")
	}
	if strings.ContainsRune(value, 0) {
		return invalid("Invalid setting value.")
	}
	switch f.Type {
	case "choice":
		if !allowedChoice(f.Choices, value) {
			return invalid("Choose a supported " + f.ID + ".")
		}
	case "multichoice":
		var values []string
		if json.Unmarshal([]byte(value), &values) != nil || values == nil || len(values) > 300 {
			return invalid("Choose supported countries.")
		}
		for _, v := range values {
			if !allowedChoice(f.Choices, v) {
				return invalid("Unknown country.")
			}
		}
	case "number":
		if !(value == "" && f.ID == "hold_stock") {
			n, err := strconv.ParseInt(value, 10, 32)
			if err != nil || n < 0 {
				return invalid("Enter a nonnegative integer.")
			}
		}
	case "country_state":
		if value != "" {
			c, state, _ := strings.Cut(value, ":")
			if !allowedChoice(countryChoices, c) || len(state) > 100 || strings.ContainsAny(state, "<>:") {
				return invalid("Choose a country and state.")
			}
		}
	case "image":
		if value != "" {
			id, err := strconv.ParseInt(value, 10, 64)
			if err != nil || id < 1 {
				return invalid("Choose a library image.")
			}
		}
	case "url":
		if value != "" {
			u, err := url.Parse(value)
			if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || len(value) > 500 {
				return invalid("Enter a valid HTTPS URL.")
			}
		}
	case "color":
		if value != "" && !colorPattern.MatchString(value) {
			return invalid("Enter a six-digit hex color.")
		}
	case "emails":
		if value != "" {
			if _, err := mail.ParseAddressList(value); err != nil {
				return invalid("Enter valid email addresses.")
			}
		}
	case "tax_rates":
		_, err := validateRates(f, value)
		return err
	default:
		max := 10000
		switch f.ID {
		case "homepage_title":
			max = 70
		case "homepage_description":
			max = 320
		case "short_description":
			max = 150
		}
		if utf8.RuneCountInString(value) > max || f.Type == "text" && strings.ContainsAny(value, "<>\r\n") {
			return invalid("Enter plain text within the field limit.")
		}
	}
	return nil
}
func (s *Service) Get(ctx context.Context, store uuid.UUID, group string) (Snapshot, error) {
	return settingsSnapshot(ctx, sqlc.New(s.deps.DB), store, group)
}
func (s *Service) Save(ctx context.Context, a audit.Actor, group string, in Mutation) (Snapshot, error) {
	var out Snapshot
	applied := false
	err := pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		r := command.Receipt{Store: a.StoreID, Operation: "admin.settings." + group, Key: in.Key}
		replay, err := r.Claim(ctx, q, in, &out)
		if err != nil || replay {
			return err
		}
		if err = q.InitNativeSettings(ctx); err != nil {
			return err
		}
		rev, err := q.LockNativeSettings(ctx)
		if err != nil {
			return err
		}
		old, err := settingsSnapshot(ctx, q, a.StoreID, group)
		if err != nil {
			return err
		}
		if old.Version != in.Version {
			return &adminerr.ConflictError{}
		}
		defs := map[string]Field{}
		for _, f := range old.Fields {
			defs[f.ID] = f
		}
		fields := map[string]any{}
		extras := map[string]string{}
		changeCurrency := false
		rateCount := 0
		for id, value := range in.Values {
			f, ok := defs[id]
			if !ok {
				return invalid("Unknown setting " + id + ".")
			}
			if err = validateValue(f, value); err != nil {
				return err
			}
			if (id == "currency" || id == "decimals") && value != f.Value {
				if !in.ConfirmCurrencyChange {
					return invalid("Confirm the currency change.")
				}
				changeCurrency = true
			}
			switch {
			case group == "privacy":
				if len(value) > 10000 || strings.ContainsRune(value, 0) {
					return invalid("Privacy notices allow up to 10000 bytes.")
				}
				extras[id] = data.CanonicalPrivacyNotice(value)
			case id == "rates":
				rateCount, _ = validateRates(f, value)
				if a.SupportName != "" {
					var before, after []taxRate
					if json.Unmarshal([]byte(f.Value), &before) != nil || json.Unmarshal([]byte(value), &after) != nil {
						return invalid("Invalid tax rates.")
					}
					if err := audit.CheckSupportReplacement(a, before, after, func(rate taxRate) int64 { return rate.ID }); err != nil {
						return err
					}
				}
			case id == "country":
				country, state, _ := strings.Cut(value, ":")
				fields["base_country"], fields["base_state"] = country, state
			case columns[id] != "":
				switch id {
				case "prices_include_tax", "manage_stock":
					fields[columns[id]] = value == "yes"
				case "hold_stock":
					if value == "" {
						fields[columns[id]] = nil
						extras[id] = ""
					} else {
						fields[columns[id]] = value
					}
				default:
					fields[columns[id]] = value
				}
			default:
				extras[id] = value
			}
		}
		if changeCurrency {
			blocked, err := q.CurrencyHasCustomMarket(ctx)
			if err != nil {
				return err
			}
			if blocked {
				return &adminerr.ConflictError{}
			}
		}
		if value, ok := in.Values["rates"]; ok {
			n, err := q.WriteNativeTaxRates(ctx, []byte(value))
			if err != nil {
				return err
			}
			if int(n) != rateCount {
				return invalid("A tax rate no longer exists.")
			}
		}
		native, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		extra, err := json.Marshal(extras)
		if err != nil {
			return err
		}
		n, err := q.WriteNativeSettings(ctx, sqlc.WriteNativeSettingsParams{ExpectedVersion: rev, GroupName: group, Fields: native, Extras: extra})
		if err != nil {
			return err
		}
		if n != 1 {
			return &adminerr.ConflictError{}
		}
		out, err = settingsSnapshot(ctx, q, a.StoreID, group)
		if err != nil {
			return err
		}
		for _, f := range out.Fields {
			if f.Type == "image" && in.Values[f.ID] != "" && f.PreviewURL == "" {
				return invalid("Choose an existing library image.")
			}
		}
		applied = true
		return r.Finish(ctx, q, 1, rev+1, out)
	})
	s.deps.Record(ctx, a, audit.Write{Action: "commerce." + group, ResourceType: "commerce_settings", After: map[string]string{"version": out.Version}}, err)
	if err == nil && applied && group == "brand" && s.deps.Rename != nil {
		if name := strings.TrimSpace(in.Values["name"]); name != "" {
			_ = s.deps.Rename(ctx, a.StoreID, name)
		}
	}
	if err != nil {
		return Snapshot{}, err
	}
	return out, nil
}
