package graph

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// linker turns checked packages into graph edges.
type linker struct {
	*loader
	g *Graph
	// ids maps the module's own objects to symbols.
	ids map[types.Object]*Symbol
	// params maps a parameter to its function and position, to follow a name
	// that a helper passes on to Temporal.
	params map[types.Object]paramRef
	// forwards lists, per function, the parameters that end up as a name.
	forwards map[*Symbol]map[int]nameRole
	names    []nameUse
	funcs    map[*Symbol]*types.Func
	calls    []localCall
}

type paramRef struct {
	fn    *Symbol
	index int
}

type nameRole int

const (
	roleActivity nameRole = iota
	roleChild
	roleStart
	roleSignalSend
	roleSignalReceive
	roleQuerySend
	roleQueryReceive
)

// nameUse is a Temporal call that names its target with a string.
type nameUse struct {
	site Site
	name string
	role nameRole
	// args are the types sent along, or nil when unknown.
	args []types.Type
}

type localCall struct {
	site Site
	to   *Symbol
	args []argValue
}

type argValue struct {
	text  string // constant string value
	param types.Object
}

// temporalCalls maps a Temporal SDK call to the role and position of its name.
var temporalCalls = map[string]struct {
	role nameRole
	arg  int
}{
	"ExecuteActivity":            {roleActivity, 1},
	"ExecuteLocalActivity":       {roleActivity, 1},
	"ExecuteChildWorkflow":       {roleChild, 1},
	"ExecuteWorkflow":            {roleStart, 2},
	"SignalWithStartWorkflow":    {roleSignalSend, 2},
	"SignalWorkflow":             {roleSignalSend, 3},
	"SignalExternalWorkflow":     {roleSignalSend, 3},
	"SignalChildWorkflow":        {roleSignalSend, 1},
	"GetSignalChannel":           {roleSignalReceive, 1},
	"QueryWorkflow":              {roleQuerySend, 3},
	"SetQueryHandler":            {roleQueryReceive, 1},
	"SetQueryHandlerWithOptions": {roleQueryReceive, 1},
}

var edgeOfRole = map[nameRole]EdgeKind{roleActivity: EdgeActivity, roleChild: EdgeChild, roleStart: EdgeStart}

var (
	httpMethods     = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead}
	generatedMarker = regexp.MustCompile(`(?m)^// Code generated .* DO NOT EDIT\.$`)
	sqlStart        = regexp.MustCompile(`(?i)^\s*(select|insert|update|delete|with|merge|from|join)\b`)
	sqlTable        = regexp.MustCompile(`(?i)\b(from|join|into|update)\s+(?:only\s+)?"?([a-z_]\w*)"?(?:\."?([a-z_]\w*)"?)?`)
	bareTable       = regexp.MustCompile(`(?i)^\s*"?([a-z_]\w*)"?(?:\."?([a-z_]\w*)"?)?(?:\s+(?:as\s+)?\w+)?(?:\s+on\b.*)?\s*$`)
	builderReads    = []string{"From", "Join", "LeftJoin", "RightJoin", "InnerJoin", "FullJoin"}
	builderWrites   = []string{"Insert", "Update", "Delete", "Into"}
)

func (l *loader) link() *Graph {
	k := &linker{
		loader: l, g: newGraph(l.module), ids: map[types.Object]*Symbol{},
		params: map[types.Object]paramRef{}, forwards: map[*Symbol]map[int]nameRole{},
		funcs: map[*Symbol]*types.Func{},
	}
	for _, p := range l.order {
		for _, f := range p.files {
			k.declare(p, f)
		}
	}
	for _, p := range l.order {
		for _, f := range p.files {
			for _, d := range f.Decls {
				k.walkDecl(p, d)
			}
		}
	}
	k.linkInterfaces()
	k.linkNames()
	k.g.sort()
	return k.g
}

func (k *linker) position(p token.Pos) (string, int) {
	pos := k.fset.Position(p)
	return pos.Filename, pos.Line
}

func (k *linker) add(obj types.Object, id string, kind Kind, node ast.Node, generated bool) *Symbol {
	file, line := k.position(node.Pos())
	_, end := k.position(node.End())
	s := &Symbol{ID: id, Kind: kind, File: file, Line: line, End: end, Generated: generated}
	k.g.Symbols[id] = s
	if obj != nil {
		k.ids[obj] = s
		if fn, ok := obj.(*types.Func); ok {
			k.funcs[s] = fn
		}
	}
	return s
}

