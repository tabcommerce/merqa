package expr

import (
	"crypto/sha256"
	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/checker"
)

const staticLimit = 20000

var shared = newEngine(128)

type compiled struct {
	program cel.Program
	cost    uint64
}

type estimator struct{}

func (estimator) EstimateSize(n checker.AstNode) *checker.SizeEstimate {
	if len(n.Path()) == 0 {
		return nil
	}
	return &checker.SizeEstimate{Max: maxItems}
}
func (estimator) EstimateCallCost(string, string, *checker.AstNode, []checker.AstNode) *checker.CallEstimate {
	return nil
}

func invalid(message string, cost uint64) Validation {
	return Validation{EstimatedCost: cost, Errors: []Diagnostic{{1, 1, message}}}
}

func Validate(source string) Validation {
	_, v := shared.compile(source)
	return v
}

func (e *engine) compile(source string) (*compiled, Validation) {
	if len(source) > 4096 {
		return nil, invalid("expression exceeds 4096 bytes", 0)
	}
	key := sha256.Sum256([]byte(source))
	if entry, ok := e.cache.Get(key); ok {
		return entry, Validation{true, entry.cost, []Diagnostic{}}
	}
	a, issues := e.env.Compile(source)
	if issues.Err() != nil {
		var v Validation
		for _, d := range issues.Errors() {
			v.Errors = append(v.Errors, Diagnostic{max(1, d.Location.Line()), max(1, d.Location.Column()+1), d.Message})
		}
		return nil, v
	}
	if !a.OutputType().IsExactType(cel.BoolType) {
		return nil, invalid("expected a boolean expression", 0)
	}
	cost, err := e.env.EstimateCost(a, estimator{})
	if err != nil {
		return nil, invalid(err.Error(), 0)
	}
	if cost.Max > staticLimit {
		return nil, invalid("estimated cost exceeds limit", cost.Max)
	}
	p, err := e.env.Program(a, cel.CostLimit(1000), cel.InterruptCheckFrequency(16))
	if err != nil {
		return nil, invalid(err.Error(), cost.Max)
	}
	entry := &compiled{p, cost.Max}
	e.cache.Add(key, entry)
	return entry, Validation{true, cost.Max, []Diagnostic{}}
}
