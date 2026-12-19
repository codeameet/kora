package types

import (
	"strings"
	"testing"
)

func TestLookupAndPrimitives(t *testing.T) {
	cases := []struct {
		name      string
		wantKind  Kind
		wantTyp   *Type
		signed    bool
		unsigned  bool
		isInt     bool
		isFloat   bool
		isNumeric bool
		bitWidth  int
	}{
		{"i8", I8, TypeI8, true, false, true, false, true, 8},
		{"i16", I16, TypeI16, true, false, true, false, true, 16},
		{"i32", I32, TypeI32, true, false, true, false, true, 32},
		{"i64", I64, TypeI64, true, false, true, false, true, 64},
		{"u8", U8, TypeU8, false, true, true, false, true, 8},
		{"u16", U16, TypeU16, false, true, true, false, true, 16},
		{"u32", U32, TypeU32, false, true, true, false, true, 32},
		{"u64", U64, TypeU64, false, true, true, false, true, 64},
		{"f32", F32, TypeF32, false, false, false, true, true, 0},
		{"f64", F64, TypeF64, false, false, false, true, true, 0},
		{"bool", Bool, TypeBool, false, false, false, false, false, 0},
		{"str", Str, TypeStr, false, false, false, false, false, 0},
		{"void", Void, TypeVoid, false, false, false, false, false, 0},
	}

	for _, tc := range cases {
		k, ok := Lookup(tc.name)
		if !ok || k != tc.wantKind {
			t.Errorf("Lookup(%q) = (%v, %v), want (%v, true)", tc.name, k, ok, tc.wantKind)
		}
		if k.String() != tc.name {
			t.Errorf("Kind(%v).String() = %q, want %q", k, k.String(), tc.name)
		}
		typ, ok := LookupPrimitive(tc.name)
		if !ok || typ != tc.wantTyp {
			t.Errorf("LookupPrimitive(%q) = (%v, %v), want (%v, true)", tc.name, typ, ok, tc.wantTyp)
		}
		if FromKind(tc.wantKind) != tc.wantTyp {
			t.Errorf("FromKind(%v) did not return singleton %v", tc.wantKind, tc.wantTyp)
		}
		if typ.String() != tc.name {
			t.Errorf("%v.String() = %q, want %q", tc.wantKind, typ.String(), tc.name)
		}
		if typ.IsSignedInt() != tc.signed {
			t.Errorf("%s.IsSignedInt() = %v, want %v", tc.name, typ.IsSignedInt(), tc.signed)
		}
		if typ.IsUnsignedInt() != tc.unsigned {
			t.Errorf("%s.IsUnsignedInt() = %v, want %v", tc.name, typ.IsUnsignedInt(), tc.unsigned)
		}
		if typ.IsInt() != tc.isInt {
			t.Errorf("%s.IsInt() = %v, want %v", tc.name, typ.IsInt(), tc.isInt)
		}
		if typ.IsFloat() != tc.isFloat {
			t.Errorf("%s.IsFloat() = %v, want %v", tc.name, typ.IsFloat(), tc.isFloat)
		}
		if typ.IsNumeric() != tc.isNumeric {
			t.Errorf("%s.IsNumeric() = %v, want %v", tc.name, typ.IsNumeric(), tc.isNumeric)
		}
		if typ.IntBitWidth() != tc.bitWidth {
			t.Errorf("%s.IntBitWidth() = %d, want %d", tc.name, typ.IntBitWidth(), tc.bitWidth)
		}
	}

	if k, ok := Lookup("not_a_type"); ok || k != Unknown {
		t.Errorf("Lookup(not_a_type) = (%v, %v), want (Unknown, false)", k, ok)
	}
	if typ, ok := LookupPrimitive("MotorCmd"); ok || typ != nil {
		t.Errorf("LookupPrimitive(MotorCmd) = (%v, %v), want (nil, false)", typ, ok)
	}
	if TypeNever.Kind != Never || TypeNever.String() != "never" {
		t.Errorf("TypeNever = (%v, %q), want (Never, \"never\")", TypeNever.Kind, TypeNever.String())
	}
	if TypeUnknown.Kind != Unknown || TypeUnknown.String() != "unknown" {
		t.Errorf("TypeUnknown = (%v, %q), want (Unknown, \"unknown\")", TypeUnknown.Kind, TypeUnknown.String())
	}
	if FromKind(Never) != TypeNever {
		t.Errorf("FromKind(Never) != TypeNever")
	}
	if FromKind(Unknown) != TypeUnknown {
		t.Errorf("FromKind(Unknown) != TypeUnknown")
	}
	if FromKind(Kind(999)) != TypeUnknown {
		t.Errorf("FromKind(999) != TypeUnknown")
	}
	if Kind(999).String() != "unknown" {
		t.Errorf("Kind(999).String() = %q, want \"unknown\"", Kind(999).String())
	}
}

