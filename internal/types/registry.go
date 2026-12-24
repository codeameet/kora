package types

// StructField describes a single named field of a struct definition.
type StructField struct {
	Name string
	Type *Type
}

// StructDef describes a user-defined struct type.
type StructDef struct {
	Name   string
	Fields []StructField
}

// Field looks up a field by name on the struct definition.
func (d *StructDef) Field(name string) (StructField, bool) {
	if d == nil {
		return StructField{}, false
	}
	for _, f := range d.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return StructField{}, false
}

// EnumVariant describes a single variant of an enum definition.
// Payload is nil for unit variants.
type EnumVariant struct {
	Name    string
	Tag     int32
	Payload *Type
}

// EnumDef describes a user-defined tagged enum type.
type EnumDef struct {
	Name     string
	Variants []EnumVariant
}

// Variant looks up a variant by name on the enum definition.
func (d *EnumDef) Variant(name string) (EnumVariant, bool) {
	if d == nil {
		return EnumVariant{}, false
	}
	for _, v := range d.Variants {
		if v.Name == name {
			return v, true
		}
	}
	return EnumVariant{}, false
}

// IsUnitOnly reports whether every variant of the enum carries no payload.
func (d *EnumDef) IsUnitOnly() bool {
	if d == nil {
		return false
	}
	for _, v := range d.Variants {
		if v.Payload != nil {
			return false
		}
	}
	return true
}

// TypeDecl is a tagged wrapper for a registered struct or enum definition.
type TypeDecl struct {
	Kind   Kind
	Struct *StructDef
	Enum   *EnumDef
}

// Registry stores named struct and enum definitions in a shared namespace.
type Registry struct {
	structs map[string]*StructDef
	enums   map[string]*EnumDef
	order   []string
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{
		structs: make(map[string]*StructDef),
		enums:   make(map[string]*EnumDef),
	}
}

// DefineStruct registers def if its name is non-empty and not already defined
// as either a struct or an enum.
func (r *Registry) DefineStruct(def *StructDef) bool {
	if r == nil || def == nil || def.Name == "" {
		return false
	}
	if r.isDefined(def.Name) {
		return false
	}
	r.structs[def.Name] = def
	r.order = append(r.order, def.Name)
	return true
}

// DefineEnum registers def if its name is non-empty and not already defined
// as either a struct or an enum.
func (r *Registry) DefineEnum(def *EnumDef) bool {
	if r == nil || def == nil || def.Name == "" {
		return false
	}
	if r.isDefined(def.Name) {
		return false
	}
	r.enums[def.Name] = def
	r.order = append(r.order, def.Name)
	return true
}

// LookupStruct returns the struct definition with the given name, if present.
func (r *Registry) LookupStruct(name string) (*StructDef, bool) {
	if r == nil {
		return nil, false
	}
	def, ok := r.structs[name]
	return def, ok
}

// LookupEnum returns the enum definition with the given name, if present.
func (r *Registry) LookupEnum(name string) (*EnumDef, bool) {
	if r == nil {
		return nil, false
	}
	def, ok := r.enums[name]
	return def, ok
}

func (r *Registry) isDefined(name string) bool {
	if _, ok := r.structs[name]; ok {
		return true
	}
	if _, ok := r.enums[name]; ok {
		return true
	}
	return false
}

// TypeContainsSlice reports whether t directly or transitively contains a Slice
// through Array, List, Result, Struct fields, or Enum variant payloads. Cycles
// are handled safely.
func (r *Registry) TypeContainsSlice(t *Type) bool {
	visited := make(map[string]bool)
	return r.containsSlice(t, visited)
}

