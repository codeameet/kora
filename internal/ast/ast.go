// Package ast defines the Abstract Syntax Tree node types for Kora v0.4.
package ast

import (
	"strconv"
	"strings"

	"kora/internal/diag"
	"kora/internal/lexer"
)

// ParseIntRaw parses a raw integer literal lexeme (as stored in IntLit.Raw,
// ArrayType.LenRaw, or ArrayRepeatLit.CountRaw) into a uint64.
//
// Underscore separators are stripped before parsing. Literals prefixed with
// 0x/0X are parsed as base 16 and 0b/0B as base 2; all other literals are
// parsed strictly as base 10 (never octal).
func ParseIntRaw(raw string) (uint64, error) {
	cleaned := strings.ReplaceAll(raw, "_", "")
	if cleaned == "" {
		return 0, strconv.ErrSyntax
	}
	base := 10
	digits := cleaned
	if len(cleaned) >= 2 && cleaned[0] == '0' {
		switch cleaned[1] {
		case 'x', 'X':
			base = 16
			digits = cleaned[2:]
		case 'b', 'B':
			base = 2
			digits = cleaned[2:]
		}
	}
	if digits == "" {
		return 0, strconv.ErrSyntax
	}
	return strconv.ParseUint(digits, base, 64)
}

// Node is implemented by every AST node and exposes its exact source span.
type Node interface {
	NodeSpan() diag.Span
}

// Stmt is implemented by all statement nodes.
type Stmt interface {
	Node
	stmtNode()
}

// Expr is implemented by all expression nodes.
type Expr interface {
	Node
	exprNode()
}

// TypeExpr is implemented by all type annotation nodes.
type TypeExpr interface {
	Node
	typeExprNode()
}

// Program is the root AST node representing a parsed Kora source file.
type Program struct {
	Imports []*ImportDecl
	Structs []*StructDecl
	Enums   []*EnumDecl
	Externs []*ExternFuncDecl
	Funcs   []*FuncDecl
}

// ImportDecl represents a top-level import declaration:
// import "path/to/mod" [as alias].
type ImportDecl struct {
	Path  string
	Alias string
	Span  diag.Span
}

// NodeSpan returns the import declaration's source span.
func (d *ImportDecl) NodeSpan() diag.Span { return d.Span }

// --- Type Expressions ---

// NamedType represents a named scalar, struct, or enum type (e.g., i32, f64, bool, str, Cmd, or mod.Cmd).
type NamedType struct {
	Module string
	Name   string
	Span   diag.Span
}

func (t *NamedType) NodeSpan() diag.Span { return t.Span }
func (t *NamedType) typeExprNode()       {}

// ArrayType represents a fixed-size array type: [T; N].
type ArrayType struct {
	Elem   TypeExpr
	LenRaw string
	Span   diag.Span
}

func (t *ArrayType) NodeSpan() diag.Span { return t.Span }
func (t *ArrayType) typeExprNode()       {}

// SliceType represents a slice type: []T.
type SliceType struct {
	Elem TypeExpr
	Span diag.Span
}

func (t *SliceType) NodeSpan() diag.Span { return t.Span }
func (t *SliceType) typeExprNode()       {}

// ResultType represents a Result<T, E> type.
type ResultType struct {
	Ok   TypeExpr
	Err  TypeExpr
	Span diag.Span
}

func (t *ResultType) NodeSpan() diag.Span { return t.Span }
func (t *ResultType) typeExprNode()       {}

// ListType represents a dynamic list type: List<T>.
type ListType struct {
	Elem TypeExpr
	Span diag.Span
}

func (t *ListType) NodeSpan() diag.Span { return t.Span }
func (t *ListType) typeExprNode()       {}

// TaskType represents an owning thread handle type: Task<T>.
type TaskType struct {
	Elem TypeExpr
	Span diag.Span
}

func (t *TaskType) NodeSpan() diag.Span { return t.Span }
func (t *TaskType) typeExprNode()       {}

// DequeType represents a dynamic ring-buffer deque type: Deque<T>.
type DequeType struct {
	Elem TypeExpr
	Span diag.Span
}

