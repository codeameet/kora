// Package loader resolves local Kora module imports, checks visibility and
// cycles, and merges all imported modules into a single AST Program for
// whole-program checking, IR lowering, and C11 codegen.
package loader

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"kora/internal/ast"
	"kora/internal/diag"
	"kora/internal/parser"
)

// Options configures module resolution.
type Options struct {
	ProjectRoot string // optional directory containing kora.toml (enables <root>/src/<path>.kora fallback)
}

// LoadedModule represents a single parsed Kora source file inside a build graph.
type LoadedModule struct {
	ID      int
	Path    string
	Src     string
	Prog    *ast.Program
	IsEntry bool

	aliases map[string]*LoadedModule // local import alias -> target module
	exports map[string]bool          // exported top-level names (pub)
	locals  map[string]bool          // all local top-level names (fn, struct, enum)
	externs map[string]*ast.ExternFuncDecl
}

// Result holds the merged program and all loaded source texts (keyed by path).
type Result struct {
	Entry   *LoadedModule
	Modules []*LoadedModule // topological order (dependencies before dependents)
	Program *ast.Program    // merged single-program AST
	Sources map[string]string
}

// Load parses entryPath and recursively loads all imported modules, recording
// any syntax or module errors in diags.
func Load(entryPath string, diags *diag.Bag, opts Options) (*Result, error) {
	absEntry, err := filepath.Abs(entryPath)
	if err != nil {
		return nil, err
	}
	return loadWithSource(absEntry, nil, diags, opts)
}

// LoadSource loads an in-memory entry file (useful for tests or synthetic test harnesses)
// and resolves its imports relative to entryPath.
func LoadSource(entryPath string, src string, diags *diag.Bag, opts Options) (*Result, error) {
	absEntry, err := filepath.Abs(entryPath)
	if err != nil {
		absEntry = entryPath
	}
	return loadWithSource(absEntry, &src, diags, opts)
}

func loadWithSource(absEntry string, overrideSrc *string, diags *diag.Bag, opts Options) (*Result, error) {
	byPath := make(map[string]*LoadedModule)
	inStack := make(map[string]bool)
	var stack []string
	var order []*LoadedModule
	sources := make(map[string]string)
	nextID := 0

	var visit func(path string, isEntry bool, ov *string) (*LoadedModule, error)
	visit = func(path string, isEntry bool, ov *string) (*LoadedModule, error) {
		norm := filepath.Clean(path)
		if inStack[norm] {
			cycle := formatCycle(stack, norm)
			diags.Add(diag.Span{File: norm, Line: 1, Col: 1}, "E3001",
				fmt.Sprintf("circular import detected: %s", cycle),
				"break the cycle by moving shared types or functions into a third module")
			return nil, nil
		}
		if m, ok := byPath[norm]; ok {
			return m, nil
		}

		var src string
		if ov != nil {
			src = *ov
		} else {
			data, err := os.ReadFile(norm)
			if err != nil {
				return nil, err
			}
			src = string(data)
		}
		sources[norm] = src

		prog := parser.Parse(norm, src, diags)
		mod := &LoadedModule{
			ID:      nextID,
			Path:    norm,
			Src:     src,
			Prog:    prog,
			IsEntry: isEntry,
			aliases: make(map[string]*LoadedModule),
			exports: make(map[string]bool),
			locals:  make(map[string]bool),
			externs: make(map[string]*ast.ExternFuncDecl),
		}
		nextID++
		byPath[norm] = mod

		for _, s := range prog.Structs {
			mod.locals[s.Name] = true
			if s.Pub {
				mod.exports[s.Name] = true
			}
		}
		for _, e := range prog.Enums {
			mod.locals[e.Name] = true
			if e.Pub {
				mod.exports[e.Name] = true
			}
		}
		for _, fn := range prog.Funcs {
			mod.locals[fn.Name] = true
			if fn.Pub {
				mod.exports[fn.Name] = true
			}
		}
		for _, ex := range prog.Externs {
			mod.externs[ex.Name] = ex
			if ex.Pub {
				mod.exports[ex.Name] = true
			}
		}

		inStack[norm] = true
		stack = append(stack, norm)

		for _, imp := range prog.Imports {
			if _, dup := mod.aliases[imp.Alias]; dup {
				diags.Add(imp.Span, "E3004",
					fmt.Sprintf("duplicate import alias '%s'", imp.Alias),
					fmt.Sprintf("use 'import %q as <other_name>' to give it a unique alias", imp.Path))
				continue
			}
			targetPath, tried := resolveImport(norm, imp.Path, opts.ProjectRoot)
			if targetPath == "" {
				diags.Add(imp.Span, "E3002",
					fmt.Sprintf("cannot find imported module %q (tried: %s)", imp.Path, strings.Join(tried, ", ")),
					"check the import path and ensure the .kora file exists")
				continue
			}
			dep, err := visit(targetPath, false, nil)
			if err != nil {
				return nil, err
			}
			if dep != nil {
				mod.aliases[imp.Alias] = dep
			}
		}

		stack = stack[:len(stack)-1]
		delete(inStack, norm)
		order = append(order, mod)
		return mod, nil
	}

	entry, err := visit(absEntry, true, overrideSrc)
	if err != nil {
		return nil, err
	}

	// Single-file fast path: if there are no imports at all, return the AST untouched.
	if len(order) == 1 && entry != nil && len(entry.Prog.Imports) == 0 {
		return &Result{
			Entry:   entry,
			Modules: order,
			Program: entry.Prog,
			Sources: sources,
		}, nil
	}

	merged := mergeModules(order, diags)
	return &Result{
		Entry:   entry,
		Modules: order,
		Program: merged,
		Sources: sources,
	}, nil
}