func (k *linker) declare(p *pkg, f *ast.File) {
	generated := false
	for _, c := range f.Comments {
		if c.Pos() < f.Package && generatedMarker.MatchString(rawText(c)) {
			generated = true
		}
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			obj := p.info.Defs[d.Name]
			id := p.dir + "." + d.Name.Name
			if d.Recv != nil && len(d.Recv.List) == 1 {
				id = p.dir + "." + receiverName(d.Recv.List[0].Type) + "." + d.Name.Name
			} else if d.Name.Name == "init" || d.Name.Name == "_" {
				file, line := k.position(d.Pos())
				id += "@" + file + ":" + strconv.Itoa(line)
			}
			s := k.add(obj, id, KindFunc, d, generated)
			index := 0
			for _, field := range d.Type.Params.List {
				for _, name := range field.Names {
					if o := p.info.Defs[name]; o != nil {
						k.params[o] = paramRef{s, index}
					}
					index++
				}
				if len(field.Names) == 0 {
					index++
				}
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					id := p.dir + "." + spec.Name.Name
					k.add(p.info.Defs[spec.Name], id, KindType, spec, generated)
					k.declareMembers(p, id, spec.Type, generated)
				case *ast.ValueSpec:
					kind := KindVar
					if d.Tok == token.CONST {
						kind = KindConst
					}
					for _, name := range spec.Names {
						if name.Name != "_" {
							k.add(p.info.Defs[name], p.dir+"."+name.Name, kind, spec, generated)
						}
					}
				}
			}
		}
	}
}

func (k *linker) declareMembers(p *pkg, owner string, t ast.Expr, generated bool) {
	switch t := t.(type) {
	case *ast.StructType:
		for _, field := range t.Fields.List {
			for _, name := range field.Names {
				k.add(p.info.Defs[name], owner+"."+name.Name, KindField, field, generated)
			}
		}
	case *ast.InterfaceType:
		for _, m := range t.Methods.List {
			for _, name := range m.Names {
				k.add(p.info.Defs[name], owner+"."+name.Name, KindFunc, m, generated)
			}
		}
	}
}

// rawText keeps the comment markers, which CommentGroup.Text strips.
func rawText(c *ast.CommentGroup) string {
	var lines []string
	for _, line := range c.List {
		lines = append(lines, line.Text)
	}
	return strings.Join(lines, "\n")
}

func receiverName(e ast.Expr) string {
	for {
		switch t := e.(type) {
		case *ast.StarExpr:
			e = t.X
		case *ast.ParenExpr:
			e = t.X
		case *ast.IndexExpr:
			e = t.X
		case *ast.IndexListExpr:
			e = t.X
		case *ast.Ident:
			return t.Name
		default:
			return "?"
		}
	}
}

func (k *linker) walkDecl(p *pkg, d ast.Decl) {
	switch d := d.(type) {
	case *ast.FuncDecl:
		id := ""
		if s := k.ids[p.info.Defs[d.Name]]; s != nil {
			id = s.ID
		} else if file, line := k.position(d.Name.Pos()); k.g.at(file, line) != nil {
			id = k.g.at(file, line).ID // init has no object
		}
		k.walk(p, id, d)
	case *ast.GenDecl:
		for _, spec := range d.Specs {
			switch spec := spec.(type) {
			case *ast.TypeSpec:
				k.walk(p, p.dir+"."+spec.Name.Name, spec)
			case *ast.ValueSpec:
				if spec.Names[0].Name != "_" {
					k.walk(p, p.dir+"."+spec.Names[0].Name, spec)
				}
			}
		}
	}
}

func (k *linker) site(symbol string, pos token.Pos) Site {
	file, line := k.position(pos)
	return Site{Symbol: symbol, File: file, Line: line}
}

