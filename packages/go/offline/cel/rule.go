// Package cel prototypes a read-only eligibility environment pending the D1 contract.
package cel

import (
	"fmt"
	"reflect"

	lang "github.com/google/cel-go/cel"
	"github.com/google/cel-go/ext"
	lru "github.com/hashicorp/golang-lru/v2"
)

// Subtotal is in currency minor units before discounts.
type Cart struct {
	Subtotal         int64
	Currency, Market string
	CustomerTags     []string
	Lines            []Line
}
type Line struct {
	Variant, Quantity, UnitPrice int64
	Vendor                       string
	ProductTags                  []string
}

type Engine struct {
	env   *lang.Env
	cache *lru.Cache[string, *Rule]
}
type Rule struct{ program lang.Program }

func New() (*Engine, error) {
	env, err := lang.NewEnv(ext.NativeTypes(reflect.TypeOf(Cart{}), reflect.TypeOf(Line{})), lang.Variable("cart", lang.ObjectType("cel.Cart")), lang.ParserExpressionSizeLimit(4096), lang.ParserRecursionLimit(64))
	if err != nil {
		return nil, err
	}
	cache, err := lru.New[string, *Rule](1000)
	if err != nil {
		return nil, err
	}
	return &Engine{env, cache}, nil
}

// Compile type-checks a boolean rule and caches successful programs by exact source.
func (e *Engine) Compile(source string) (*Rule, error) {
	if r, ok := e.cache.Get(source); ok {
		return r, nil
	}
	ast, issues := e.env.Compile(source)
	if err := issues.Err(); err != nil {
		return nil, err
	}
	if !ast.OutputType().IsExactType(lang.BoolType) {
		return nil, fmt.Errorf("eligibility must be bool, got %v", ast.OutputType())
	}
	p, err := e.env.Program(ast, lang.CostLimit(10000))
	if err != nil {
		return nil, err
	}
	r := &Rule{p}
	e.cache.Add(source, r)
	return r, nil
}

// Eligible treats evaluation errors, including exhausted cost, as ineligible.
func (r *Rule) Eligible(cart Cart) bool {
	result, _, err := r.program.Eval(map[string]any{"cart": cart})
	return err == nil && result.Value() == true
}