func resolveImport(fromFile, importPath, projectRoot string) (string, []string) {
	rel := filepath.FromSlash(importPath)
	if !strings.HasSuffix(strings.ToLower(rel), ".kora") {
		rel += ".kora"
	}
	var tried []string
	cand1 := filepath.Clean(filepath.Join(filepath.Dir(fromFile), rel))
	tried = append(tried, cand1)
	if info, err := os.Stat(cand1); err == nil && !info.IsDir() {
		return cand1, tried
	}
	if projectRoot != "" {
		cand2 := filepath.Clean(filepath.Join(projectRoot, "src", rel))
		if cand2 != cand1 {
			tried = append(tried, cand2)
			if info, err := os.Stat(cand2); err == nil && !info.IsDir() {
				return cand2, tried
			}
		}
	}
	return "", tried
}

func formatCycle(stack []string, repeat string) string {
	idx := 0
	for i, s := range stack {
		if s == repeat {
			idx = i
			break
		}
	}
	var parts []string
	for _, s := range stack[idx:] {
		parts = append(parts, filepath.Base(s))
	}
	parts = append(parts, filepath.Base(repeat))
	return strings.Join(parts, " -> ")
}

func mangle(m *LoadedModule, name string) string {
	if m.IsEntry {
		return name
	}
	return fmt.Sprintf("kora_m%d_%s", m.ID, name)
}

func mergeModules(order []*LoadedModule, diags *diag.Bag) *ast.Program {
	merged := &ast.Program{}
	seenExterns := make(map[string]*ast.ExternFuncDecl)

	for _, m := range order {
		rw := &rewriter{mod: m, diags: diags}

		for _, sd := range m.Prog.Structs {
			rw.rewriteStructDecl(sd)
			merged.Structs = append(merged.Structs, sd)
		}
		for _, ed := range m.Prog.Enums {
			rw.rewriteEnumDecl(ed)
			merged.Enums = append(merged.Enums, ed)
		}
		for _, ex := range m.Prog.Externs {
			rw.rewriteExternDecl(ex)
			if prev, exists := seenExterns[ex.Name]; exists {
				if !externSigsEqual(prev, ex) {
					diags.Add(ex.Span, "E2002",
						fmt.Sprintf("conflicting extern function declaration '%s' across modules", ex.Name),
						"ensure all declarations of this extern function share the exact same signature")
				}
				continue
			}
			seenExterns[ex.Name] = ex
			merged.Externs = append(merged.Externs, ex)
		}
		for _, fn := range m.Prog.Funcs {
			rw.rewriteFuncDecl(fn)
			merged.Funcs = append(merged.Funcs, fn)
		}
	}

	return merged
}

func externSigsEqual(a, b *ast.ExternFuncDecl) bool {
	if len(a.Params) != len(b.Params) || a.NoHeap != b.NoHeap {
		return false
	}
	if typeExprKey(a.ReturnType) != typeExprKey(b.ReturnType) {
		return false
	}
	for i := range a.Params {
		if a.Params[i].Mode != b.Params[i].Mode || typeExprKey(a.Params[i].Type) != typeExprKey(b.Params[i].Type) {
			return false
		}
	}
	return true
}

func typeExprKey(t ast.TypeExpr) string {
	if t == nil {
		return "void"
	}
	switch v := t.(type) {
	case *ast.NamedType:
		return v.Name
	case *ast.ArrayType:
		return "[" + typeExprKey(v.Elem) + ";" + v.LenRaw + "]"
	case *ast.SliceType:
		return "[]" + typeExprKey(v.Elem)
	case *ast.ListType:
		return "List<" + typeExprKey(v.Elem) + ">"
	case *ast.ResultType:
		return "Result<" + typeExprKey(v.Ok) + "," + typeExprKey(v.Err) + ">"
	default:
		return "?"
	}
}

type rewriter struct {
	mod   *LoadedModule
	diags *diag.Bag
}

