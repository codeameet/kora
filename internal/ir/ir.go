// Package ir defines Kora's language-neutral typed intermediate representation.
// It is designed as the permanent host for future ownership/borrow modes
// (PassRead, PassMut, PassTake), drop insertion, @no_heap checks, and multiple
// backends (C11, LLVM/MLIR).
package ir

import (
	"kora/internal/diag"
	"kora/internal/types"
)

// PassMode specifies how a parameter is passed to a function.
// In v0.2, `mut xs: []T` slice parameters use PassMut; all others use PassRead.
type PassMode int

const (
	PassRead PassMode = iota
	PassMut
	PassTake
)

var passModeNames = [...]string{
	PassRead: "read",
	PassMut:  "mut",
	PassTake: "take",
}

// String returns the textual name of the pass mode.
func (m PassMode) String() string {
	if int(m) >= 0 && int(m) < len(passModeNames) {
		return passModeNames[m]
	}
	return "unknown"
}

// TempID uniquely identifies a parameter or local variable/temporary inside a Function.
// Valid IDs start at 1; 0 denotes an unset TempID.
type TempID int

// Local represents a function-scoped local variable or compiler temporary.
type Local struct {
	ID      TempID
	Name    string
	Type    *types.Type
	Mutable bool
}

// Param represents a function parameter with its ownership PassMode.
type Param struct {
	ID   TempID
	Name string
	Type *types.Type
	Mode PassMode
}

// PlaceStepKind identifies a single projection step in a Place path.
type PlaceStepKind int

const (
	StepField PlaceStepKind = iota
	StepIndex
)

var placeStepKindNames = [...]string{
	StepField: "field",
	StepIndex: "index",
}

// String returns the textual name of the place step kind.
func (k PlaceStepKind) String() string {
	if int(k) >= 0 && int(k) < len(placeStepKindNames) {
		return placeStepKindNames[k]
	}
	return "unknown"
}

// PlaceStep is a single field or index projection off a Place root.
type PlaceStep struct {
	Kind  PlaceStepKind
	Field string // for StepField
	Index TempID // for StepIndex (i64 temp)
}

// Place identifies an addressable storage location (root param/local plus
// zero or more field/index projection steps).
type Place struct {
	Root  TempID
	Steps []PlaceStep
}

// Op identifies the operation performed by a Value expression.
type Op int

const (
	OpAdd Op = iota
	OpSub
	OpMul
	OpDiv
	OpMod
	OpNeg
	OpNot
	OpEq
	OpNe
	OpLt
	OpLe
	OpGt
	OpGe
	OpAnd
	OpOr
	OpCast
	OpConstInt
	OpConstFloat
	OpConstBool
	OpConstStr
	OpCopy
	OpCall
	OpPrint
	OpPrintln
	OpStructLit
	OpArrayLit
	OpArrayRepeat
	OpSliceFromArr
	OpSliceFromSlice
	OpFieldGet
	OpIndexGet
	OpLen
	OpEnumLit
	OpResultOk
	OpResultErr
	OpTag
	OpPayload
)

var opNames = [...]string{
	OpAdd:            "add",
	OpSub:            "sub",
	OpMul:            "mul",
	OpDiv:            "div",
	OpMod:            "mod",
	OpNeg:            "neg",
	OpNot:            "not",
	OpEq:             "eq",
	OpNe:             "ne",
	OpLt:             "lt",
	OpLe:             "le",
	OpGt:             "gt",
	OpGe:             "ge",
	OpAnd:            "and",
	OpOr:             "or",
	OpCast:           "cast",
	OpConstInt:       "const_int",
	OpConstFloat:     "const_float",
	OpConstBool:      "const_bool",
	OpConstStr:       "const_str",
	OpCopy:           "copy",
	OpCall:           "call",
	OpPrint:          "print",
	OpPrintln:        "println",
	OpStructLit:      "struct_lit",
	OpArrayLit:       "array_lit",
	OpArrayRepeat:    "array_repeat",
	OpSliceFromArr:   "slice_from_arr",
	OpSliceFromSlice: "slice_from_slice",
	OpFieldGet:       "field_get",
	OpIndexGet:       "index_get",
	OpLen:            "len",
	OpEnumLit:        "enum_lit",
	OpResultOk:       "result_ok",
	OpResultErr:      "result_err",
	OpTag:            "tag",
	OpPayload:        "payload",
}

