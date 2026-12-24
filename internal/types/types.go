// Package types defines the type system and composite type registry for Kora.
package types

import (
	"fmt"
	"strconv"
	"strings"
)

// Kind identifies the category of a Kora type.
type Kind int

const (
	Unknown Kind = iota
	Void
	Never
	I8
	I16
	I32
	I64
	U8
	U16
	U32
	U64
	F32
	F64
	Bool
	Str
	Struct
	Enum
	Array
	Slice
	List
	Deque
	Map
	Tensor
	String
	Arena
	Task
	Result
)

var kindNames = [...]string{
	Unknown: "unknown",
	Void:    "void",
	Never:   "never",
	I8:      "i8",
	I16:     "i16",
	I32:     "i32",
	I64:     "i64",
	U8:      "u8",
	U16:     "u16",
	U32:     "u32",
	U64:     "u64",
	F32:     "f32",
	F64:     "f64",
	Bool:    "bool",
	Str:     "str",
	Struct:  "struct",
	Enum:    "enum",
	Array:   "array",
	Slice:   "slice",
	List:    "List",
	Deque:   "Deque",
	Map:     "Map",
	Tensor:  "Tensor",
	String:  "String",
	Arena:   "Arena",
	Task:    "Task",
	Result:  "result",
}

// String returns the source-level name of the type kind.
func (k Kind) String() string {
	if int(k) >= 0 && int(k) < len(kindNames) {
		return kindNames[k]
	}
	return "unknown"
}

// Lookup resolves a primitive Kora type name (or friendly alias) to its Kind.
func Lookup(name string) (Kind, bool) {
	switch name {
	case "i8":
		return I8, true
	case "i16":
		return I16, true
	case "i32":
		return I32, true
	case "i64", "int":
		return I64, true
	case "u8", "byte":
		return U8, true
	case "u16":
		return U16, true
	case "u32":
		return U32, true
	case "u64":
		return U64, true
	case "f32":
		return F32, true
	case "f64", "float":
		return F64, true
	case "bool":
		return Bool, true
	case "str":
		return Str, true
	case "String":
		return String, true
	case "Arena":
		return Arena, true
	case "void":
		return Void, true
	default:
		return Unknown, false
	}
}

// Type represents a primitive or composite Kora type.
type Type struct {
	Kind Kind
	Name string // for Struct / Enum
	Elem *Type  // for Array / Slice / List / Deque
	Len  int    // for Array (>= 1)
	Ok   *Type  // for Result
	Err  *Type  // for Result
	KeyType *Type // for Map
	ValType *Type // for Map
}

// Singleton pointers for primitive and special types.
var (
	TypeUnknown = &Type{Kind: Unknown}
	TypeVoid    = &Type{Kind: Void}
	TypeNever   = &Type{Kind: Never}
	TypeI8      = &Type{Kind: I8}
	TypeI16     = &Type{Kind: I16}
	TypeI32     = &Type{Kind: I32}
	TypeI64     = &Type{Kind: I64}
	TypeU8      = &Type{Kind: U8}
	TypeU16     = &Type{Kind: U16}
	TypeU32     = &Type{Kind: U32}
	TypeU64     = &Type{Kind: U64}
	TypeF32     = &Type{Kind: F32}
	TypeF64     = &Type{Kind: F64}
	TypeBool    = &Type{Kind: Bool}
	TypeStr     = &Type{Kind: Str}
	TypeString  = &Type{Kind: String}
	TypeArena   = &Type{Kind: Arena}
)

// FromKind returns the singleton *Type for a primitive or special Kind.
// Composite or unrecognized kinds return TypeUnknown.
func FromKind(k Kind) *Type {
	switch k {
	case Unknown:
		return TypeUnknown
	case Void:
		return TypeVoid
	case Never:
		return TypeNever
	case I8:
		return TypeI8
	case I16:
		return TypeI16
	case I32:
		return TypeI32
	case I64:
		return TypeI64
	case U8:
		return TypeU8
	case U16:
		return TypeU16
	case U32:
		return TypeU32
	case U64:
		return TypeU64
	case F32:
		return TypeF32
	case F64:
		return TypeF64
	case Bool:
		return TypeBool
	case Str:
		return TypeStr
	case String:
		return TypeString
	case Arena:
		return TypeArena
	default:
		return TypeUnknown
	}
}

