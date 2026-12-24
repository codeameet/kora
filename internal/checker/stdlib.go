package checker

import (
	"fmt"

	"kora/internal/ast"
	"kora/internal/types"
)

type stdlibSig struct {
	params     []*types.Type
	ret        *types.Type
	hostedOnly bool
	allocs     bool
	usesArgs   bool
}

var v11StdlibSigs = map[string]stdlibSig{
	// Math (zero-alloc, @no_heap / @kernel safe for integer + basic float;
	// transcendental math is hosted-only).
	"abs_i64":   {params: []*types.Type{types.TypeI64}, ret: types.TypeI64},
	"min_i64":   {params: []*types.Type{types.TypeI64, types.TypeI64}, ret: types.TypeI64},
	"max_i64":   {params: []*types.Type{types.TypeI64, types.TypeI64}, ret: types.TypeI64},
	"abs_f64":   {params: []*types.Type{types.TypeF64}, ret: types.TypeF64},
	"min_f64":   {params: []*types.Type{types.TypeF64, types.TypeF64}, ret: types.TypeF64},
	"max_f64":   {params: []*types.Type{types.TypeF64, types.TypeF64}, ret: types.TypeF64},
	"sqrt_f64":  {params: []*types.Type{types.TypeF64}, ret: types.TypeF64, hostedOnly: true},
	"floor_f64": {params: []*types.Type{types.TypeF64}, ret: types.TypeF64, hostedOnly: true},
	"ceil_f64":  {params: []*types.Type{types.TypeF64}, ret: types.TypeF64, hostedOnly: true},
	"sin_f64":   {params: []*types.Type{types.TypeF64}, ret: types.TypeF64, hostedOnly: true},
	"cos_f64":   {params: []*types.Type{types.TypeF64}, ret: types.TypeF64, hostedOnly: true},
	"exp_f64":   {params: []*types.Type{types.TypeF64}, ret: types.TypeF64, hostedOnly: true},
	"ln_f64":    {params: []*types.Type{types.TypeF64}, ret: types.TypeF64, hostedOnly: true},

	// String queries (zero-alloc, @no_heap safe).
	"str_eq":          {params: []*types.Type{types.TypeStr, types.TypeStr}, ret: types.TypeBool},
	"str_contains":    {params: []*types.Type{types.TypeStr, types.TypeStr}, ret: types.TypeBool},
	"str_starts_with": {params: []*types.Type{types.TypeStr, types.TypeStr}, ret: types.TypeBool},
	"str_ends_with":   {params: []*types.Type{types.TypeStr, types.TypeStr}, ret: types.TypeBool},
	"str_index_of":    {params: []*types.Type{types.TypeStr, types.TypeStr}, ret: types.TypeI64},
	"str_trim":        {params: []*types.Type{types.TypeStr}, ret: types.TypeStr},
	"str_slice":       {params: []*types.Type{types.TypeStr, types.TypeI64, types.TypeI64}, ret: types.TypeStr},
	"str_to_i64":      {params: []*types.Type{types.TypeStr}, ret: types.NewResult(types.TypeI64, types.TypeStr)},
	"str_to_f64":      {params: []*types.Type{types.TypeStr}, ret: types.NewResult(types.TypeF64, types.TypeStr), hostedOnly: true},

	// CLI args, env & timing (hosted only).
	"arg_count": {params: nil, ret: types.TypeI64, hostedOnly: true, usesArgs: true},
	"arg_get":   {params: []*types.Type{types.TypeI64}, ret: types.TypeStr, hostedOnly: true, usesArgs: true},
	"env_get":   {params: []*types.Type{types.TypeStr}, ret: types.NewResult(types.TypeString, types.TypeStr), hostedOnly: true, allocs: true},
	"clock_ms":  {params: nil, ret: types.TypeI64, hostedOnly: true},

	// File I/O (hosted only).
	"read_file":  {params: []*types.Type{types.TypeStr}, ret: types.NewResult(types.TypeString, types.TypeStr), hostedOnly: true, allocs: true},
	"write_file": {params: []*types.Type{types.TypeStr, types.TypeStr}, ret: types.NewResult(types.TypeBool, types.TypeStr), hostedOnly: true},
}

// IsV11StdlibBuiltin reports whether name is a Kora v1.1 practical stdlib builtin.
func IsV11StdlibBuiltin(name string) bool {
	_, ok := v11StdlibSigs[name]
	return ok
}

func (c *checker) checkV11StdlibCall(e *ast.CallExpr) (*types.Type, bool) {
	sig, ok := v11StdlibSigs[e.Callee]
	if !ok {
		return nil, false
	}
	if sig.hostedOnly && c.info.Freestanding {
		c.error(e.Span, "E2020", fmt.Sprintf("builtin '%s' is not available in freestanding mode", e.Callee), "use this builtin in hosted builds only")
	}
	if sig.allocs && c.inNoHeap() {
		c.error(e.Span, "E2020", fmt.Sprintf("@no_heap/@kernel function '%s' cannot call allocating builtin '%s'", c.curFunc.Name, e.Callee), "move file I/O outside '@no_heap'/'@kernel' functions")
	}
	if sig.allocs {
		c.info.UsesAlloc = true
	}
	if sig.usesArgs {
		c.info.UsesArgs = true
	}
	c.info.UsesStdlib = true

	if len(e.Args) != len(sig.params) {
		for _, arg := range e.Args {
			c.checkExpr(arg, nil)
		}
		c.error(e.Span, "E2010", fmt.Sprintf("builtin '%s' expects %d argument(s), got %d", e.Callee, len(sig.params), len(e.Args)), fmt.Sprintf("check the arguments passed to '%s'", e.Callee))
		return sig.ret, true
	}
	for i, pt := range sig.params {
		at := c.checkExpr(e.Args[i], pt)
		if at.Kind != types.Unknown && !at.Equal(pt) {
			c.error(e.Args[i].NodeSpan(), "E2004", fmt.Sprintf("argument %d of '%s': expected '%s', got '%s'", i+1, e.Callee, pt.String(), at.String()), expectedMismatchSuggestion(pt, at))
		}
	}
	return sig.ret, true
}