func (r *rewriter) resolveQualified(alias, name string, span diag.Span) string {
	target, ok := r.mod.aliases[alias]
	if !ok {
		r.diags.Add(span, "E3002",
			fmt.Sprintf("unknown module alias '%s'", alias),
			fmt.Sprintf("add 'import \".../%s\"' at the top of the file", alias))
		return name
	}
	if target.externs[name] != nil {
		if !target.exports[name] {
			r.diags.Add(span, "E3003",
				fmt.Sprintf("cannot access private extern function '%s.%s'", alias, name),
				fmt.Sprintf("mark '%s' as 'pub extern fn %s(...)' in %s", name, name, filepath.Base(target.Path)))
		}
		return name
	}
	if !target.locals[name] {
		r.diags.Add(span, "E3003",
			fmt.Sprintf("module '%s' has no item named '%s'", alias, name),
			fmt.Sprintf("check the exported items in %s", filepath.Base(target.Path)))
		return name
	}
	if !target.exports[name] {
		r.diags.Add(span, "E3003",
			fmt.Sprintf("cannot access private item '%s.%s'", alias, name),
			fmt.Sprintf("mark '%s' with 'pub' in %s", name, filepath.Base(target.Path)))
		return mangle(target, name)
	}
	return mangle(target, name)
}

func (r *rewriter) rewriteType(t ast.TypeExpr) {
	if t == nil {
		return
	}
	switch v := t.(type) {
	case *ast.NamedType:
		if v.Module != "" {
			v.Name = r.resolveQualified(v.Module, v.Name, v.Span)
			v.Module = ""
			return
		}
		if r.mod.locals[v.Name] && !r.mod.IsEntry {
			v.Name = mangle(r.mod, v.Name)
		}
	case *ast.ArrayType:
		r.rewriteType(v.Elem)
	case *ast.SliceType:
		r.rewriteType(v.Elem)
	case *ast.ListType:
		r.rewriteType(v.Elem)
	case *ast.ResultType:
		r.rewriteType(v.Ok)
		r.rewriteType(v.Err)
	}
}

func (r *rewriter) rewriteStructDecl(sd *ast.StructDecl) {
	sd.Name = mangle(r.mod, sd.Name)
	for i := range sd.Fields {
		r.rewriteType(sd.Fields[i].Type)
	}
}

func (r *rewriter) rewriteEnumDecl(ed *ast.EnumDecl) {
	ed.Name = mangle(r.mod, ed.Name)
	for i := range ed.Variants {
		r.rewriteType(ed.Variants[i].Payload)
	}
}

func (r *rewriter) rewriteExternDecl(ex *ast.ExternFuncDecl) {
	for i := range ex.Params {
		r.rewriteType(ex.Params[i].Type)
	}
	r.rewriteType(ex.ReturnType)
}

func (r *rewriter) rewriteFuncDecl(fn *ast.FuncDecl) {
	fn.Name = mangle(r.mod, fn.Name)
	for i := range fn.Params {
		r.rewriteType(fn.Params[i].Type)
	}
	r.rewriteType(fn.ReturnType)
	r.rewriteBlock(fn.Body)
}

func (r *rewriter) rewriteBlock(b *ast.BlockStmt) {
	if b == nil {
		return
	}
	for _, s := range b.Stmts {
		r.rewriteStmt(s)
	}
}

func (r *rewriter) rewriteStmt(s ast.Stmt) {
	if s == nil {
		return
	}
	switch v := s.(type) {
	case *ast.BlockStmt:
		r.rewriteBlock(v)
	case *ast.LetStmt:
		r.rewriteType(v.Type)
		v.Init = r.rewriteExpr(v.Init)
	case *ast.AssignStmt:
		v.Target = r.rewriteExpr(v.Target)
		v.Value = r.rewriteExpr(v.Value)
	case *ast.IfStmt:
		v.Cond = r.rewriteExpr(v.Cond)
		r.rewriteBlock(v.Then)
		r.rewriteStmt(v.Else)
	case *ast.WhileStmt:
		v.Cond = r.rewriteExpr(v.Cond)
		r.rewriteBlock(v.Body)
	case *ast.ForStmt:
		v.Start = r.rewriteExpr(v.Start)
		v.End = r.rewriteExpr(v.End)
		r.rewriteBlock(v.Body)
	case *ast.ArenaStmt:
		v.Pool = r.rewriteExpr(v.Pool)
		r.rewriteBlock(v.Body)
	case *ast.ReturnStmt:
		v.Value = r.rewriteExpr(v.Value)
	case *ast.ExprStmt:
		v.Value = r.rewriteExpr(v.Value)
	}
}