func (t *DequeType) NodeSpan() diag.Span { return t.Span }
func (t *DequeType) typeExprNode()       {}

// MapType represents a dynamic hash map type: Map<K, V>.
type MapType struct {
	Key  TypeExpr
	Val  TypeExpr
	Span diag.Span
}

func (t *MapType) NodeSpan() diag.Span { return t.Span }
func (t *MapType) typeExprNode()       {}

// TensorType represents a dense owning 2D/1D numeric tensor type: Tensor<T>.
type TensorType struct {
	Elem TypeExpr
	Span diag.Span
}

func (t *TensorType) NodeSpan() diag.Span { return t.Span }
func (t *TensorType) typeExprNode()       {}

// --- Top-Level Declarations ---

// StructField represents a single field declaration inside a struct.
type StructField struct {
	Name string
	Type TypeExpr
	Span diag.Span
}

// NodeSpan returns the field's source span.
func (f StructField) NodeSpan() diag.Span { return f.Span }

// StructDecl represents a top-level struct declaration.
type StructDecl struct {
	Pub    bool
	Name   string
	Fields []StructField
	Span   diag.Span
}

// NodeSpan returns the struct declaration's source span.
func (d *StructDecl) NodeSpan() diag.Span { return d.Span }

// EnumVariant represents a single variant declaration inside an enum.
// Payload is nil for a unit variant.
type EnumVariant struct {
	Name    string
	Payload TypeExpr
	Span    diag.Span
}

// NodeSpan returns the variant's source span.
func (v EnumVariant) NodeSpan() diag.Span { return v.Span }

// EnumDecl represents a top-level enum declaration.
type EnumDecl struct {
	Pub      bool
	Name     string
	Variants []EnumVariant
	Span     diag.Span
}

// NodeSpan returns the enum declaration's source span.
func (d *EnumDecl) NodeSpan() diag.Span { return d.Span }

// PassMode identifies how a function parameter is passed/owned.
type PassMode int

const (
	PassRead PassMode = iota
	PassMut
	PassTake
)

// String returns a human-readable name for the parameter passing mode.
func (m PassMode) String() string {
	switch m {
	case PassRead:
		return "read"
	case PassMut:
		return "mut"
	case PassTake:
		return "take"
	default:
		return "unknown"
	}
}

// Param represents a single function parameter ([mut | take] name: Type).
// Mutable is kept in sync with Mode == PassMut.
type Param struct {
	Name    string
	Type    TypeExpr
	Mode    PassMode
	Mutable bool
	Span    diag.Span
}

// NodeSpan returns the parameter's source span.
func (p Param) NodeSpan() diag.Span { return p.Span }

// Attr represents a declaration attribute such as @no_heap.
type Attr struct {
	Name string
	Span diag.Span
}

// NodeSpan returns the attribute's source span.
func (a Attr) NodeSpan() diag.Span { return a.Span }

// ExternFuncDecl represents a top-level foreign function declaration:
// [@no_heap] [pub] extern fn name(params...) [-> ReturnType].
type ExternFuncDecl struct {
	Pub        bool
	Name       string
	Params     []Param
	ReturnType TypeExpr
	Attrs      []Attr
	NoHeap     bool
	AttrSpan   diag.Span
	Span       diag.Span
}

// NodeSpan returns the extern function declaration's source span.
func (d *ExternFuncDecl) NodeSpan() diag.Span { return d.Span }

// FuncDecl represents a top-level function declaration.
// A nil ReturnType denotes an implicit void return type.
type FuncDecl struct {
	Pub        bool
	Name       string
	Params     []Param
	ReturnType TypeExpr
	Requires   []Expr
	Ensures    []Expr
	Body       *BlockStmt
	Attrs      []Attr
	NoHeap     bool
	IsTest     bool
	IsKernel   bool
	AttrSpan   diag.Span
	Span       diag.Span
}

// NodeSpan returns the function declaration's source span.
func (d *FuncDecl) NodeSpan() diag.Span { return d.Span }

// --- Statements ---

// BlockStmt represents a brace-delimited sequence of statements.
type BlockStmt struct {
	Stmts []Stmt
	Span  diag.Span
}