// walk records every use of a module symbol below n, on behalf of from.
func (k *linker) walk(p *pkg, from string, n ast.Node) {
	kinds := map[*ast.Ident]EdgeKind{} // idents whose role a parent node decided
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CallExpr:
			k.call(p, from, n, kinds)
		case *ast.BasicLit:
			if n.Kind == token.STRING {
				if text, err := strconv.Unquote(n.Value); err == nil {
					k.sql(k.site(from, n.Pos()), text)
				}
			}
		case *ast.Ident:
			obj := origin(p.info.Uses[n])
			if obj == nil {
				return true
			}
			s := k.ids[obj]
			if s == nil {
				return true
			}
			kind := kinds[n]
			if kind == "" {
				kind = EdgeUse
			}
			k.g.addEdge(Edge{Site: k.site(from, n.Pos()), To: s.ID, Kind: kind})
			if c, ok := obj.(*types.Const); ok && c.Val().Kind() == constant.String {
				k.sql(k.site(from, n.Pos()), constant.StringVal(c.Val()))
			}
		}
		return true
	})
}

// origin maps a method or field of an instantiated generic type to its declaration.
func origin(obj types.Object) types.Object {
	switch o := obj.(type) {
	case *types.Func:
		return o.Origin()
	case *types.Var:
		return o.Origin()
	}
	return obj
}

// target returns the identifier that names the function in a call or value.
func target(e ast.Expr) *ast.Ident {
	for {
		switch t := e.(type) {
		case *ast.ParenExpr:
			e = t.X
		case *ast.IndexExpr:
			e = t.X
		case *ast.IndexListExpr:
			e = t.X
		case *ast.UnaryExpr:
			e = t.X
		case *ast.SelectorExpr:
			return t.Sel
		case *ast.Ident:
			return t
		default:
			return nil
		}
	}
}

func (k *linker) call(p *pkg, from string, call *ast.CallExpr, kinds map[*ast.Ident]EdgeKind) {
	callee := target(call.Fun)
	if callee == nil {
		return
	}
	site := k.site(from, call.Pos())
	if s := k.ids[origin(p.info.Uses[callee])]; s != nil {
		if s.Kind == KindFunc {
			kinds[callee] = EdgeCall
			lc := localCall{site: site, to: s}
			for _, arg := range call.Args {
				lc.args = append(lc.args, k.value(p, arg))
			}
			k.calls = append(k.calls, lc)
		}
	}
	name := callee.Name
	if t, ok := temporalCalls[name]; ok && len(call.Args) > t.arg {
		k.temporal(p, site, call.Args[t.arg], t.role, kinds, k.payload(p, call, t.arg+1))
		if name == "SignalWithStartWorkflow" && len(call.Args) > 5 {
			k.temporal(p, site, call.Args[5], roleStart, kinds, nil)
		}
		return
	}
	switch {
	case name == "RegisterActivity" || name == "RegisterActivityWithOptions":
		k.register(p, call, false, kinds)
	case name == "RegisterWorkflow" || name == "RegisterWorkflowWithOptions":
		k.register(p, call, true, kinds)
	case slices.Contains(httpMethods, strings.ToUpper(name)) || name == "HandleFunc" || name == "Handle":
		k.route(p, name, call, kinds)
	case len(call.Args) > 0 && (slices.Contains(builderReads, name) || slices.Contains(builderWrites, name)):
		if m := bareTable.FindStringSubmatch(k.value(p, call.Args[0]).text); m != nil {
			k.table(site, tableName(m[1], m[2]), slices.Contains(builderWrites, name))
		}
	}
}

func (k *linker) value(p *pkg, e ast.Expr) argValue {
	if tv, ok := p.info.Types[e]; ok && tv.Value != nil && tv.Value.Kind() == constant.String {
		return argValue{text: constant.StringVal(tv.Value)}
	}
	if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
		text, _ := strconv.Unquote(lit.Value)
		return argValue{text: text}
	}
	if id := target(e); id != nil {
		obj := p.info.Uses[id]
		if c, ok := obj.(*types.Const); ok && c.Val().Kind() == constant.String {
			return argValue{text: constant.StringVal(c.Val())}
		}
		if _, ok := k.params[obj]; ok {
			return argValue{param: obj}
		}
	}
	return argValue{}
}

