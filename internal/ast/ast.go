// Package ast defines the Abstract Syntax Tree node types for Kora v0.1.
package ast

import (
	"kora/internal/diag"
	"kora/internal/lexer"
)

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

// Program is the root AST node representing a parsed Kora source file.
type Program struct {
	Funcs []*FuncDecl
}

// Param represents a single function parameter (name: TypeName).
type Param struct {
	Name     string
	TypeName string
	Span     diag.Span
}

// NodeSpan returns the parameter's source span.
func (p Param) NodeSpan() diag.Span { return p.Span }

// FuncDecl represents a top-level function declaration.
// An empty ReturnType denotes an implicit void return type.
type FuncDecl struct {
	Name       string
	Params     []Param
	ReturnType string
	Body       *BlockStmt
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

// LetStmt represents a variable binding: let [mut] name [: type] = init.
type LetStmt struct {
	Name     string
	TypeName string
	Mutable  bool
	Init     Expr
	Span     diag.Span
}

func (s *LetStmt) NodeSpan() diag.Span { return s.Span }
func (s *LetStmt) stmtNode()           {}

// AssignStmt represents variable reassignment: name = value.
type AssignStmt struct {
	Name  string
	Value Expr
	Span  diag.Span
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

// IntLit represents an integer literal preserving its raw digit lexeme.
// Unary '-' directly on an integer literal sets Negated=true so values like
// INT64_MIN (-9223372036854775808) remain representable without overflow.
type IntLit struct {
	Raw     string
	Negated bool
	Span    diag.Span
}

func (e *IntLit) NodeSpan() diag.Span { return e.Span }
func (e *IntLit) exprNode()           {}

// FloatLit represents a floating-point literal.
type FloatLit struct {
	Value float64
	Raw   string
	Span  diag.Span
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

// UnaryExpr represents a prefix unary expression (- or not).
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

// CastExpr represents a type cast expression: value as TargetType.
type CastExpr struct {
	Value      Expr
	TargetType string
	Span       diag.Span
}

func (e *CastExpr) NodeSpan() diag.Span { return e.Span }
func (e *CastExpr) exprNode()           {}

// CallExpr represents a function call expression: callee(args...).
type CallExpr struct {
	Callee string
	Args   []Expr
	Span   diag.Span
}

func (e *CallExpr) NodeSpan() diag.Span { return e.Span }
func (e *CallExpr) exprNode()           {}
