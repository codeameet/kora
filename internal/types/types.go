// Package types defines the primitive type system for Kora v0.1.
package types

// Kind identifies a primitive Kora type.
type Kind int

const (
	Unknown Kind = iota
	Void
	I64
	F64
	Bool
	Str
)

var kindNames = [...]string{
	Unknown: "unknown",
	Void:    "void",
	I64:     "i64",
	F64:     "f64",
	Bool:    "bool",
	Str:     "str",
}

// String returns the source-level name of the type kind.
func (k Kind) String() string {
	if int(k) >= 0 && int(k) < len(kindNames) {
		return kindNames[k]
	}
	return "unknown"
}

// Lookup resolves a Kora type name to its Kind.
func Lookup(name string) (Kind, bool) {
	switch name {
	case "i64":
		return I64, true
	case "f64":
		return F64, true
	case "bool":
		return Bool, true
	case "str":
		return Str, true
	case "void":
		return Void, true
	default:
		return Unknown, false
	}
}