// temporal links a call that takes its target as a function or as a name.
func (k *linker) temporal(p *pkg, site Site, arg ast.Expr, role nameRole, kinds map[*ast.Ident]EdgeKind, args []types.Type) {
	v := k.value(p, arg)
	switch {
	case v.text != "":
		k.names = append(k.names, nameUse{site, v.text, role, args})
	case v.param != nil:
		ref := k.params[v.param]
		if k.forwards[ref.fn] == nil {
			k.forwards[ref.fn] = map[int]nameRole{}
		}
		k.forwards[ref.fn][ref.index] = role
	default:
		if id := target(arg); id != nil && edgeOfRole[role] != "" {
			kinds[id] = edgeOfRole[role]
		}
	}
}

// payload returns the types of the arguments after position from, or nil when
// the call spreads a slice or a type is not known.
func (k *linker) payload(p *pkg, call *ast.CallExpr, from int) []types.Type {
	if call.Ellipsis.IsValid() {
		return nil
	}
	out := make([]types.Type, 0, len(call.Args)-from)
	for _, arg := range call.Args[from:] {
		out = append(out, p.info.TypeOf(arg))
	}
	return out
}

// checkPayload reports a start by name whose arguments do not fit the function.
// The compiler cannot see this, and Temporal fails only when the task runs.
func (k *linker) checkPayload(u nameUse, s *Symbol, what string) {
	fn := k.funcs[s]
	if u.args == nil || fn == nil {
		return
	}
	sig := fn.Signature()
	want := sig.Params().Len() - 1 // the leading context
	if want < 0 || sig.Variadic() {
		return
	}
	if len(u.args) != want {
		k.g.Problems = append(k.g.Problems, Problem{u.site, fmt.Sprintf("%s %q is started with %d argument(s), but %s takes %d", what, u.name, len(u.args), s.ID, want)})
		return
	}
	for i, got := range u.args {
		g, w := namedOf(got), namedOf(sig.Params().At(i+1).Type())
		if g == nil || w == nil || g == w {
			continue
		}
		if lost := lostFields(g.Type(), w.Type(), "", 0); len(lost) > 0 {
			k.g.Problems = append(k.g.Problems, Problem{u.site, fmt.Sprintf("%s %q is started with a %s, but %s takes a %s, which has no JSON field %s",
				what, u.name, k.shortType(g), s.ID, k.shortType(w), strings.Join(lost, ", "))})
		}
	}
}

func (k *linker) shortType(t *types.TypeName) string {
	return strings.TrimPrefix(t.Pkg().Path(), k.module+"/") + "." + t.Name()
}

func namedOf(t types.Type) *types.TypeName {
	if t == nil {
		return nil
	}
	if n, ok := types.Unalias(deref(types.Unalias(t))).(*types.Named); ok && n.Obj().Pkg() != nil && !types.IsInterface(n) {
		return n.Origin().Obj()
	}
	return nil
}

// lostFields lists the JSON fields of sent that received would drop.
func lostFields(sent, received types.Type, prefix string, depth int) []string {
	from, ok1 := deref(types.Unalias(sent)).Underlying().(*types.Struct)
	to, ok2 := deref(types.Unalias(received)).Underlying().(*types.Struct)
	if !ok1 || !ok2 || depth > 3 {
		return nil
	}
	known := map[string]types.Type{}
	for i := range to.NumFields() {
		if to.Field(i).Embedded() {
			return nil // promoted fields: too many ways to be wrong
		}
		known[jsonName(to, i)] = to.Field(i).Type()
	}
	var lost []string
	for i := range from.NumFields() {
		f, name := from.Field(i), jsonName(from, i)
		if !f.Exported() || f.Embedded() || name == "-" {
			continue
		}
		t, ok := known[name]
		if !ok {
			lost = append(lost, strconv.Quote(prefix+name))
			continue
		}
		if a, b := elem(f.Type()), elem(t); !types.Identical(a, b) {
			lost = append(lost, lostFields(a, b, prefix+name+".", depth+1)...)
		}
	}
	return lost
}

func elem(t types.Type) types.Type {
	if s, ok := types.Unalias(t).(*types.Slice); ok {
		return s.Elem()
	}
	return t
}

func jsonName(s *types.Struct, i int) string {
	name, _, _ := strings.Cut(reflect.StructTag(s.Tag(i)).Get("json"), ",")
	return cmp.Or(name, s.Field(i).Name())
}