func (s *BlockStmt) NodeSpan() diag.Span { return s.Span }
func (s *BlockStmt) stmtNode()           {}

// LetStmt represents a variable binding: let [mut] name [: Type] = init.
// Type is nil when omitted.
type LetStmt struct {
	Name    string
	Type    TypeExpr
	Mutable bool
	Init    Expr
	Span    diag.Span
}

func (s *LetStmt) NodeSpan() diag.Span { return s.Span }
func (s *LetStmt) stmtNode()           {}

// AssignStmt represents assignment to an lvalue: target = value.
// Target holds *IdentExpr, *FieldExpr, or *IndexExpr.
type AssignStmt struct {
	Target Expr
	Value  Expr
	Span   diag.Span
}

func (s *AssignStmt) NodeSpan() diag.Span { return s.Span }
func (s *AssignStmt) stmtNode()           {}

// IfStmt represents an if / else if / else statement.
// Else is *BlockStmt, *IfStmt, or nil.
type IfStmt struct {
	Cond Expr
	Then *BlockStmt
	Else Stmt
	Span diag.Span
}

func (s *IfStmt) NodeSpan() diag.Span { return s.Span }
func (s *IfStmt) stmtNode()           {}

// WhileStmt represents a while loop: while cond { body }.
type WhileStmt struct {
	Cond Expr
	Body *BlockStmt
	Span diag.Span
}

func (s *WhileStmt) NodeSpan() diag.Span { return s.Span }
func (s *WhileStmt) stmtNode()           {}

// ForStmt represents a range-based for loop: for var in start..end { body }.
type ForStmt struct {
	Var   string
	Start Expr
	End   Expr
	Body  *BlockStmt
	Span  diag.Span
}

func (s *ForStmt) NodeSpan() diag.Span { return s.Span }
func (s *ForStmt) stmtNode()           {}

// ArenaStmt represents an arena block statement: arena pool { body }.
type ArenaStmt struct {
	Pool Expr
	Body *BlockStmt
	Span diag.Span
}

func (s *ArenaStmt) NodeSpan() diag.Span { return s.Span }
func (s *ArenaStmt) stmtNode()           {}

// ReturnStmt represents a return statement. Value is nil for a bare return.
type ReturnStmt struct {
	Value Expr
	Span  diag.Span
}

func (s *ReturnStmt) NodeSpan() diag.Span { return s.Span }
func (s *ReturnStmt) stmtNode()           {}

// BreakStmt represents a break statement.
type BreakStmt struct {
	Span diag.Span
}

func (s *BreakStmt) NodeSpan() diag.Span { return s.Span }
func (s *BreakStmt) stmtNode()           {}

// ContinueStmt represents a continue statement.
type ContinueStmt struct {
	Span diag.Span
}

func (s *ContinueStmt) NodeSpan() diag.Span { return s.Span }
func (s *ContinueStmt) stmtNode()           {}

// ExprStmt represents an expression evaluated as a statement.
type ExprStmt struct {
	Value Expr
	Span  diag.Span
}

func (s *ExprStmt) NodeSpan() diag.Span { return s.Span }
func (s *ExprStmt) stmtNode()           {}

// --- Expressions ---

// IntLit represents an integer literal preserving its raw digit lexeme and
// optional type suffix (e.g., "i8", "u32").
// Unary '-' directly on an integer literal sets Negated=true so values like
// INT64_MIN (-9223372036854775808) and INT8_MIN (-128i8) remain representable
// without overflow.
type IntLit struct {
	Raw     string
	Negated bool
	Suffix  string
	Span    diag.Span
}

func (e *IntLit) NodeSpan() diag.Span { return e.Span }
func (e *IntLit) exprNode()           {}

// FloatLit represents a floating-point literal with an optional suffix ("f32", "f64").
type FloatLit struct {
	Value  float64
	Raw    string
	Suffix string
	Span   diag.Span
}

func (e *FloatLit) NodeSpan() diag.Span { return e.Span }
func (e *FloatLit) exprNode()           {}

// BoolLit represents a boolean literal (true or false).
type BoolLit struct {
	Value bool
	Span  diag.Span
}

