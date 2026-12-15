package pricing

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"tabcommerce.io/domain/commerce/pricing/expr"
)

const DefinitionVersion = 2

var ErrDefinition = errors.New("invalid discount definition")

// DefinitionFieldError identifies an invalid value relative to the definition root.
type DefinitionFieldError struct{ Pointer string }

func (e *DefinitionFieldError) Error() string { return ErrDefinition.Error() + " at " + e.Pointer }
func (e *DefinitionFieldError) Unwrap() error { return ErrDefinition }
func invalidField(path string) error          { return &DefinitionFieldError{Pointer: path} }

// Definition is the versioned JSONB representation. Scheduling, revision,
// usage and composition are typed columns on the owning discount row.
type Definition struct {
	Version   int        `json:"version"`
	Condition *Condition `json:"condition,omitempty"`
	Action    Action     `json:"action"`
}

type Action struct {
	Kind        string            `json:"kind"`
	AmountMinor int64             `json:"amount_minor,omitempty"`
	BasisPoints int64             `json:"basis_points,omitempty"`
	Variants    []int64           `json:"variants,omitempty"`
	Components  []BundleComponent `json:"components,omitempty"`
	Steps       []PromotionStep   `json:"steps,omitempty"`
	Zones       []string          `json:"zones,omitempty"`
	Methods     []string          `json:"methods,omitempty"`
	Basis       string            `json:"basis,omitempty"`
	Buy         int64             `json:"buy,omitempty"`
	Get         int64             `json:"get,omitempty"`
	GiftVariant int64             `json:"gift_variant,omitempty"`
	MaxUses     int64             `json:"max_uses,omitempty"`
	Threshold   int64             `json:"threshold,omitempty"`
}

type Condition struct {
	Kind     string      `json:"kind"`
	Mode     string      `json:"mode,omitempty"`
	Values   []string    `json:"values,omitempty"`
	Children []Condition `json:"children,omitempty"`
}

func DecodeDefinition(raw []byte) (Definition, error) {
	var d Definition
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if !json.Valid(raw) {
		return Definition{}, ErrDefinition
	}
	if err := dec.Decode(&d); err != nil {
		if errors.Is(err, ErrDefinition) {
			return Definition{}, err
		}
		return Definition{}, ErrDefinition
	}
	if err := d.Validate(); err != nil {
		return Definition{}, err
	}
	return d, nil
}

func (d Definition) Validate() error {
	if d.Version != 1 && d.Version != DefinitionVersion {
		return invalidField("/version")
	}
	if err := d.Action.validate(d.Version); err != nil {
		return err
	}
	if d.Condition != nil {
		return d.Condition.validate(0, "/condition")
	}
	return nil
}

func (c Condition) validate(depth int, path string) error {
	if depth > 16 {
		return invalidField(path)
	}
	switch c.Kind {
	case "all", "any":
		if len(c.Children) == 0 {
			return invalidField(path + "/children")
		}
		if c.Values != nil {
			return invalidField(path + "/values")
		}
		if c.Mode != "" {
			return invalidField(path + "/mode")
		}
		for i, child := range c.Children {
			if err := child.validate(depth+1, path+"/children/"+strconv.Itoa(i)); err != nil {
				return err
			}
		}
		return nil
	case "customer_tag", "product_tag", "currency", "variant", "vendor":
	default:
		return invalidField(path + "/kind")
	}
	if c.Children != nil {
		return invalidField(path + "/children")
	}
	if len(c.Values) == 0 {
		return invalidField(path + "/values")
	}
	if c.Mode != "any" && c.Mode != "all" && c.Mode != "none" {
		return invalidField(path + "/mode")
	}
	for i, v := range c.Values {
		if strings.TrimSpace(v) != v || v == "" || c.Kind == "currency" && !promotionCurrency.MatchString(v) {
			return invalidField(path + "/values/" + strconv.Itoa(i))
		}
		if c.Kind == "variant" {
			id, err := strconv.ParseInt(v, 10, 64)
			if err != nil || id < 1 || strconv.FormatInt(id, 10) != v {
				return invalidField(path + "/values/" + strconv.Itoa(i))
			}
		}
	}
	return nil
}

// CompiledDefinition owns its decoded tree and can be evaluated concurrently.
type CompiledDefinition struct{ definition Definition }

func CompileDefinition(raw []byte) (CompiledDefinition, error) {
	d, err := DecodeDefinition(raw)
	return CompiledDefinition{definition: d}, err
}

// DiscountRule carries the validated definition and its composition columns.
type DiscountRule struct {
	Expression         *string
	ID                 int64
	Revision, Priority int32
	ExclusiveGroup     string
	Combinable         bool
	CapMinor           int64 // Zero indicates an uncapped rule.
	Method             string
	Definition         CompiledDefinition
}

// DiscountSnapshot contains the paid lines in original cart order.
// Nil tag slices represent unknown facts. Empty slices represent known absence.
type DiscountSnapshot struct {
	Customer      *expr.Customer
	Market        string
	At            time.Time
	ActionFacts   ActionFacts
	Currency      string
	CustomerTags  []string
	Lines         []DiscountLine
	ShippingMinor int64
}

type DiscountLine struct {
	BaseMinor, Quantity, Variant int64
	ProductID                    int64
	ProductTags                  []string
	Vendor                       string
}

type DiscountAllocation struct {
	RuleID        int64
	Revision      int32
	LineMinor     []int64
	ShippingMinor int64
}

// GiftVariant identifies the catalog and inventory facts required for this rule.
func (d CompiledDefinition) GiftVariant() int64 { return d.definition.Action.GiftVariant }