// register reads worker registration: RegisterX(fn), RegisterX(&struct{}),
// RegisterXWithOptions(fn, RegisterOptions{Name: "..."}) and a project's own
// RegisterWorkflow("name", fn).
func (k *linker) register(p *pkg, call *ast.CallExpr, workflow bool, kinds map[*ast.Ident]EdgeKind) {
	if len(call.Args) == 0 {
		return
	}
	fn, name := call.Args[0], ""
	if len(call.Args) > 1 {
		if v := k.value(p, call.Args[0]); v.text != "" {
			name, fn = v.text, call.Args[1]
		} else if lit, ok := call.Args[1].(*ast.CompositeLit); ok {
			for _, elt := range lit.Elts {
				if kv, ok := elt.(*ast.KeyValueExpr); ok {
					if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "Name" {
						name = k.value(p, kv.Value).text
					}
				}
			}
		}
	}
	id := target(fn)
	if lit, ok := ast.Unparen(fn).(*ast.UnaryExpr); ok {
		if c, ok := lit.X.(*ast.CompositeLit); ok {
			id = target(c.Type)
		}
	}
	if id == nil {
		return
	}
	add := func(s *Symbol, name string) {
		if workflow {
			s.Workflows = append(s.Workflows, name)
		} else {
			s.Activities = append(s.Activities, name)
		}
	}
	obj := p.info.Uses[id]
	if s := k.ids[origin(obj)]; s != nil && s.Kind == KindFunc {
		kinds[id] = EdgeRegister
		if name == "" {
			name = id.Name
		}
		add(s, name)
		return
	}
	if obj == nil {
		return
	}
	// A registered struct offers every exported method.
	methods := types.NewMethodSet(types.NewPointer(deref(obj.Type())))
	for m := range methods.Methods() {
		if s := k.ids[origin(m.Obj())]; s != nil && m.Obj().Exported() {
			add(s, name+m.Obj().Name())
		}
	}
}

func deref(t types.Type) types.Type {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		return p.Elem()
	}
	return t
}

func (k *linker) route(p *pkg, method string, call *ast.CallExpr, kinds map[*ast.Ident]EdgeKind) {
	if len(call.Args) < 2 {
		return
	}
	path := k.value(p, call.Args[0]).text
	if !strings.Contains(path, "/") {
		return
	}
	if strings.HasPrefix(method, "Handle") {
		method = ""
	}
	for _, arg := range call.Args[1:] {
		id := target(arg)
		if id == nil {
			continue
		}
		if s := k.ids[origin(p.info.Uses[id])]; s != nil && s.Kind == KindFunc {
			kinds[id] = EdgeRegister
			s.Routes = append(s.Routes, strings.TrimSpace(strings.ToUpper(method)+" "+path))
		}
	}
}

func (k *linker) table(site Site, name string, write bool) {
	if !strings.Contains(name, ".") && !k.tables[name] {
		return // an alias, a CTE or plain words
	}
	use := TableUse{Site: site, Write: write}
	if !slices.Contains(k.g.Tables[name], use) {
		k.g.Tables[name] = append(k.g.Tables[name], use)
	}
}

func (k *linker) sql(site Site, text string) {
	if !sqlStart.MatchString(text) {
		return
	}
	for _, m := range sqlTable.FindAllStringSubmatchIndex(text, -1) {
		verb := strings.ToLower(text[m[2]:m[3]])
		schema, name := text[m[4]:m[5]], ""
		if m[6] >= 0 {
			name = text[m[6]:m[7]]
		}
		before := strings.ToLower(strings.TrimRight(text[:m[0]], " \t\r\n"))
		if verb == "update" && (strings.HasSuffix(before, "for") || strings.HasSuffix(before, "do")) {
			continue // FOR UPDATE, ON CONFLICT DO UPDATE
		}
		write := verb == "into" || verb == "update" || (verb == "from" && strings.HasSuffix(before, "delete"))
		k.table(site, tableName(schema, name), write)
	}
}