func (e *BoolLit) NodeSpan() diag.Span { return e.Span }
func (e *BoolLit) exprNode()           {}

// StringLit represents a decoded UTF-8 string literal (including '\x00' bytes).
type StringLit struct {
	Value string
	Span  diag.Span
}

func (e *StringLit) NodeSpan() diag.Span { return e.Span }
func (e *StringLit) exprNode()           {}

// IdentExpr represents an identifier reference.
type IdentExpr struct {
	Name string
	Span diag.Span
}

func (e *IdentExpr) NodeSpan() diag.Span { return e.Span }
func (e *IdentExpr) exprNode()           {}

// UnaryExpr represents a prefix unary expression (-, not, or ~).
type UnaryExpr struct {
	Op      lexer.Kind
	Operand Expr
	Span    diag.Span
}

func (e *UnaryExpr) NodeSpan() diag.Span { return e.Span }
func (e *UnaryExpr) exprNode()           {}

// BinaryExpr represents a binary operator expression.
type BinaryExpr struct {
	Op    lexer.Kind
	Left  Expr
	Right Expr
	Span  diag.Span
}

func (e *BinaryExpr) NodeSpan() diag.Span { return e.Span }
func (e *BinaryExpr) exprNode()           {}

// CastExpr represents a type cast expression: value as Target.
type CastExpr struct {
	Value  Expr
	Target TypeExpr
	Span   diag.Span
}

func (e *CastExpr) NodeSpan() diag.Span { return e.Span }
func (e *CastExpr) exprNode()           {}

// CallExpr represents a plain function call expression: callee(args...) or mod.callee(args...).
// Also covers Result constructors Ok(x) and Err(e).
type CallExpr struct {
	Module string
	Callee string
	Args   []Expr
	Span   diag.Span
}

func (e *CallExpr) NodeSpan() diag.Span { return e.Span }
func (e *CallExpr) exprNode()           {}

// MemberCallExpr represents a dotted call expression: object.name(args...).
// Primarily used for enum variant constructors like SensorState.Reading(3.3);
// invalid method calls are diagnosed by the checker.
type MemberCallExpr struct {
	Object Expr
	Name   string
	Args   []Expr
	Span   diag.Span
}

func (e *MemberCallExpr) NodeSpan() diag.Span { return e.Span }
func (e *MemberCallExpr) exprNode()           {}

// StructLitField represents a single field initializer in a struct literal.
type StructLitField struct {
	Name  string
	Value Expr
	Span  diag.Span
}

// NodeSpan returns the field initializer's source span.
func (f StructLitField) NodeSpan() diag.Span { return f.Span }

// StructLit represents a struct literal expression: TypeName { field: value, ... } or mod.TypeName { ... }.
type StructLit struct {
	Module   string
	TypeName string
	Fields   []StructLitField
	Span     diag.Span
}

func (e *StructLit) NodeSpan() diag.Span { return e.Span }
func (e *StructLit) exprNode()           {}

// FieldExpr represents a field access expression: object.field.
// Covers struct fields (cmd.torque), slice/array length (a.len), and unit enum
// variants (SensorState.Idle); the checker disambiguates.
type FieldExpr struct {
	Object Expr
	Field  string
	Span   diag.Span
}

func (e *FieldExpr) NodeSpan() diag.Span { return e.Span }
func (e *FieldExpr) exprNode()           {}

// IndexExpr represents an indexing expression: object[index].
type IndexExpr struct {
	Object Expr
	Index  Expr
	Span   diag.Span
}

func (e *IndexExpr) NodeSpan() diag.Span { return e.Span }
func (e *IndexExpr) exprNode()           {}

// SliceExpr represents a slice expression: object[..] or object[start..end].
// Start and End are both nil for a full slice (object[..]).
type SliceExpr struct {
	Object Expr
	Start  Expr
	End    Expr
	Span   diag.Span
}

func (e *SliceExpr) NodeSpan() diag.Span { return e.Span }
func (e *SliceExpr) exprNode()           {}

// ArrayLit represents an array literal: [e1, e2, ...].
type ArrayLit struct {
	Elems []Expr
	Span  diag.Span
}