func TestTypeNilSafetyAndMethods(t *testing.T) {
	var nilType *Type

	if !nilType.Equal(nil) {
		t.Error("nil.Equal(nil) should be true")
	}
	if nilType.Equal(TypeI32) {
		t.Error("nil.Equal(TypeI32) should be false")
	}
	if TypeI32.Equal(nil) {
		t.Error("TypeI32.Equal(nil) should be false")
	}
	if nilType.String() != "unknown" {
		t.Errorf("nil.String() = %q, want \"unknown\"", nilType.String())
	}
	if nilType.IsSignedInt() || nilType.IsUnsignedInt() || nilType.IsInt() || nilType.IsFloat() || nilType.IsNumeric() {
		t.Error("nil numeric predicates should all be false")
	}
	if nilType.IntBitWidth() != 0 {
		t.Errorf("nil.IntBitWidth() = %d, want 0", nilType.IntBitWidth())
	}
	if nilType.ContainsSlice() {
		t.Error("nil.ContainsSlice() should be false")
	}
	if nilType.Key() != "unknown" {
		t.Errorf("nil.Key() = %q, want \"unknown\"", nilType.Key())
	}
}

func TestTypeEqualAndString(t *testing.T) {
	arr1 := NewArray(TypeF32, 4)
	arr2 := NewArray(TypeF32, 4)
	arr3 := NewArray(TypeF32, 5)
	arr4 := NewArray(TypeF64, 4)

	if !arr1.Equal(arr2) {
		t.Error("identical arrays should be equal")
	}
	if arr1.Equal(arr3) || arr1.Equal(arr4) {
		t.Error("arrays with different len or elem should not be equal")
	}
	if arr1.String() != "[f32; 4]" {
		t.Errorf("arr1.String() = %q, want \"[f32; 4]\"", arr1.String())
	}

	s1 := NewSlice(TypeF32)
	s2 := NewSlice(TypeF32)
	s3 := NewSlice(TypeI32)
	if !s1.Equal(s2) || s1.Equal(s3) || s1.Equal(arr1) {
		t.Error("slice equality mismatch")
	}
	if s1.String() != "[]f32" {
		t.Errorf("s1.String() = %q, want \"[]f32\"", s1.String())
	}

	st1 := NewStruct("MotorCmd")
	st2 := NewStruct("MotorCmd")
	en1 := NewEnum("MotorCmd")
	if !st1.Equal(st2) || st1.Equal(en1) {
		t.Error("struct/enum equality mismatch")
	}
	if st1.String() != "MotorCmd" || en1.String() != "MotorCmd" {
		t.Error("struct/enum String mismatch")
	}

	r1 := NewResult(TypeF32, TypeStr)
	r2 := NewResult(TypeF32, TypeStr)
	r3 := NewResult(TypeStr, TypeF32)
	if !r1.Equal(r2) || r1.Equal(r3) {
		t.Error("Result equality mismatch")
	}
	if r1.String() != "Result<f32, str>" {
		t.Errorf("r1.String() = %q, want \"Result<f32, str>\"", r1.String())
	}
}