func (r *Registry) containsSlice(t *Type, visited map[string]bool) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case Slice:
		return true
	case Array, List, Deque, Tensor:
		return r.containsSlice(t.Elem, visited)
	case Map:
		return r.containsSlice(t.KeyType, visited) || r.containsSlice(t.ValType, visited)
	case Result:
		return r.containsSlice(t.Ok, visited) || r.containsSlice(t.Err, visited)
	case Struct:
		if r == nil || visited[t.Name] {
			return false
		}
		def, ok := r.structs[t.Name]
		if !ok {
			return false
		}
		visited[t.Name] = true
		for _, f := range def.Fields {
			if r.containsSlice(f.Type, visited) {
				return true
			}
		}
		return false
	case Enum:
		if r == nil || visited[t.Name] {
			return false
		}
		def, ok := r.enums[t.Name]
		if !ok {
			return false
		}
		visited[t.Name] = true
		for _, v := range def.Variants {
			if v.Payload != nil && r.containsSlice(v.Payload, visited) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// IsOwning reports whether t is or transitively contains an owning/dynamic type
// (List, String, or Arena) through Array, Result, Struct fields, or Enum
// variant payloads. Cycles are handled safely. A nil registry is handled cleanly.
func (r *Registry) IsOwning(t *Type) bool {
	visited := make(map[string]bool)
	return r.isOwning(t, visited)
}

func (r *Registry) isOwning(t *Type, visited map[string]bool) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case List, Deque, Map, Tensor, String, Arena, Task:
		return true
	case Array:
		return r.isOwning(t.Elem, visited)
	case Result:
		return r.isOwning(t.Ok, visited) || r.isOwning(t.Err, visited)
	case Struct:
		if r == nil || visited[t.Name] {
			return false
		}
		def, ok := r.structs[t.Name]
		if !ok {
			return false
		}
		visited[t.Name] = true
		for _, f := range def.Fields {
			if r.isOwning(f.Type, visited) {
				return true
			}
		}
		return false
	case Enum:
		if r == nil || visited[t.Name] {
			return false
		}
		def, ok := r.enums[t.Name]
		if !ok {
			return false
		}
		visited[t.Name] = true
		for _, v := range def.Variants {
			if v.Payload != nil && r.isOwning(v.Payload, visited) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// IsCopy reports whether values of type t are trivially copyable (non-owning).
// nil, Unknown, Void, and Never return false.
func (r *Registry) IsCopy(t *Type) bool {
	return t != nil && t.Kind != Unknown && t.Kind != Void && t.Kind != Never && !r.IsOwning(t)
}

// UsesAllocType reports whether t directly or transitively contains List,
// String, or Arena. It is equivalent to IsOwning.
func (r *Registry) UsesAllocType(t *Type) bool {
	return r.IsOwning(t)
}

// IsEqualityComparable reports whether values of type t support equality comparison.
// All primitive types except Void, Never, and Unknown are comparable, as are
// String and unit-only enums. Structs, arrays, slices, lists, arenas, payload
// enums, and Results are not.
func (r *Registry) IsEqualityComparable(t *Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case I8, I16, I32, I64, U8, U16, U32, U64, F32, F64, Bool, Str, String:
		return true
	case Enum:
		if r == nil {
			return false
		}
		def, ok := r.enums[t.Name]
		return ok && def.IsUnitOnly()
	default:
		return false
	}
}

// byValueDeps returns deduplicated names of defined struct/enum types contained
// by value inside name. Array and Result preserve by-value containment; Slice
// and List do not.
func (r *Registry) byValueDeps(name string) []string {
	var raw []string
	if def, ok := r.structs[name]; ok {
		for _, f := range def.Fields {
			r.collectByValueDeps(f.Type, &raw)
		}
	} else if def, ok := r.enums[name]; ok {
		for _, v := range def.Variants {
			if v.Payload != nil {
				r.collectByValueDeps(v.Payload, &raw)
			}
		}
	}
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	deps := make([]string, 0, len(raw))
	for _, d := range raw {
		if !seen[d] {
			seen[d] = true
			deps = append(deps, d)
		}
	}
	return deps
}

func (r *Registry) collectByValueDeps(t *Type, out *[]string) {
	if t == nil {
		return
	}
	switch t.Kind {
	case Struct, Enum:
		if r.isDefined(t.Name) {
			*out = append(*out, t.Name)
		}
	case Array:
		r.collectByValueDeps(t.Elem, out)
	case Result:
		r.collectByValueDeps(t.Ok, out)
		r.collectByValueDeps(t.Err, out)
	case Slice, List:
		// Slices and Lists hold heap/fat pointers and do not embed their element by value.
	}
}

const (
	colorUnvisited = 0
	colorVisiting  = 1
	colorDone      = 2
)

// DetectCycles returns all cycles of by-value struct/enum definitions found by
// depth-first traversal. Each cycle starts and ends with the repeated type name
// (e.g. ["A", "A"] or ["A", "B", "A"]).
func (r *Registry) DetectCycles() [][]string {
	if r == nil {
		return nil
	}
	color := make(map[string]int, len(r.order))
	stackIdx := make(map[string]int)
	var stack []string
	var cycles [][]string

	var dfs func(name string)
	dfs = func(name string) {
		color[name] = colorVisiting
		stackIdx[name] = len(stack)
		stack = append(stack, name)

		for _, dep := range r.byValueDeps(name) {
			switch color[dep] {
			case colorUnvisited:
				dfs(dep)
			case colorVisiting:
				idx := stackIdx[dep]
				cyc := make([]string, len(stack)-idx+1)
				copy(cyc, stack[idx:])
				cyc[len(cyc)-1] = dep
				cycles = append(cycles, cyc)
			}
		}

		stack = stack[:len(stack)-1]
		delete(stackIdx, name)
		color[name] = colorDone
	}

	for _, name := range r.order {
		if color[name] == colorUnvisited {
			dfs(name)
		}
	}
	return cycles
}

// TopoOrder returns all registered struct and enum definitions in
// dependency-first order so every field or variant payload type appears before
// its owner. Returns (nil, false) if any by-value cycle exists.
func (r *Registry) TopoOrder() ([]TypeDecl, bool) {
	if r == nil {
		return nil, true
	}
	color := make(map[string]int, len(r.order))
	out := make([]TypeDecl, 0, len(r.order))

	var visit func(name string) bool
	visit = func(name string) bool {
		switch color[name] {
		case colorVisiting:
			return false
		case colorDone:
			return true
		}
		color[name] = colorVisiting
		for _, dep := range r.byValueDeps(name) {
			if !visit(dep) {
				return false
			}
		}
		color[name] = colorDone
		if def, ok := r.structs[name]; ok {
			out = append(out, TypeDecl{Kind: Struct, Struct: def})
		} else if def, ok := r.enums[name]; ok {
			out = append(out, TypeDecl{Kind: Enum, Enum: def})
		}
		return true
	}

	for _, name := range r.order {
		if color[name] == colorUnvisited {
			if !visit(name) {
				return nil, false
			}
		}
	}
	return out, true
}