// String returns a human-readable name for the IR op.
func (o Op) String() string {
	if int(o) >= 0 && int(o) < len(opNames) {
		return opNames[o]
	}
	return "unknown"
}

// Value represents a flat, typed IR value expression.
type Value struct {
	Op         Op
	Type       *types.Type
	Left       TempID
	Right      TempID
	IntVal     int64
	UintVal    uint64
	FloatVal   float64
	BoolVal    bool
	StrVal     string
	Callee     string
	Args       []TempID
	SrcType    *types.Type
	FieldName  string   // OpFieldGet
	FieldNames []string // OpStructLit (matching Args order)
	Tag        int32    // OpEnumLit, OpPayload
	HasPayload bool     // OpEnumLit
	HasBounds  bool     // OpSliceFromArr, OpSliceFromSlice (Args = [startT, endT])
	HasPlace   bool     // OpSliceFromArr (true when SrcPlace holds addressable array storage)
	SrcPlace   Place    // OpSliceFromArr source storage when HasPlace is true
}

// Stmt is implemented by every IR statement node.
type Stmt interface {
	stmtNode()
	NodeSpan() diag.Span
}

// Block holds a sequential list of IR statements.
type Block struct {
	Stmts []Stmt
	Span  diag.Span
}

func (b *Block) stmtNode()           {}
func (b *Block) NodeSpan() diag.Span { return b.Span }

// AssignStmt assigns the result of Value to Target.
type AssignStmt struct {
	Target TempID
	Value  Value
	Span   diag.Span
}

func (s *AssignStmt) stmtNode()           {}
func (s *AssignStmt) NodeSpan() diag.Span { return s.Span }

// AssignPlaceStmt writes Value into the addressable storage at Target.
type AssignPlaceStmt struct {
	Target Place
	Value  TempID
	Span   diag.Span
}

func (s *AssignPlaceStmt) stmtNode()           {}
func (s *AssignPlaceStmt) NodeSpan() diag.Span { return s.Span }

// IfStmt branches on Cond. Else may be nil.
type IfStmt struct {
	Cond TempID
	Then *Block
	Else *Block
	Span diag.Span
}

func (s *IfStmt) stmtNode()           {}
func (s *IfStmt) NodeSpan() diag.Span { return s.Span }

// WhileStmt executes CondBlock at the top of each iteration to compute Cond,
// and executes Body while Cond is true. Continue jumps back to CondBlock.
type WhileStmt struct {
	CondBlock *Block
	Cond      TempID
	Body      *Block
	Span      diag.Span
}

func (s *WhileStmt) stmtNode()           {}
func (s *WhileStmt) NodeSpan() diag.Span { return s.Span }

// BreakStmt exits the innermost enclosing WhileStmt.
type BreakStmt struct {
	Span diag.Span
}

func (s *BreakStmt) stmtNode()           {}
func (s *BreakStmt) NodeSpan() diag.Span { return s.Span }

// ContinueStmt jumps to the top (CondBlock) of the innermost enclosing WhileStmt.
type ContinueStmt struct {
	Span diag.Span
}

func (s *ContinueStmt) stmtNode()           {}
func (s *ContinueStmt) NodeSpan() diag.Span { return s.Span }

// ReturnStmt returns from the current function, optionally with Value.
type ReturnStmt struct {
	HasValue bool
	Value    TempID
	Span     diag.Span
}

func (s *ReturnStmt) stmtNode()           {}
func (s *ReturnStmt) NodeSpan() diag.Span { return s.Span }

// CallStmt executes a call (void function, print, println, or discarded value).
type CallStmt struct {
	Value Value
	Span  diag.Span
}

func (s *CallStmt) stmtNode()           {}
func (s *CallStmt) NodeSpan() diag.Span { return s.Span }

// Function is a lowered function definition with all locals registered flat.
type Function struct {
	Name   string
	Params []Param
	Locals []Local
	Return *types.Type
	Body   *Block
	Span   diag.Span
}

// Module is the top-level lowered IR program.
type Module struct {
	Registry *types.Registry
	Funcs    []*Function
}
