package fmt

import (
	"testing"
)

func TestFormatIdempotentAndComments(t *testing.T) {
	input := `

import   "math/vec"   as   v
// lead comment
pub   fn   add(a:i32,b:i32)->i32{
if a>0{
return a+b  // inline
}
return b
}
`
	first, err := Format("demo.kora", input)
	if err != nil {
		t.Fatalf("Format failed: %v", err)
	}
	second, err := Format("demo.kora", first)
	if err != nil {
		t.Fatalf("second Format failed: %v", err)
	}
	if first != second {
		t.Fatalf("Format is not idempotent:\nfirst:\n%s\nsecond:\n%s", first, second)
	}
	want := `import "math/vec" as v
// lead comment
pub fn add(a: i32, b: i32) -> i32 {
    if a>0 {
        return a+b // inline
    }
    return b
}
`
	if first != want {
		t.Fatalf("Format mismatch:\ngot:\n%s\nwant:\n%s", first, want)
	}
}

func TestFormatRejectsSyntaxError(t *testing.T) {
	if _, err := Format("bad.kora", "fn main( {\n"); err == nil {
		t.Fatalf("expected Format to reject syntax error")
	}
}
