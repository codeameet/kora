package mlir_test

import (
	"strings"
	"testing"

	"kora/internal/checker"
	"kora/internal/codegen/mlir"
	"kora/internal/diag"
	"kora/internal/ir"
	"kora/internal/parser"
)

func TestEmitMLIRKernelAndContracts(t *testing.T) {
	src := `
@kernel
fn dot2(a: Tensor<f64>, b: Tensor<f64>) -> f64 {
    return tensor_dot(a, b)
}

fn clamp_pos(x: i64, hi: i64) -> i64
    requires hi >= 0
    ensures result >= 0 and result <= hi
{
    if x < 0 { return 0 }
    if x > hi { return hi }
    return x
}

fn main() {
    println(clamp_pos(5, 10))
}
`
	var diags diag.Bag
	prog := parser.Parse("test.kora", src, &diags)
	if diags.HasErrors() {
		t.Fatalf("parse errors:\n%s", diags.FormatHuman(src))
	}
	info := checker.Check(prog, &diags)
	if diags.HasErrors() {
		t.Fatalf("check errors:\n%s", diags.FormatHuman(src))
	}
	mod := ir.Lower(prog, info)
	out := mlir.Emit(mod, "test.kora")

	for _, want := range []string{
		"func.func @dot2(",
		"kora.kernel = true",
		"kora.no_heap = true",
		"tensor<?x?xf64>",
		"kora.requires = 1 : i64",
		"kora.ensures = 1 : i64",
		"cf.assert",
		"kora.tensor_dot : f64",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("MLIR output missing %q:\n%s", want, out)
		}
	}
}