func (e *ArrayLit) NodeSpan() diag.Span { return e.Span }
func (e *ArrayLit) exprNode()           {}

// ArrayRepeatLit represents a repeat array literal: [value; count].
type ArrayRepeatLit struct {
	Value    Expr
	CountRaw string
	Span     diag.Span
}

func (e *ArrayRepeatLit) NodeSpan() diag.Span { return e.Span }
func (e *ArrayRepeatLit) exprNode()           {}

// ListNewExpr represents a dynamic list constructor expression: List<T>().
type ListNewExpr struct {
	Elem TypeExpr
	Span diag.Span
}

func (e *ListNewExpr) NodeSpan() diag.Span { return e.Span }
func (e *ListNewExpr) exprNode()           {}

// DequeNewExpr represents a dynamic deque constructor expression: Deque<T>().
type DequeNewExpr struct {
	Elem TypeExpr
	Span diag.Span
}

func (e *DequeNewExpr) NodeSpan() diag.Span { return e.Span }
func (e *DequeNewExpr) exprNode()           {}

// MapNewExpr represents a dynamic hash map constructor expression: Map<K, V>().
type MapNewExpr struct {
	Key  TypeExpr
	Val  TypeExpr
	Span diag.Span
}

func (e *MapNewExpr) NodeSpan() diag.Span { return e.Span }
func (e *MapNewExpr) exprNode()           {}

// TensorNewExpr represents a dense tensor constructor expression: Tensor<T>(rows, cols).
type TensorNewExpr struct {
	Elem TypeExpr
	Rows Expr
	Cols Expr
	Span diag.Span
}

func (e *TensorNewExpr) NodeSpan() diag.Span { return e.Span }
func (e *TensorNewExpr) exprNode()           {}

// TryExpr represents the error propagation postfix operator: expr?.
type TryExpr struct {
	Value Expr
	Span  diag.Span
}

func (e *TryExpr) NodeSpan() diag.Span { return e.Span }
func (e *TryExpr) exprNode()           {}

// SpawnExpr represents spawning an OS thread: spawn fn_name(args...).
type SpawnExpr struct {
	Call *CallExpr
	Span diag.Span
}

func (e *SpawnExpr) NodeSpan() diag.Span { return e.Span }
func (e *SpawnExpr) exprNode()           {}

// MatchPatternKind identifies the kind of pattern in a match arm.
type MatchPatternKind int

const (
	PatternWildcard MatchPatternKind = iota
	PatternBool
	PatternEnumVariant
	PatternResultOk
	PatternResultErr
)

// String returns a human-readable name for the pattern kind.
func (k MatchPatternKind) String() string {
	switch k {
	case PatternWildcard:
		return "wildcard"
	case PatternBool:
		return "bool"
	case PatternEnumVariant:
		return "enum_variant"
	case PatternResultOk:
		return "result_ok"
	case PatternResultErr:
		return "result_err"
	default:
		return "unknown"
	}
}

// MatchPattern represents a pattern on the left-hand side of a match arm.
// Binding is empty when no binding is present or when '_' is used.
type MatchPattern struct {
	Kind     MatchPatternKind
	Module   string
	EnumName string
	Variant  string
	BoolVal  bool
	Binding  string
	Span     diag.Span
}

// NodeSpan returns the pattern's source span.
func (p MatchPattern) NodeSpan() diag.Span { return p.Span }

// MatchArm represents a single arm of a match expression.
//   - Expression arm (pat => expr): Value != nil, Block == nil.
//   - Block arm (pat => { stmts; tail? }): Block != nil, Tail optional.
type MatchArm struct {
	Pattern MatchPattern
	Block   *BlockStmt
	Tail    Expr
	Value   Expr
	Span    diag.Span
}

// NodeSpan returns the match arm's source span.
func (a MatchArm) NodeSpan() diag.Span { return a.Span }

// MatchExpr represents a match expression: match subject { arm ... }.
// Usable as a statement via ExprStmt or as an expression.
type MatchExpr struct {
	Subject Expr
	Arms    []MatchArm
	Span    diag.Span
}

func (e *MatchExpr) NodeSpan() diag.Span { return e.Span }
func (e *MatchExpr) exprNode()           {}
