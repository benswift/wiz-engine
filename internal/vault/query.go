package vault

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"cel.dev/cel-go/cel"
	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
)

// The variables every record has besides its fields.
var recordVars = []string{"vault", "path", "type", "title", "body", "fields", "today"}

// Query returns the records matching expr, a CEL expression over each
// record's fields as variables (a field the record lacks is null), plus vault,
// path, type, title, body, fields (all of them, as a map) and today
// (YYYY-MM-DD). An empty expr matches every record. Dates are YYYY-MM-DD text,
// so they compare in order. An expression that fails on a record, such as a
// list operation on a missing field, doesn't match it.
func Query(vaults []*Vault, expr string, withBody bool, today time.Time) ([]Record, error) {
	found, _, err := QueryLabelled(vaults, expr, nil, withBody, today)
	return found, err
}

// QueryLabelled is Query, giving with each record the name of the first of
// labels it matches, or "" for one that matches none.
func QueryLabelled(vaults []*Vault, expr string, labels []Label, withBody bool, today time.Time) ([]Record, []string, error) {
	readBody := withBody || strings.Contains(expr, "body")
	for _, l := range labels {
		readBody = readBody || strings.Contains(l.Expr, "body")
	}
	var f *filter
	var required []string
	if strings.TrimSpace(expr) != "" {
		var err error
		f, err = compileFilter(expr)
		if err != nil {
			return nil, nil, err
		}
		required = f.requiredTypes
	}
	var all []Record
	for _, v := range vaults {
		rs, err := v.Records(readBody, required...)
		if err != nil {
			return nil, nil, err
		}
		all = append(all, rs...)
	}
	slices.SortFunc(all, func(a, b Record) int { return cmp.Or(cmp.Compare(a.Vault, b.Vault), cmp.Compare(a.Path, b.Path)) })
	found, err := f.match(all, today)
	if err != nil {
		return nil, nil, err
	}
	var names []string
	if len(labels) > 0 {
		if names, err = labelAll(found, labels, today); err != nil {
			return nil, nil, err
		}
	}
	if !withBody {
		for i := range found {
			found[i].Body = ""
		}
	}
	return found, names, nil
}

// Match returns the records matching expr, as Query describes it, in their
// order.
func Match(records []Record, expr string, today time.Time) ([]Record, error) {
	if strings.TrimSpace(expr) == "" {
		return records, nil
	}
	f, err := compileFilter(expr)
	if err != nil {
		return nil, err
	}
	return f.match(records, today)
}

func (f *filter) match(records []Record, today time.Time) ([]Record, error) {
	if f == nil {
		return records, nil
	}
	day := today.Format(time.DateOnly)
	var out []Record
	for _, r := range records {
		ok, err := f.test(r, day)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, r)
		}
	}
	return out, nil
}

// A Label names the records an expression, as Query takes it, matches.
type Label struct{ Name, Expr string }

// labelAll gives the name of the first label each record matches, or "" for
// one that matches none.
func labelAll(records []Record, labels []Label, today time.Time) ([]string, error) {
	filters := make([]*filter, len(labels))
	for i, l := range labels {
		f, err := compileFilter(l.Expr)
		if err != nil {
			return nil, fmt.Errorf("the label %s: %w", l.Name, err)
		}
		filters[i] = f
	}
	day := today.Format(time.DateOnly)
	names := make([]string, len(records))
	for i, r := range records {
		for j, f := range filters {
			ok, err := f.test(r, day)
			if err != nil {
				return nil, fmt.Errorf("the label %s: %w", labels[j].Name, err)
			}
			if ok {
				names[i] = labels[j].Name
				break
			}
		}
	}
	return names, nil
}

// A filter is a query's expression, compiled.
type filter struct {
	expr          string
	prg           cel.Program
	fieldNames    []string
	requiredTypes []string
}

// A type equality under only conjunctions lets us skip reading other types.
// CEL still evaluates the full expression on every candidate.
func requiredTypes(e celast.Expr) []string {
	if e.Kind() != celast.CallKind {
		return nil
	}
	c := e.AsCall()
	args := c.Args()
	switch c.FunctionName() {
	case operators.LogicalAnd:
		for _, a := range args {
			if types := requiredTypes(a); types != nil {
				return types
			}
		}
	case operators.Equals:
		if args[0].Kind() == celast.IdentKind && args[0].AsIdent() == "type" && args[1].Kind() == celast.LiteralKind {
			if name, ok := args[1].AsLiteral().(types.String); ok {
				return []string{string(name)}
			}
		}
	}
	return nil
}

func compileFilter(expr string) (*filter, error) {
	// Each name the expression uses, other than a record's own variables, is a
	// field: one a record lacks is null, whether or not any record has it.
	// The parser gives the names, including any a macro binds, such as the x
	// of tags.exists(x, ...), which shadows the field where it is bound.
	opts := []cel.EnvOption{cel.CrossTypeNumericComparisons(true)}
	for _, n := range recordVars {
		opts = append(opts, cel.Variable(n, cel.DynType))
	}
	base, err := cel.NewEnv()
	if err != nil {
		return nil, err
	}
	parsed, iss := base.Parse(expr)
	if iss.Err() != nil {
		return nil, fmt.Errorf("the query %q: %w", expr, iss.Err())
	}
	var fieldNames []string
	for _, e := range celast.MatchDescendants(celast.NavigateAST(parsed.NativeRep()), celast.KindMatcher(celast.IdentKind)) {
		if n := e.AsIdent(); fieldName.MatchString(n) && !slices.Contains(recordVars, n) && !slices.Contains(fieldNames, n) {
			fieldNames = append(fieldNames, n)
			opts = append(opts, cel.Variable(n, cel.DynType))
		}
	}
	env, err := cel.NewEnv(opts...)
	if err != nil {
		return nil, err
	}
	ast, iss := env.Check(parsed)
	if iss.Err() != nil {
		return nil, fmt.Errorf("the query %q: %w", expr, iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		return nil, err
	}
	return &filter{expr: expr, prg: prg, fieldNames: fieldNames, requiredTypes: requiredTypes(ast.NativeRep().Expr())}, nil
}

// test reports whether r matches. An expression that fails on a record
// doesn't match it; one that gives something other than true or false is an
// error.
func (f *filter) test(r Record, day string) (bool, error) {
	act := map[string]any{
		"vault": r.Vault, "path": r.Path, "type": r.Type, "title": r.Title,
		"body": r.Body, "fields": r.Fields, "today": day,
	}
	for _, n := range f.fieldNames {
		if val, ok := r.Fields[n]; ok {
			act[n] = val
		} else {
			act[n] = types.NullValue
		}
	}
	val, _, err := f.prg.Eval(act)
	if err != nil {
		return false, nil //nolint:nilerr // a record the expression fails on doesn't match
	}
	b, ok := val.Value().(bool)
	if !ok {
		return false, fmt.Errorf("the query %q gives %v, not true or false", f.expr, val.Type())
	}
	return b, nil
}