func TestTypeKeyUniqueness(t *testing.T) {
	allTypes := []*Type{
		TypeUnknown,
		TypeVoid,
		TypeNever,
		TypeI8, TypeI16, TypeI32, TypeI64,
		TypeU8, TypeU16, TypeU32, TypeU64,
		TypeF32, TypeF64,
		TypeBool, TypeStr,
		NewStruct("MotorCmd"),
		NewEnum("MotorCmd"),
		NewStruct("i32"),
		NewEnum("SensorState"),
		NewStruct("arr_4_f32"),
		NewStruct("slice_f32"),
		NewStruct("A_struct_B"),
		NewStruct("A"),
		NewStruct("B_i32"),
		NewStruct("Foo_Bar"),
		NewStruct("Foo-Bar"),
		NewArray(TypeF32, 4),
		NewArray(TypeF32, 40),
		NewArray(TypeF64, 4),
		NewArray(NewArray(TypeF32, 2), 3),
		NewArray(NewArray(TypeF32, 3), 2),
		NewSlice(TypeF32),
		NewSlice(NewArray(TypeF32, 4)),
		NewArray(NewSlice(TypeF32), 4),
		NewResult(TypeF32, TypeStr),
		NewResult(TypeStr, TypeF32),
		NewResult(NewResult(TypeI32, TypeStr), TypeBool),
		NewResult(TypeI32, NewResult(TypeStr, TypeBool)),
		NewResult(NewStruct("A_struct_B"), TypeI32),
		NewResult(NewStruct("A"), NewStruct("B_i32")),
		NewResult(NewSlice(TypeU8), NewEnum("Err")),
		NewSlice(NewResult(TypeU8, NewEnum("Err"))),
	}

	seen := make(map[string]string, len(allTypes))
	for _, typ := range allTypes {
		k := typ.Key()
		if k == "" {
			t.Errorf("type %s produced empty key", typ.String())
		}
		for i := 0; i < len(k); i++ {
			c := k[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
				t.Errorf("type %s key %q contains non-identifier char %q", typ.String(), k, c)
			}
		}
		if prev, exists := seen[k]; exists {
			t.Errorf("key collision: %q for both %s and %s", k, prev, typ.String())
		}
		seen[k] = typ.String()
	}

	if got := NewStruct("MotorCmd").Key(); got != "struct_MotorCmd" {
		t.Errorf("NewStruct(MotorCmd).Key() = %q, want \"struct_MotorCmd\"", got)
	}
	if got := NewEnum("SensorState").Key(); got != "enum_SensorState" {
		t.Errorf("NewEnum(SensorState).Key() = %q, want \"enum_SensorState\"", got)
	}
	if got := NewArray(TypeF32, 4).Key(); got != "arr_4_f32" {
		t.Errorf("NewArray(f32, 4).Key() = %q, want \"arr_4_f32\"", got)
	}
	if got := NewSlice(TypeF32).Key(); got != "slice_f32" {
		t.Errorf("NewSlice(f32).Key() = %q, want \"slice_f32\"", got)
	}
}

func TestStructAndEnumDefs(t *testing.T) {
	s := &StructDef{
		Name: "Vec2",
		Fields: []StructField{
			{Name: "x", Type: TypeF32},
			{Name: "y", Type: TypeF32},
		},
	}
	if f, ok := s.Field("x"); !ok || f.Name != "x" || !f.Type.Equal(TypeF32) {
		t.Errorf("s.Field(x) = (%+v, %v), want (x: f32, true)", f, ok)
	}
	if _, ok := s.Field("z"); ok {
		t.Error("s.Field(z) should be false")
	}
	var nilStruct *StructDef
	if _, ok := nilStruct.Field("x"); ok {
		t.Error("nilStruct.Field(x) should be false")
	}

	unitEnum := &EnumDef{
		Name: "Mode",
		Variants: []EnumVariant{
			{Name: "Idle", Tag: 0},
			{Name: "Run", Tag: 1},
		},
	}
	if !unitEnum.IsUnitOnly() {
		t.Error("unitEnum.IsUnitOnly() should be true")
	}
	if v, ok := unitEnum.Variant("Run"); !ok || v.Tag != 1 || v.Payload != nil {
		t.Errorf("unitEnum.Variant(Run) = (%+v, %v), want (Tag:1, Payload:nil, true)", v, ok)
	}
	if _, ok := unitEnum.Variant("Stop"); ok {
		t.Error("unitEnum.Variant(Stop) should be false")
	}

	payloadEnum := &EnumDef{
		Name: "Event",
		Variants: []EnumVariant{
			{Name: "Tick", Tag: 0},
			{Name: "Data", Tag: 1, Payload: TypeI32},
		},
	}
	if payloadEnum.IsUnitOnly() {
		t.Error("payloadEnum.IsUnitOnly() should be false")
	}
	var nilEnum *EnumDef
	if _, ok := nilEnum.Variant("Tick"); ok {
		t.Error("nilEnum.Variant should be false")
	}
	if nilEnum.IsUnitOnly() {
		t.Error("nilEnum.IsUnitOnly() should be false")
	}
}