// NewStruct constructs a named struct type reference.
func NewStruct(name string) *Type {
	return &Type{Kind: Struct, Name: name}
}

// NewEnum constructs a named enum type reference.
func NewEnum(name string) *Type {
	return &Type{Kind: Enum, Name: name}
}

// NewArray constructs a fixed-size array type [elem; n].
func NewArray(elem *Type, n int) *Type {
	return &Type{Kind: Array, Elem: elem, Len: n}
}

// NewSlice constructs a slice type []elem.
func NewSlice(elem *Type) *Type {
	return &Type{Kind: Slice, Elem: elem}
}

// NewList constructs a dynamic owning list type List<elem>.
func NewList(elem *Type) *Type {
	return &Type{Kind: List, Elem: elem}
}

// NewDeque constructs a dynamic owning ring-buffer deque type Deque<elem>.
func NewDeque(elem *Type) *Type {
	return &Type{Kind: Deque, Elem: elem}
}

// NewTask constructs an owning thread handle type Task<elem>.
func NewTask(elem *Type) *Type {
	return &Type{Kind: Task, Elem: elem}
}

// NewMap constructs a dynamic owning hash map type Map<key, val>.
func NewMap(key, val *Type) *Type {
	return &Type{Kind: Map, KeyType: key, ValType: val}
}

// NewTensor constructs a dense owning numeric tensor type Tensor<elem>.
func NewTensor(elem *Type) *Type {
	return &Type{Kind: Tensor, Elem: elem}
}

// NewResult constructs a Result<ok, err> type.
func NewResult(ok, err *Type) *Type {
	return &Type{Kind: Result, Ok: ok, Err: err}
}

// LookupPrimitive resolves a primitive Kora type name to its singleton *Type.
func LookupPrimitive(name string) (*Type, bool) {
	k, ok := Lookup(name)
	if !ok {
		return nil, false
	}
	return FromKind(k), true
}

// Equal performs deep structural equality between two types (nil-safe).
func (t *Type) Equal(other *Type) bool {
	if t == other {
		return true
	}
	if t == nil || other == nil {
		return false
	}
	if t.Kind != other.Kind {
		return false
	}
	switch t.Kind {
	case Struct, Enum:
		return t.Name == other.Name
	case Array:
		return t.Len == other.Len && t.Elem.Equal(other.Elem)
	case Slice, List, Deque, Task, Tensor:
		return t.Elem.Equal(other.Elem)
	case Map:
		return t.KeyType.Equal(other.KeyType) && t.ValType.Equal(other.ValType)
	case Result:
		return t.Ok.Equal(other.Ok) && t.Err.Equal(other.Err)
	default:
		return true
	}
}

// String formats the type in Kora source syntax.
func (t *Type) String() string {
	if t == nil {
		return "unknown"
	}
	switch t.Kind {
	case Struct, Enum:
		return t.Name
	case Array:
		return fmt.Sprintf("[%s; %d]", t.Elem.String(), t.Len)
	case Slice:
		return fmt.Sprintf("[]%s", t.Elem.String())
	case List:
		return fmt.Sprintf("List<%s>", t.Elem.String())
	case Deque:
		return fmt.Sprintf("Deque<%s>", t.Elem.String())
	case Tensor:
		return fmt.Sprintf("Tensor<%s>", t.Elem.String())
	case Task:
		return fmt.Sprintf("Task<%s>", t.Elem.String())
	case Map:
		return fmt.Sprintf("Map<%s, %s>", t.KeyType.String(), t.ValType.String())
	case Result:
		return fmt.Sprintf("Result<%s, %s>", t.Ok.String(), t.Err.String())
	default:
		return t.Kind.String()
	}
}

// IsSignedInt reports whether t is a signed integer type (i8..i64).
func (t *Type) IsSignedInt() bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case I8, I16, I32, I64:
		return true
	default:
		return false
	}
}