// linkInterfaces leads calls on an interface method to the types behind it.
func (k *linker) linkInterfaces() {
	var ifaces []*types.TypeName
	var concrete []*types.TypeName
	for obj, s := range k.ids {
		tn, ok := obj.(*types.TypeName)
		if !ok || s.Kind != KindType || tn.IsAlias() {
			continue
		}
		if types.IsInterface(tn.Type()) {
			ifaces = append(ifaces, tn)
		} else {
			concrete = append(concrete, tn)
		}
	}
	for _, in := range ifaces {
		iface := in.Type().Underlying().(*types.Interface)
		if iface.NumMethods() == 0 {
			continue
		}
		for _, c := range concrete {
			ptr := types.NewPointer(c.Type())
			if !types.Implements(ptr, iface) {
				continue
			}
			for m := range iface.Methods() {
				obj, _, _ := types.LookupFieldOrMethod(ptr, true, c.Pkg(), m.Name())
				from, to := k.ids[origin(m)], k.ids[origin(obj)]
				if from != nil && to != nil {
					k.g.addEdge(Edge{Site: Site{from.ID, from.File, from.Line}, To: to.ID, Kind: EdgeInterface})
				}
			}
		}
	}
}

// linkNames resolves the names collected by walk against the registrations.
func (k *linker) linkNames() {
	// A helper may pass the name on to another helper; three rounds cover that.
	for range 3 {
		for _, c := range k.calls {
			for i, arg := range c.args {
				role, ok := k.forwards[c.to][i]
				if !ok || arg.param == nil {
					continue
				}
				ref := k.params[arg.param]
				if k.forwards[ref.fn] == nil {
					k.forwards[ref.fn] = map[int]nameRole{}
				}
				k.forwards[ref.fn][ref.index] = role
			}
		}
	}
	for _, c := range k.calls {
		for i, arg := range c.args {
			if role, ok := k.forwards[c.to][i]; ok && arg.text != "" {
				k.names = append(k.names, nameUse{c.site, arg.text, role, nil})
			}
		}
	}

	activities, workflows := map[string][]*Symbol{}, map[string][]*Symbol{}
	for _, s := range k.g.Symbols {
		for _, n := range s.Activities {
			activities[n] = append(activities[n], s)
		}
		for _, n := range s.Workflows {
			workflows[n] = append(workflows[n], s)
		}
	}
	for _, u := range k.names {
		switch u.role {
		case roleActivity:
			k.linkName(u, activities, "activity")
		case roleChild, roleStart:
			k.linkName(u, workflows, "workflow")
		case roleSignalSend:
			c := channel(k.g.Signals, u.name)
			c.Senders = append(c.Senders, u.site)
		case roleSignalReceive:
			c := channel(k.g.Signals, u.name)
			c.Receivers = append(c.Receivers, u.site)
		case roleQuerySend:
			c := channel(k.g.Queries, u.name)
			c.Senders = append(c.Senders, u.site)
		case roleQueryReceive:
			c := channel(k.g.Queries, u.name)
			c.Receivers = append(c.Receivers, u.site)
		}
	}
	for what, channels := range map[string]map[string]*Channel{"signal": k.g.Signals, "query": k.g.Queries} {
		for name, c := range channels {
			if len(c.Receivers) == 0 {
				for _, s := range c.Senders {
					k.g.Problems = append(k.g.Problems, Problem{s, what + " " + strconv.Quote(name) + " is sent, but no workflow in this module receives it"})
				}
			}
			if len(c.Senders) == 0 {
				for _, s := range c.Receivers {
					k.g.Problems = append(k.g.Problems, Problem{s, what + " " + strconv.Quote(name) + " is awaited, but nothing in this module sends it"})
				}
			}
		}
	}
}

func (k *linker) linkName(u nameUse, registered map[string][]*Symbol, what string) {
	targets := registered[u.name]
	if len(targets) == 0 {
		if len(registered) > 0 {
			k.g.Problems = append(k.g.Problems, Problem{u.site, what + " " + strconv.Quote(u.name) + " is started by name, but nothing in this module registers it"})
		}
		return
	}
	for _, s := range targets {
		k.g.addEdge(Edge{Site: u.site, To: s.ID, Kind: edgeOfRole[u.role]})
	}
	if len(targets) == 1 {
		k.checkPayload(u, targets[0], what)
	}
}

func channel(m map[string]*Channel, name string) *Channel {
	if m[name] == nil {
		m[name] = &Channel{}
	}
	return m[name]
}