func TestRegistryDefineAndLookup(t *testing.T) {
	r := NewRegistry()
	s := &StructDef{Name: "Motor", Fields: []StructField{{Name: "id", Type: TypeU8}}}
	e := &EnumDef{Name: "State", Variants: []EnumVariant{{Name: "Ok", Tag: 0}}}

	if !r.DefineStruct(s) {
		t.Fatal("DefineStruct(Motor) failed")
	}
	if r.DefineStruct(&StructDef{Name: "Motor"}) {
		t.Error("duplicate DefineStruct(Motor) should return false")
	}
	if r.DefineEnum(&EnumDef{Name: "Motor"}) {
		t.Error("DefineEnum colliding with struct Motor should return false")
	}
	if !r.DefineEnum(e) {
		t.Fatal("DefineEnum(State) failed")
	}
	if r.DefineEnum(&EnumDef{Name: "State"}) {
		t.Error("duplicate DefineEnum(State) should return false")
	}
	if r.DefineStruct(&StructDef{Name: "State"}) {
		t.Error("DefineStruct colliding with enum State should return false")
	}
	if r.DefineStruct(nil) || r.DefineStruct(&StructDef{Name: ""}) {
		t.Error("DefineStruct with nil or empty name should return false")
	}
	if r.DefineEnum(nil) || r.DefineEnum(&EnumDef{Name: ""}) {
		t.Error("DefineEnum with nil or empty name should return false")
	}

	if got, ok := r.LookupStruct("Motor"); !ok || got != s {
		t.Errorf("LookupStruct(Motor) = (%v, %v), want (%v, true)", got, ok, s)
	}
	if _, ok := r.LookupStruct("State"); ok {
		t.Error("LookupStruct(State) should be false")
	}
	if got, ok := r.LookupEnum("State"); !ok || got != e {
		t.Errorf("LookupEnum(State) = (%v, %v), want (%v, true)", got, ok, e)
	}
	if _, ok := r.LookupEnum("Motor"); ok {
		t.Error("LookupEnum(Motor) should be false")
	}
}

func TestContainsSlice(t *testing.T) {
	if TypeI32.ContainsSlice() || TypeStr.ContainsSlice() || NewArray(TypeF32, 4).ContainsSlice() {
		t.Error("non-slice types should not report ContainsSlice")
	}
	if !NewSlice(TypeF32).ContainsSlice() {
		t.Error("slice should report ContainsSlice")
	}
	if !NewArray(NewSlice(TypeU8), 2).ContainsSlice() {
		t.Error("array of slice should report ContainsSlice")
	}
	if !NewResult(TypeI32, NewSlice(TypeU8)).ContainsSlice() {
		t.Error("Result with slice Err should report ContainsSlice")
	}
	if !NewResult(NewSlice(TypeF32), TypeStr).ContainsSlice() {
		t.Error("Result with slice Ok should report ContainsSlice")
	}

	r := NewRegistry()
	r.DefineStruct(&StructDef{
		Name:   "Inner",
		Fields: []StructField{{Name: "buf", Type: NewSlice(TypeU8)}},
	})
	r.DefineEnum(&EnumDef{
		Name: "WrapEnum",
		Variants: []EnumVariant{
			{Name: "None", Tag: 0},
			{Name: "Some", Tag: 1, Payload: NewStruct("Inner")},
		},
	})
	r.DefineStruct(&StructDef{
		Name:   "Outer",
		Fields: []StructField{{Name: "e", Type: NewArray(NewResult(NewEnum("WrapEnum"), TypeI32), 2)}},
	})
	r.DefineStruct(&StructDef{
		Name:   "Clean",
		Fields: []StructField{{Name: "v", Type: NewArray(TypeF32, 3)}},
	})
	// Cyclic struct without slice must terminate safely.
	r.DefineStruct(&StructDef{
		Name:   "CycA",
		Fields: []StructField{{Name: "b", Type: NewStruct("CycB")}},
	})
	r.DefineStruct(&StructDef{
		Name:   "CycB",
		Fields: []StructField{{Name: "a", Type: NewStruct("CycA")}},
	})
	// Cyclic struct with slice.
	r.DefineStruct(&StructDef{
		Name: "CycS",
		Fields: []StructField{
			{Name: "self", Type: NewStruct("CycS")},
			{Name: "data", Type: NewSlice(TypeI32)},
		},
	})

	if !r.TypeContainsSlice(NewStruct("Inner")) {
		t.Error("Inner should transitively contain slice")
	}
	if !r.TypeContainsSlice(NewEnum("WrapEnum")) {
		t.Error("WrapEnum should transitively contain slice")
	}
	if !r.TypeContainsSlice(NewStruct("Outer")) {
		t.Error("Outer should transitively contain slice")
	}
	if r.TypeContainsSlice(NewStruct("Clean")) {
		t.Error("Clean should not contain slice")
	}
	if r.TypeContainsSlice(NewStruct("CycA")) {
		t.Error("CycA should safely return false")
	}
	if !r.TypeContainsSlice(NewStruct("CycS")) {
		t.Error("CycS should safely return true")
	}
	if r.TypeContainsSlice(NewStruct("Undefined")) {
		t.Error("Undefined should return false")
	}
}

