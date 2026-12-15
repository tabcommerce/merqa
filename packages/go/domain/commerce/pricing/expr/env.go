package expr

import (
	"reflect"
	"time"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/ext"
	lru "github.com/hashicorp/golang-lru/v2"
)

const maxItems = 256

type Snapshot struct {
	Cart     *Cart
	Customer *Customer
	Market   string
	Now      time.Time
}
type Cart struct {
	SubtotalMinor int64  `cel:"subtotal_minor"`
	Currency      string `cel:"currency"`
	Lines         []Line `cel:"lines"`
}
type Line struct {
	ProductID      int64    `cel:"product_id"`
	VariantID      int64    `cel:"variant_id"`
	Tags           []string `cel:"tags"`
	Vendor         string   `cel:"vendor"`
	Quantity       int64    `cel:"quantity"`
	UnitPriceMinor int64    `cel:"unit_price_minor"`
}
type Customer struct {
	LoggedIn        bool     `cel:"logged_in"`
	Tags            []string `cel:"tags"`
	OrderCount      int64    `cel:"order_count"`
	TotalSpentMinor int64    `cel:"total_spent_minor"`
}

type engine struct {
	env   *cel.Env
	cache *lru.Cache[[32]byte, *compiled]
}

func newEngine(capacity int) *engine {
	env, err := cel.NewEnv(ext.NativeTypes(ext.ParseStructTags(true), reflect.TypeOf(Cart{}), reflect.TypeOf(Line{}), reflect.TypeOf(Customer{})), cel.Variable("cart", cel.ObjectType("expr.Cart")), cel.Variable("customer", cel.ObjectType("expr.Customer")), cel.Variable("market", cel.StringType), cel.Variable("now", cel.TimestampType), cel.ParserRecursionLimit(48), cel.ParserExpressionSizeLimit(4096), cel.ASTValidators(cel.ValidateComprehensionNestingLimit(2)))
	if err != nil {
		panic(err)
	}
	cache, err := lru.New[[32]byte, *compiled](capacity)
	if err != nil {
		panic(err)
	}
	return &engine{env: env, cache: cache}
}