// IsUnsignedInt reports whether t is an unsigned integer type (u8..u64).
func (t *Type) IsUnsignedInt() bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case U8, U16, U32, U64:
		return true
	default:
		return false
	}
}

// IsInt reports whether t is any signed or unsigned integer type.
func (t *Type) IsInt() bool {
	return t.IsSignedInt() || t.IsUnsignedInt()
}

// IsFloat reports whether t is a floating-point type (f32 or f64).
func (t *Type) IsFloat() bool {
	if t == nil {
		return false
	}
	return t.Kind == F32 || t.Kind == F64
}

// IsNumeric reports whether t is an integer or floating-point type.
func (t *Type) IsNumeric() bool {
	return t.IsInt() || t.IsFloat()
}

// IntBitWidth returns the bit width for integer types (8, 16, 32, 64), or 0 otherwise.
func (t *Type) IntBitWidth() int {
	if t == nil {
		return 0
	}
	switch t.Kind {
	case I8, U8:
		return 8
	case I16, U16:
		return 16
	case I32, U32:
		return 32
	case I64, U64:
		return 64
	default:
		return 0
	}
}

// ContainsSlice reports whether t directly is a Slice or structurally contains
// one through Array, List, or Result wrappers. Use Registry.TypeContainsSlice
// to also check transitively through named Struct and Enum definitions.
func (t *Type) ContainsSlice() bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case Slice:
		return true
	case Array, List, Deque, Tensor:
		return t.Elem.ContainsSlice()
	case Map:
		return t.KeyType.ContainsSlice() || t.ValType.ContainsSlice()
	case Result:
		return t.Ok.ContainsSlice() || t.Err.ContainsSlice()
	default:
		return false
	}
}

// Key returns a stable, unique, C11-identifier-safe string uniquely identifying t.
//
// Encoding is injective (collision-free across arbitrary nesting and names):
//   - primitives: "i32", "f64", "str", "String", "Arena", ...
//   - structs:    "struct_" + escapeIdent(Name)
//   - enums:      "enum_" + escapeIdent(Name)
//   - arrays:     "arr_" + len + "_" + Elem.Key()
//   - slices:     "slice_" + Elem.Key()
//   - lists:      "list_" + Elem.Key()
//   - results:    "res_" + len(okKey) + "_" + okKey + "_" + errKey
func (t *Type) Key() string {
	if t == nil {
		return "unknown"
	}
	switch t.Kind {
	case Struct:
		return "struct_" + escapeIdent(t.Name)
	case Enum:
		return "enum_" + escapeIdent(t.Name)
	case Array:
		if t.Len < 0 {
			mag := uint64(-(int64(t.Len) + 1)) + 1
			return "arr_m" + strconv.FormatUint(mag, 10) + "_" + t.Elem.Key()
		}
		return "arr_" + strconv.Itoa(t.Len) + "_" + t.Elem.Key()
	case Slice:
		return "slice_" + t.Elem.Key()
	case List:
		return "list_" + t.Elem.Key()
	case Deque:
		return "deque_" + t.Elem.Key()
	case Tensor:
		return "tensor_" + t.Elem.Key()
	case Task:
		return "task_" + t.Elem.Key()
	case Map:
		kk := t.KeyType.Key()
		vk := t.ValType.Key()
		return "map_" + strconv.Itoa(len(kk)) + "_" + kk + "_" + vk
	case Result:
		okKey := t.Ok.Key()
		errKey := t.Err.Key()
		return "res_" + strconv.Itoa(len(okKey)) + "_" + okKey + "_" + errKey
	default:
		return t.Kind.String()
	}
}

// escapeIdent encodes arbitrary bytes into [A-Za-z0-9_]+ injectively:
// ASCII alphanumerics pass through unchanged, '_' doubles to "__", and any
// other byte is encoded as "_xHH" (lowercase hex).
func escapeIdent(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	const hexDigits = "0123456789abcdef"
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9'):
			b.WriteByte(c)
		case c == '_':
			b.WriteString("__")
		default:
			b.WriteString("_x")
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0x0f])
		}
	}
	return b.String()
}