func TestIsEqualityComparable(t *testing.T) {
	r := NewRegistry()
	r.DefineEnum(&EnumDef{
		Name:     "UnitEnum",
		Variants: []EnumVariant{{Name: "A", Tag: 0}, {Name: "B", Tag: 1}},
	})
	r.DefineEnum(&EnumDef{
		Name: "PayloadEnum",
		Variants: []EnumVariant{
			{Name: "A", Tag: 0},
			{Name: "B", Tag: 1, Payload: TypeI32},
		},
	})
	r.DefineStruct(&StructDef{
		Name:   "Pair",
		Fields: []StructField{{Name: "a", Type: TypeI32}, {Name: "b", Type: TypeI32}},
	})

	comparable := []*Type{
		TypeI8, TypeI16, TypeI32, TypeI64,
		TypeU8, TypeU16, TypeU32, TypeU64,
		TypeF32, TypeF64,
		TypeBool, TypeStr,
		NewEnum("UnitEnum"),
	}
	for _, typ := range comparable {
		if !r.IsEqualityComparable(typ) {
			t.Errorf("IsEqualityComparable(%s) = false, want true", typ.String())
		}
	}

	notComparable := []*Type{
		nil,
		TypeUnknown,
		TypeVoid,
		TypeNever,
		NewEnum("PayloadEnum"),
		NewEnum("MissingEnum"),
		NewStruct("Pair"),
		NewArray(TypeI32, 4),
		NewSlice(TypeI32),
		NewResult(TypeI32, TypeStr),
	}
	for _, typ := range notComparable {
		if r.IsEqualityComparable(typ) {
			t.Errorf("IsEqualityComparable(%s) = true, want false", typ.String())
		}
	}
}

func TestDetectCyclesAndTopoOrder(t *testing.T) {
	t.Run("acyclic", func(t *testing.T) {
		r := NewRegistry()
		// Intentionally define dependents before dependencies.
		r.DefineStruct(&StructDef{
			Name: "Top",
			Fields: []StructField{
				{Name: "mid", Type: NewStruct("Mid")},
				{Name: "ev", Type: NewEnum("Event")},
			},
		})
		r.DefineEnum(&EnumDef{
			Name: "Event",
			Variants: []EnumVariant{
				{Name: "None", Tag: 0},
				{Name: "Val", Tag: 1, Payload: NewResult(NewStruct("Leaf"), TypeStr)},
			},
		})
		r.DefineStruct(&StructDef{
			Name:   "Mid",
			Fields: []StructField{{Name: "leaves", Type: NewArray(NewStruct("Leaf"), 2)}},
		})
		r.DefineStruct(&StructDef{
			Name:   "Leaf",
			Fields: []StructField{{Name: "x", Type: TypeF32}},
		})

		if cycles := r.DetectCycles(); len(cycles) != 0 {
			t.Fatalf("expected no cycles, got %v", cycles)
		}
		order, ok := r.TopoOrder()
		if !ok {
			t.Fatal("TopoOrder returned ok=false on acyclic registry")
		}
		if len(order) != 4 {
			t.Fatalf("TopoOrder returned %d decls, want 4", len(order))
		}
		pos := make(map[string]int, len(order))
		for i, d := range order {
			switch d.Kind {
			case Struct:
				pos[d.Struct.Name] = i
			case Enum:
				pos[d.Enum.Name] = i
			default:
				t.Fatalf("unexpected decl kind %v", d.Kind)
			}
		}
		edges := [][2]string{
			{"Leaf", "Mid"},
			{"Leaf", "Event"},
			{"Mid", "Top"},
			{"Event", "Top"},
		}
		for _, e := range edges {
			if pos[e[0]] >= pos[e[1]] {
				t.Errorf("dependency %s (pos %d) did not appear before %s (pos %d)", e[0], pos[e[0]], e[1], pos[e[1]])
			}
		}
	})

	t.Run("direct_self_cycle", func(t *testing.T) {
		r := NewRegistry()
		r.DefineStruct(&StructDef{
			Name:   "A",
			Fields: []StructField{{Name: "a", Type: NewStruct("A")}},
		})
		cycles := r.DetectCycles()
		if len(cycles) != 1 || strings.Join(cycles[0], "->") != "A->A" {
			t.Errorf("DetectCycles = %v, want [[A A]]", cycles)
		}
		if _, ok := r.TopoOrder(); ok {
			t.Error("TopoOrder should return false on cyclic registry")
		}
	})

	t.Run("indirect_cycle", func(t *testing.T) {
		r := NewRegistry()
		r.DefineStruct(&StructDef{
			Name:   "A",
			Fields: []StructField{{Name: "b", Type: NewStruct("B")}},
		})
		r.DefineStruct(&StructDef{
			Name:   "B",
			Fields: []StructField{{Name: "a", Type: NewStruct("A")}},
		})
		cycles := r.DetectCycles()
		if len(cycles) != 1 || strings.Join(cycles[0], "->") != "A->B->A" {
			t.Errorf("DetectCycles = %v, want [[A B A]]", cycles)
		}
		if _, ok := r.TopoOrder(); ok {
			t.Error("TopoOrder should return false on cyclic registry")
		}
	})

	t.Run("cycle_through_array_and_result", func(t *testing.T) {
		r := NewRegistry()
		r.DefineStruct(&StructDef{
			Name:   "A",
			Fields: []StructField{{Name: "arr", Type: NewArray(NewStruct("B"), 2)}},
		})
		r.DefineEnum(&EnumDef{
			Name: "B",
			Variants: []EnumVariant{
				{Name: "Wrap", Tag: 0, Payload: NewResult(NewStruct("A"), TypeI32)},
			},
		})
		cycles := r.DetectCycles()
		if len(cycles) != 1 || strings.Join(cycles[0], "->") != "A->B->A" {
			t.Errorf("DetectCycles = %v, want [[A B A]]", cycles)
		}
		if _, ok := r.TopoOrder(); ok {
			t.Error("TopoOrder should return false on cyclic registry")
		}
	})
}