func (r *rewriter) rewriteExpr(e ast.Expr) ast.Expr {
	if e == nil {
		return nil
	}
	switch v := e.(type) {
	case *ast.IdentExpr:
		if r.mod.locals[v.Name] && !r.mod.IsEntry {
			v.Name = mangle(r.mod, v.Name)
		}
		return v
	case *ast.UnaryExpr:
		v.Operand = r.rewriteExpr(v.Operand)
		return v
	case *ast.BinaryExpr:
		v.Left = r.rewriteExpr(v.Left)
		v.Right = r.rewriteExpr(v.Right)
		return v
	case *ast.CastExpr:
		v.Value = r.rewriteExpr(v.Value)
		r.rewriteType(v.Target)
		return v
	case *ast.CallExpr:
		if v.Module != "" {
			v.Callee = r.resolveQualified(v.Module, v.Callee, v.Span)
			v.Module = ""
		} else if r.mod.locals[v.Callee] && !r.mod.IsEntry {
			v.Callee = mangle(r.mod, v.Callee)
		}
		for i, a := range v.Args {
			v.Args[i] = r.rewriteExpr(a)
		}
		return v
	case *ast.MemberCallExpr:
		for i, a := range v.Args {
			v.Args[i] = r.rewriteExpr(a)
		}
		// Qualified module function call: alias.fn(args)
		if id, ok := v.Object.(*ast.IdentExpr); ok {
			if _, isAlias := r.mod.aliases[id.Name]; isAlias {
				target := r.resolveQualified(id.Name, v.Name, v.Span)
				return &ast.CallExpr{
					Callee: target,
					Args:   v.Args,
					Span:   v.Span,
				}
			}
		}
		// Qualified enum payload constructor: alias.Enum.Variant(args)
		if fe, ok := v.Object.(*ast.FieldExpr); ok {
			if id, ok := fe.Object.(*ast.IdentExpr); ok {
				if _, isAlias := r.mod.aliases[id.Name]; isAlias {
					enumMangled := r.resolveQualified(id.Name, fe.Field, fe.Span)
					v.Object = &ast.IdentExpr{Name: enumMangled, Span: fe.Span}
					return v
				}
			}
		}
		v.Object = r.rewriteExpr(v.Object)
		return v
	case *ast.StructLit:
		if v.Module != "" {
			v.TypeName = r.resolveQualified(v.Module, v.TypeName, v.Span)
			v.Module = ""
		} else if r.mod.locals[v.TypeName] && !r.mod.IsEntry {
			v.TypeName = mangle(r.mod, v.TypeName)
		}
		for i := range v.Fields {
			v.Fields[i].Value = r.rewriteExpr(v.Fields[i].Value)
		}
		return v
	case *ast.FieldExpr:
		// Qualified unit enum variant: alias.Enum.Variant
		if fe, ok := v.Object.(*ast.FieldExpr); ok {
			if id, ok := fe.Object.(*ast.IdentExpr); ok {
				if _, isAlias := r.mod.aliases[id.Name]; isAlias {
					enumMangled := r.resolveQualified(id.Name, fe.Field, fe.Span)
					v.Object = &ast.IdentExpr{Name: enumMangled, Span: fe.Span}
					return v
				}
			}
		}
		v.Object = r.rewriteExpr(v.Object)
		return v
	case *ast.IndexExpr:
		v.Object = r.rewriteExpr(v.Object)
		v.Index = r.rewriteExpr(v.Index)
		return v
	case *ast.SliceExpr:
		v.Object = r.rewriteExpr(v.Object)
		v.Start = r.rewriteExpr(v.Start)
		v.End = r.rewriteExpr(v.End)
		return v
	case *ast.ArrayLit:
		for i, el := range v.Elems {
			v.Elems[i] = r.rewriteExpr(el)
		}
		return v
	case *ast.ArrayRepeatLit:
		v.Value = r.rewriteExpr(v.Value)
		return v
	case *ast.ListNewExpr:
		r.rewriteType(v.Elem)
		return v
	case *ast.TryExpr:
		v.Value = r.rewriteExpr(v.Value)
		return v
	case *ast.MatchExpr:
		v.Subject = r.rewriteExpr(v.Subject)
		for i := range v.Arms {
			arm := &v.Arms[i]
			if arm.Pattern.Kind == ast.PatternEnumVariant {
				if arm.Pattern.Module != "" {
					arm.Pattern.EnumName = r.resolveQualified(arm.Pattern.Module, arm.Pattern.EnumName, arm.Pattern.Span)
					arm.Pattern.Module = ""
				} else if r.mod.locals[arm.Pattern.EnumName] && !r.mod.IsEntry {
					arm.Pattern.EnumName = mangle(r.mod, arm.Pattern.EnumName)
				}
			}
			r.rewriteBlock(arm.Block)
			arm.Tail = r.rewriteExpr(arm.Tail)
			arm.Value = r.rewriteExpr(arm.Value)
		}
		return v
	default:
		return e
	}
}