func TestFriendlyPrimitiveAliases(t *testing.T) {
	cases := []struct {
		alias     string
		wantKind  Kind
		wantTyp   *Type
		wantCanon string
	}{
		{"int", I64, TypeI64, "i64"},
		{"float", F64, TypeF64, "f64"},
		{"byte", U8, TypeU8, "u8"},
	}

	for _, tc := range cases {
		k, ok := Lookup(tc.alias)
		if !ok || k != tc.wantKind {
			t.Errorf("Lookup(%q) = (%v, %v), want (%v, true)", tc.alias, k, ok, tc.wantKind)
		}
		typ, ok := LookupPrimitive(tc.alias)
		if !ok || typ != tc.wantTyp {
			t.Errorf("LookupPrimitive(%q) = (%v, %v), want (%v, true)", tc.alias, typ, ok, tc.wantTyp)
		}
		if !typ.Equal(tc.wantTyp) {
			t.Errorf("%q.Equal(%v) = false, want true", tc.alias, tc.wantTyp)
		}
		if typ.String() != tc.wantCanon {
			t.Errorf("LookupPrimitive(%q).String() = %q, want canonical %q", tc.alias, typ.String(), tc.wantCanon)
		}
		if k.String() != tc.wantCanon {
			t.Errorf("Lookup(%q).String() = %q, want canonical %q", tc.alias, k.String(), tc.wantCanon)
		}
	}
}

func TestV03TypesAndKeys(t *testing.T) {
	// Lookup & LookupPrimitive & FromKind
	for _, tc := range []struct {
		name string
		kind Kind
		typ  *Type
	}{
		{"String", String, TypeString},
		{"Arena", Arena, TypeArena},
	} {
		k, ok := Lookup(tc.name)
		if !ok || k != tc.kind {
			t.Errorf("Lookup(%q) = (%v, %v), want (%v, true)", tc.name, k, ok, tc.kind)
		}
		if k.String() != tc.name {
			t.Errorf("Kind(%v).String() = %q, want %q", k, k.String(), tc.name)
		}
		typ, ok := LookupPrimitive(tc.name)
		if !ok || typ != tc.typ {
			t.Errorf("LookupPrimitive(%q) = (%v, %v), want (%v, true)", tc.name, typ, ok, tc.typ)
		}
		if FromKind(tc.kind) != tc.typ {
			t.Errorf("FromKind(%v) did not return singleton %v", tc.kind, tc.typ)
		}
		if typ.String() != tc.name {
			t.Errorf("%v.String() = %q, want %q", tc.typ, typ.String(), tc.name)
		}
	}

	if List.String() != "List" {
		t.Errorf("List.String() = %q, want \"List\"", List.String())
	}

	intType, _ := LookupPrimitive("int")
	listInt := NewList(intType)
	listInt2 := NewList(TypeI64)
	listStr := NewList(TypeString)
	nested := NewList(NewList(TypeString))

	if !listInt.Equal(listInt2) {
		t.Error("List<int> should equal List<i64>")
	}
	if listInt.Equal(listStr) || listInt.Equal(NewSlice(TypeI64)) || listInt.Equal(nested) {
		t.Error("distinct List/Slice types must not compare equal")
	}
	if !nested.Equal(NewList(NewList(TypeString))) {
		t.Error("nested List<List<String>> should equal itself")
	}
	if listInt.String() != "List<i64>" {
		t.Errorf("listInt.String() = %q, want \"List<i64>\"", listInt.String())
	}
	if nested.String() != "List<List<String>>" {
		t.Errorf("nested.String() = %q, want \"List<List<String>>\"", nested.String())
	}

	// Verify exact keys and collision freedom against structs, slices, arrays, and results.
	if got := TypeString.Key(); got != "String" {
		t.Errorf("TypeString.Key() = %q, want \"String\"", got)
	}
	if got := TypeArena.Key(); got != "Arena" {
		t.Errorf("TypeArena.Key() = %q, want \"Arena\"", got)
	}
	if got := listInt.Key(); got != "list_i64" {
		t.Errorf("listInt.Key() = %q, want \"list_i64\"", got)
	}
	if got := nested.Key(); got != "list_list_String" {
		t.Errorf("nested.Key() = %q, want \"list_list_String\"", got)
	}

	allTypes := []*Type{
		TypeStr,
		TypeString,
		TypeArena,
		NewStruct("String"),
		NewStruct("Arena"),
		NewStruct("List"),
		NewStruct("list_i64"),
		NewEnum("String"),
		NewEnum("Arena"),
		listInt,
		listStr,
		nested,
		NewSlice(TypeI64),
		NewSlice(TypeString),
		NewArray(TypeString, 3),
		NewList(NewArray(TypeI64, 3)),
		NewArray(NewList(TypeI64), 3),
		NewList(NewSlice(TypeI64)),
		NewSlice(NewList(TypeI64)),
		NewResult(TypeString, TypeStr),
		NewResult(TypeStr, TypeString),
		NewResult(NewList(TypeI64), TypeArena),
	}

	seen := make(map[string]string, len(allTypes))
	for _, typ := range allTypes {
		k := typ.Key()
		if k == "" {
			t.Errorf("type %s produced empty key", typ.String())
		}
		for i := 0; i < len(k); i++ {
			c := k[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
				t.Errorf("type %s key %q contains non-identifier char %q", typ.String(), k, c)
			}
		}
		if prev, exists := seen[k]; exists {
			t.Errorf("key collision: %q for both %s and %s", k, prev, typ.String())
		}
		seen[k] = typ.String()
	}
}

func TestV03OwnershipPredicates(t *testing.T) {
	r := NewRegistry()
	r.DefineStruct(&StructDef{
		Name:   "PlainStruct",
		Fields: []StructField{{Name: "x", Type: TypeI64}, {Name: "s", Type: TypeStr}},
	})
	r.DefineStruct(&StructDef{
		Name:   "ListHolder",
		Fields: []StructField{{Name: "items", Type: NewList(TypeI32)}},
	})
	r.DefineEnum(&EnumDef{
		Name:     "UnitEnum",
		Variants: []EnumVariant{{Name: "A", Tag: 0}, {Name: "B", Tag: 1}},
	})
	r.DefineEnum(&EnumDef{
		Name: "StringEnum",
		Variants: []EnumVariant{
			{Name: "Empty", Tag: 0},
			{Name: "Text", Tag: 1, Payload: TypeString},
		},
	})
	r.DefineStruct(&StructDef{
		Name:   "Node",
		Fields: []StructField{{Name: "val", Type: TypeI64}, {Name: "kids", Type: NewList(NewStruct("Node"))}},
	})
	// Mutual cycle without any owning field must terminate and report false.
	r.DefineStruct(&StructDef{
		Name:   "CycA",
		Fields: []StructField{{Name: "b", Type: NewStruct("CycB")}},
	})
	r.DefineStruct(&StructDef{
		Name:   "CycB",
		Fields: []StructField{{Name: "a", Type: NewStruct("CycA")}},
	})
	// Mutual cycle where only the partner owns.
	r.DefineStruct(&StructDef{
		Name:   "MutA",
		Fields: []StructField{{Name: "b", Type: NewStruct("MutB")}},
	})
	r.DefineStruct(&StructDef{
		Name:   "MutB",
		Fields: []StructField{{Name: "a", Type: NewStruct("MutA")}, {Name: "s", Type: TypeString}},
	})

	cases := []struct {
		name       string
		typ        *Type
		wantOwning bool
		wantCopy   bool
	}{
		{"nil", nil, false, false},
		{"unknown", TypeUnknown, false, false},
		{"void", TypeVoid, false, false},
		{"never", TypeNever, false, false},
		{"i8", TypeI8, false, true},
		{"i16", TypeI16, false, true},
		{"i32", TypeI32, false, true},
		{"i64", TypeI64, false, true},
		{"u8", TypeU8, false, true},
		{"u16", TypeU16, false, true},
		{"u32", TypeU32, false, true},
		{"u64", TypeU64, false, true},
		{"f32", TypeF32, false, true},
		{"f64", TypeF64, false, true},
		{"bool", TypeBool, false, true},
		{"str", TypeStr, false, true},
		{"slice_i32", NewSlice(TypeI32), false, true},
		{"list_i32", NewList(TypeI32), true, false},
		{"String", TypeString, true, false},
		{"Arena", TypeArena, true, false},
		{"PlainStruct", NewStruct("PlainStruct"), false, true},
		{"ListHolder", NewStruct("ListHolder"), true, false},
		{"UnitEnum", NewEnum("UnitEnum"), false, true},
		{"StringEnum", NewEnum("StringEnum"), true, false},
		{"arr_String_3", NewArray(TypeString, 3), true, false},
		{"arr_i32_3", NewArray(TypeI32, 3), false, true},
		{"Result_int_String", NewResult(TypeI64, TypeString), true, false},
		{"Result_int_str", NewResult(TypeI64, TypeStr), false, true},
		{"Node_cyclic_list", NewStruct("Node"), true, false},
		{"CycA_nonowning", NewStruct("CycA"), false, true},
		{"MutA_indirect_owning", NewStruct("MutA"), true, false},
	}

	for _, tc := range cases {
		if got := r.IsOwning(tc.typ); got != tc.wantOwning {
			t.Errorf("IsOwning(%s) = %v, want %v", tc.name, got, tc.wantOwning)
		}
		if got := r.UsesAllocType(tc.typ); got != tc.wantOwning {
			t.Errorf("UsesAllocType(%s) = %v, want %v", tc.name, got, tc.wantOwning)
		}
		if got := r.IsCopy(tc.typ); got != tc.wantCopy {
			t.Errorf("IsCopy(%s) = %v, want %v", tc.name, got, tc.wantCopy)
		}
	}

	// Nil registry must work cleanly.
	var nilReg *Registry
	if !nilReg.IsOwning(TypeString) || !nilReg.IsOwning(NewList(TypeI64)) || !nilReg.IsOwning(TypeArena) {
		t.Error("nil registry should report List, String, Arena as owning")
	}
	if nilReg.IsOwning(TypeI64) || nilReg.IsOwning(NewStruct("Node")) {
		t.Error("nil registry should report primitives and unresolved structs as non-owning")
	}
	if !nilReg.IsCopy(TypeI64) || nilReg.IsCopy(TypeString) || nilReg.IsCopy(TypeVoid) {
		t.Error("nil registry IsCopy mismatch")
	}
}

func TestV03ListBreaksByValueCycle(t *testing.T) {
	r := NewRegistry()
	r.DefineStruct(&StructDef{
		Name: "Node",
		Fields: []StructField{
			{Name: "value", Type: TypeI64},
			{Name: "kids", Type: NewList(NewStruct("Node"))},
		},
	})
	r.DefineStruct(&StructDef{
		Name:   "Tree",
		Fields: []StructField{{Name: "root", Type: NewStruct("Node")}},
	})

	if cycles := r.DetectCycles(); len(cycles) != 0 {
		t.Fatalf("expected no by-value cycles with List<Node>, got %v", cycles)
	}
	order, ok := r.TopoOrder()
	if !ok {
		t.Fatal("TopoOrder returned ok=false for struct Node { kids: List<Node> }")
	}
	if len(order) != 2 {
		t.Fatalf("TopoOrder returned %d decls, want 2", len(order))
	}
	pos := make(map[string]int, len(order))
	for i, d := range order {
		pos[d.Struct.Name] = i
	}
	if pos["Node"] >= pos["Tree"] {
		t.Errorf("expected Node (pos %d) before Tree (pos %d)", pos["Node"], pos["Tree"])
	}
}

func TestV03EqualityAndSliceBan(t *testing.T) {
	r := NewRegistry()
	if !r.IsEqualityComparable(TypeString) {
		t.Error("IsEqualityComparable(TypeString) = false, want true")
	}
	if r.IsEqualityComparable(TypeArena) {
		t.Error("IsEqualityComparable(TypeArena) = true, want false")
	}
	if r.IsEqualityComparable(NewList(TypeI64)) {
		t.Error("IsEqualityComparable(List<i64>) = true, want false")
	}
	if !NewList(NewSlice(TypeI32)).ContainsSlice() {
		t.Error("NewList(NewSlice(TypeI32)).ContainsSlice() = false, want true")
	}
	if !r.TypeContainsSlice(NewList(NewSlice(TypeI32))) {
		t.Error("Registry.TypeContainsSlice(List<[]i32>) = false, want true")
	}
	if NewList(TypeI32).ContainsSlice() {
		t.Error("NewList(TypeI32).ContainsSlice() = true, want false")
	}
	if r.TypeContainsSlice(NewList(TypeI32)) {
		t.Error("Registry.TypeContainsSlice(List<i32>) = true, want false")
	}
}
