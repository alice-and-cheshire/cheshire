// archscan measures the cheshire module for the architecture review: package size and coupling
// (Ca, Ce, instability, interface-based abstractness, distance), the internal dependency graph
// (levels, fan-in/fan-out, DSM, layer-rule violations), interfaces (where declared, who
// implements them, who consumes them), cohesion of structs (LCOM4 and Henderson-Sellers LCOM)
// and function length. It also folds in the outputs of gocyclo, gocognit, ast-metrics and
// `go test -cover` when their files are given, so one metrics.json holds the whole baseline.
//
// Usage (from this directory):
//
//	go run . -root ../../../.. -out ../../raw [-rules rules.json] [-cover cover.txt]
//	         [-gocognit gocognit.txt] [-gocyclo gocyclo.txt] [-astm ast-metrics.json]
//	         [-churn churn.txt] [-dupl dupl.txt] [-baseline old/metrics.json] [-gate gate.json]
//
// ../archmetrics.sh runs the external tools and then this program; use it rather than this
// command line.
package main

import (
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/scanner"
	"go/token"
	"go/types"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

type pkgMetrics struct {
	Path       string   `json:"path"`
	Layer      string   `json:"layer"`
	Generated  bool     `json:"generated"`
	Files      int      `json:"files"`
	TestFiles  int      `json:"test_files"`
	LOC        int      `json:"loc"`
	CodeLOC    int      `json:"code_loc"`
	TestLOC    int      `json:"test_loc"`
	Exported   int      `json:"exported"`
	Types      int      `json:"types"`
	Interfaces int      `json:"interfaces"`
	Structs    int      `json:"structs"`
	Funcs      int      `json:"funcs"`
	Methods    int      `json:"methods"`
	Ca         int      `json:"ca"`
	Ce         int      `json:"ce"`
	CeExt      int      `json:"ce_external_modules"`
	I          float64  `json:"instability"`
	A          float64  `json:"abstractness"`
	D          float64  `json:"distance"`
	Zone       string   `json:"zone,omitempty"`
	TransDeps  int      `json:"transitive_internal_deps"`
	Level      int      `json:"level"`
	Deps       []string `json:"deps"`
	Dependants []string `json:"dependants"`
	Coverage   *float64 `json:"coverage,omitempty"`
	CognitMax  int      `json:"cognit_max"`
	CognitSum  int      `json:"cognit_sum"`
	CognitOver int      `json:"funcs_cognit_over_15"`
	CycloMax   int      `json:"cyclo_max"`
	CycloOver  int      `json:"funcs_cyclo_over_15"`
	MIAvg      *float64 `json:"mi_avg,omitempty"`
	MIMin      *float64 `json:"mi_min,omitempty"`
	LCOM4Max   int      `json:"lcom4_max"`
	BigStruct  string   `json:"largest_struct,omitempty"`
	BigMethods int      `json:"largest_struct_methods"`
	Churn      int      `json:"commits"`
}

type implRec struct {
	Type string `json:"type"`
	Pkg  string `json:"pkg"`
	Test bool   `json:"test"`
	Pos  string `json:"pos"`
}

type ifaceRec struct {
	Key           string    `json:"key"`
	Pkg           string    `json:"pkg"`
	Name          string    `json:"name"`
	Pos           string    `json:"pos"`
	Exported      bool      `json:"exported"`
	Methods       int       `json:"methods"`
	Embeds        int       `json:"embeds"`
	Generic       bool      `json:"generic"`
	Impls         []implRec `json:"impls"`
	ProdConsumers []string  `json:"prod_consumers"`
	TestConsumers []string  `json:"test_consumers"`
	Placement     string    `json:"placement"`
	Flags         []string  `json:"flags"`
}

type structRec struct {
	Pkg      string  `json:"pkg"`
	Name     string  `json:"name"`
	Pos      string  `json:"pos"`
	Fields   int     `json:"fields"`
	Methods  int     `json:"methods"`
	LCOM4    int     `json:"lcom4"`
	LCOMHS   float64 `json:"lcom_hs"`
	Isolated int     `json:"methods_touching_no_field"`
	// LCOM4Core ignores cross-cutting fields (see crossCutting: the
	// logger, the mutex, the config) that glue unrelated method groups together; Clusters are its
	// components for structs with 20+ methods: the candidate pieces of a split.
	LCOM4Core int       `json:"lcom4_core"`
	CrossCut  []string  `json:"cross_cutting_fields,omitempty"`
	Clusters  []cluster `json:"clusters,omitempty"`
	// Files: for structs with 50+ methods, which non-cross-cutting fields the methods of each
	// file touch: the seams along which the struct can be cut.
	Files map[string]*fileUse `json:"files,omitempty"`
}

type fileUse struct {
	Methods int      `json:"methods"`
	Fields  []string `json:"fields"`
}

// crossCutting: a field used by more than a quarter of the methods (a tenth for structs with 20+
// methods, whose logger and mutex alone would otherwise glue every group together).
func crossCutting(users, methods int) bool {
	switch {
	case methods >= 20:
		return users*10 > methods
	case methods >= 8:
		return users*4 > methods
	}
	return false
}

type cluster struct {
	Methods []string `json:"methods"`
	Fields  []string `json:"fields"`
}

type funcRec struct {
	Pkg   string `json:"pkg"`
	Name  string `json:"name"`
	Pos   string `json:"pos"`
	Lines int    `json:"lines"`
}

type layerRule struct {
	Name      string   `json:"name"`
	Match     []string `json:"match"`
	MayImport []string `json:"may_import"`
	re        []*regexp.Regexp
}

type rules struct {
	Layers []*layerRule `json:"layers"`
}

var (
	root, out, rulesPath, coverPath, cognitPath, cycloPath, astmPath, churnPath, baselinePath, gatePath, duplPath string
	fset                                                                                                          *token.FileSet
	module                                                                                                        string
)

func main() {
	flag.StringVar(&root, "root", ".", "module root")
	flag.StringVar(&out, "out", "raw", "output directory")
	flag.StringVar(&rulesPath, "rules", "", "layer rules (json)")
	flag.StringVar(&coverPath, "cover", "", "output of go test -cover")
	flag.StringVar(&cognitPath, "gocognit", "", "output of gocognit -over 0")
	flag.StringVar(&cycloPath, "gocyclo", "", "output of gocyclo -over 0")
	flag.StringVar(&astmPath, "astm", "", "ast-metrics report.json")
	flag.StringVar(&churnPath, "churn", "", "lines \"<commits> <package dir>\" (git log)")
	flag.StringVar(&baselinePath, "baseline", "", "earlier metrics.json: write delta.md")
	flag.StringVar(&gatePath, "gate", "", "thresholds (json): exit 1 when broken")
	flag.StringVar(&duplPath, "dupl", "", "output of dupl -plumbing (counts clone groups for the gate)")
	flag.Parse()
	root, _ = filepath.Abs(root)
	must(os.MkdirAll(out, 0o755))

	fset = token.NewFileSet()
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedImports | packages.NeedDeps |
			packages.NeedTypes | packages.NeedSyntax | packages.NeedTypesInfo | packages.NeedModule,
		Dir: root, Tests: true, Fset: fset,
	}
	all, err := packages.Load(cfg, "./...")
	must(err)
	for _, p := range all {
		if p.Module != nil && p.Module.Main {
			module = p.Module.Path
			break
		}
	}
	if module == "" {
		log.Fatal("main module not found")
	}

	var prod []*packages.Package // one per import path, production variant
	var variants []*packages.Package
	for _, p := range all {
		if !inModule(p.PkgPath) && !inModule(strings.TrimSuffix(p.PkgPath, "_test")) {
			continue
		}
		if strings.HasSuffix(p.ID, ".test") {
			continue // generated test main
		}
		variants = append(variants, p)
		if p.ID == p.PkgPath {
			prod = append(prod, p)
		}
	}
	sort.Slice(prod, func(i, j int) bool { return prod[i].PkgPath < prod[j].PkgPath })

	var rs rules
	if rulesPath != "" {
		b, err := os.ReadFile(rulesPath)
		must(err)
		must(json.Unmarshal(b, &rs))
		for _, l := range rs.Layers {
			for _, m := range l.Match {
				l.re = append(l.re, regexp.MustCompile(m))
			}
		}
	}

	metrics := map[string]*pkgMetrics{}
	for _, p := range prod {
		m := &pkgMetrics{Path: rel(p.PkgPath), Generated: strings.HasPrefix(rel(p.PkgPath), "gen/")}
		m.Layer = layerOf(&rs, m.Path)
		sizeOf(p, m)
		metrics[m.Path] = m
	}
	// Test files: in-package test variant plus external _test package.
	for _, p := range variants {
		if p.ID == p.PkgPath {
			continue
		}
		m := metrics[rel(strings.TrimSuffix(p.PkgPath, "_test"))]
		if m == nil {
			continue
		}
		for _, f := range p.GoFiles {
			if strings.HasSuffix(f, "_test.go") && !seenTestFile[f] {
				seenTestFile[f] = true
				m.TestFiles++
				phys, _ := countLines(f)
				m.TestLOC += phys
			}
		}
	}

	graph(prod, metrics)
	ifaces := interfaces(prod, variants)
	structs, funcs := cohesion(prod, metrics)
	mergeCover(metrics)
	mergeComplexity(metrics)
	mergeAstMetrics(metrics)
	mergeChurn()
	viol := violations(&rs, metrics)

	var list []*pkgMetrics
	for _, m := range metrics {
		list = append(list, m)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Path < list[j].Path })
	writeJSON("metrics.json", list)
	writeJSON("interfaces.json", ifaces)
	writeJSON("structs.json", structs)
	writeJSON("violations.json", viol)
	writePackagesMD(list)
	writeInterfacesMD(ifaces)
	writeStructsMD(structs, funcs)
	writeGraphMD(list, viol)
	writeDSM(list)
	writeDot(list, &rs)
	t := totalsOf(list, len(viol), ifaces)
	writeJSON("totals.json", t)
	fmt.Fprintf(os.Stderr, "archscan: %d packages (%d code LOC), %d interfaces (%d with 6+ methods), %d structs with >=2 methods, %d functions with cognitive complexity > 15, %d layer violations\n",
		t.Packages, t.CodeLOC, t.Interfaces, t.FatInterfaces, len(structs), t.CognitOver, len(viol))
	if baselinePath != "" {
		compare(baselinePath, list, len(viol))
	}
	if gatePath != "" {
		if fails := checkGate(gatePath, list, len(viol), structs, ifaces, duplGroups()); len(fails) > 0 {
			fmt.Fprintln(os.Stderr, "archscan: gate failed:\n  "+strings.Join(fails, "\n  "))
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, "archscan: gate passed")
	}
}

var seenTestFile = map[string]bool{}

// duplGroups counts clone groups in `dupl -plumbing` output ("a: duplicate of b" per line):
// fragments linked by such lines form one group.
func duplGroups() int {
	if duplPath == "" {
		return 0
	}
	b, err := os.ReadFile(duplPath)
	must(err)
	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		if parent[x] == "" || parent[x] == x {
			parent[x] = x
			return x
		}
		parent[x] = find(parent[x])
		return parent[x]
	}
	for _, line := range strings.Split(string(b), "\n") {
		a, c, ok := strings.Cut(line, ": duplicate of ")
		if !ok {
			continue
		}
		parent[find(a)] = find(c)
	}
	roots := map[string]bool{}
	for x := range parent {
		roots[find(x)] = true
	}
	return len(roots)
}

func inModule(path string) bool { return path == module || strings.HasPrefix(path, module+"/") }
func rel(path string) string    { return strings.TrimPrefix(strings.TrimPrefix(path, module), "/") }
func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func pos(p token.Pos) string {
	ps := fset.Position(p)
	r, err := filepath.Rel(root, ps.Filename)
	if err != nil {
		r = ps.Filename
	}
	return fmt.Sprintf("%s:%d", r, ps.Line)
}

func isTestFile(p token.Pos) bool { return strings.HasSuffix(fset.Position(p).Filename, "_test.go") }

func layerOf(rs *rules, path string) string {
	for _, l := range rs.Layers {
		for _, re := range l.re {
			if re.MatchString(path) {
				return l.Name
			}
		}
	}
	return ""
}

// countLines returns physical lines and lines that hold a token other than a comment.
func countLines(filename string) (phys, code int) {
	src, err := os.ReadFile(filename)
	if err != nil {
		return 0, 0
	}
	phys = strings.Count(string(src), "\n")
	f := token.NewFileSet().AddFile(filename, -1, len(src))
	var s scanner.Scanner
	s.Init(f, src, nil, 0)
	lines := map[int]bool{}
	for {
		p, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if tok == token.SEMICOLON && lit == "\n" {
			continue
		}
		lines[f.Line(p)] = true
	}
	return phys, len(lines)
}

func sizeOf(p *packages.Package, m *pkgMetrics) {
	for _, f := range p.GoFiles {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		m.Files++
		phys, code := countLines(f)
		m.LOC += phys
		m.CodeLOC += code
	}
	sc := p.Types.Scope()
	for _, name := range sc.Names() {
		obj := sc.Lookup(name)
		if obj.Exported() {
			m.Exported++
		}
		switch o := obj.(type) {
		case *types.Func:
			m.Funcs++
		case *types.TypeName:
			if o.IsAlias() {
				continue
			}
			m.Types++
			named, _ := o.Type().(*types.Named)
			if named == nil {
				continue
			}
			switch named.Underlying().(type) {
			case *types.Interface:
				m.Interfaces++
			case *types.Struct:
				m.Structs++
			}
			for i := 0; i < named.NumMethods(); i++ {
				m.Methods++
				if o.Exported() && named.Method(i).Exported() {
					m.Exported++
				}
			}
		}
	}
}

func graph(prod []*packages.Package, metrics map[string]*pkgMetrics) {
	deps := map[string]map[string]bool{}
	for _, p := range prod {
		from := rel(p.PkgPath)
		deps[from] = map[string]bool{}
		ext := map[string]bool{}
		for path, imp := range p.Imports {
			if inModule(path) {
				deps[from][rel(path)] = true
				continue
			}
			if imp.Module != nil {
				ext[imp.Module.Path] = true
			}
		}
		metrics[from].CeExt = len(ext)
	}
	for from, ds := range deps {
		m := metrics[from]
		for to := range ds {
			m.Deps = append(m.Deps, to)
			if t := metrics[to]; t != nil {
				t.Dependants = append(t.Dependants, from)
			}
		}
	}
	level := map[string]int{}
	var lvl func(string) int
	lvl = func(p string) int {
		if v, ok := level[p]; ok {
			return v
		}
		level[p] = 0
		best := 0
		for d := range deps[p] {
			if v := lvl(d) + 1; v > best {
				best = v
			}
		}
		level[p] = best
		return best
	}
	for p, m := range metrics {
		sort.Strings(m.Deps)
		sort.Strings(m.Dependants)
		m.Ce = len(m.Deps)
		m.Ca = len(m.Dependants)
		if m.Ca+m.Ce > 0 {
			m.I = round(float64(m.Ce) / float64(m.Ca+m.Ce))
		}
		if m.Types > 0 {
			m.A = round(float64(m.Interfaces) / float64(m.Types))
		}
		m.D = round(math.Abs(m.A + m.I - 1))
		if m.Ca > 0 || m.Ce > 0 {
			switch {
			case m.D >= 0.7 && m.A+m.I < 1 && m.Ca >= 3:
				m.Zone = "pain"
			case m.D >= 0.7 && m.A+m.I > 1:
				m.Zone = "uselessness"
			}
		}
		seen := map[string]bool{}
		var walk func(string)
		walk = func(x string) {
			for d := range deps[x] {
				if !seen[d] {
					seen[d] = true
					walk(d)
				}
			}
		}
		walk(p)
		m.TransDeps = len(seen)
		m.Level = lvl(p)
	}
}

func round(f float64) float64 { return math.Round(f*100) / 100 }

// scopeInterfaces lists the module's non-generated named interfaces visible from pkg (itself
// and everything it imports, transitively), keyed by "pkgpath.Name", as objects of pkg's own
// type universe so types.Implements compares like with like.
func scopeInterfaces(tp *types.Package) map[string]*types.TypeName {
	out := map[string]*types.TypeName{}
	seen := map[*types.Package]bool{}
	var walk func(*types.Package)
	walk = func(q *types.Package) {
		if seen[q] {
			return
		}
		seen[q] = true
		path := strings.TrimSuffix(q.Path(), "_test")
		if inModule(path) && !strings.HasPrefix(rel(path), "gen/") {
			sc := q.Scope()
			for _, n := range sc.Names() {
				tn, ok := sc.Lookup(n).(*types.TypeName)
				if !ok || tn.IsAlias() {
					continue
				}
				if _, ok := tn.Type().Underlying().(*types.Interface); ok {
					out[path+"."+n] = tn
				}
			}
		}
		for _, imp := range q.Imports() {
			if inModule(strings.TrimSuffix(imp.Path(), "_test")) {
				walk(imp)
			}
		}
	}
	walk(tp)
	return out
}

func interfaces(prod, variants []*packages.Package) []*ifaceRec {
	recs := map[string]*ifaceRec{}
	for _, p := range prod {
		if strings.HasPrefix(rel(p.PkgPath), "gen/") {
			continue
		}
		sc := p.Types.Scope()
		for _, n := range sc.Names() {
			tn, ok := sc.Lookup(n).(*types.TypeName)
			if !ok || tn.IsAlias() {
				continue
			}
			it, ok := tn.Type().Underlying().(*types.Interface)
			if !ok {
				continue
			}
			named := tn.Type().(*types.Named)
			recs[p.PkgPath+"."+n] = &ifaceRec{
				Key: rel(p.PkgPath) + "." + n, Pkg: rel(p.PkgPath), Name: n, Pos: pos(tn.Pos()),
				Exported: tn.Exported(), Methods: it.NumMethods(), Embeds: it.NumEmbeddeds(),
				Generic: named.TypeParams().Len() > 0 || !it.IsMethodSet(),
			}
		}
	}
	// Production variants share one type universe, so a production type is checked against every
	// production interface, also those of packages it does not import (the Go idiom: the consumer
	// declares the interface, the producer never names it). A test-variant fake is checked
	// against what its own universe can see.
	prodIfaces := map[string]*types.TypeName{}
	for _, p := range prod {
		for k, v := range scopeInterfaces(p.Types) {
			if strings.HasPrefix(k, p.PkgPath+".") {
				prodIfaces[k] = v
			}
		}
	}
	seenImpl := map[string]map[string]bool{}
	prodCons := map[string]map[string]bool{}
	testCons := map[string]map[string]bool{}
	for _, v := range variants {
		vpath := strings.TrimSuffix(v.PkgPath, "_test")
		isProdVariant := v.ID == v.PkgPath
		visible := scopeInterfaces(v.Types)
		if isProdVariant {
			visible = prodIfaces
		}
		// implementations: package-level named concrete types declared in this variant
		for id, obj := range v.TypesInfo.Defs {
			tn, ok := obj.(*types.TypeName)
			if !ok || tn.IsAlias() || tn.Parent() != v.Types.Scope() {
				continue
			}
			test := isTestFile(id.Pos())
			if !isProdVariant && !test {
				continue // production type already seen in the production variant
			}
			named, ok := tn.Type().(*types.Named)
			if !ok || named.TypeParams().Len() > 0 {
				continue
			}
			if _, isIface := named.Underlying().(*types.Interface); isIface {
				continue
			}
			for key, itn := range visible {
				r := recs[key]
				if r == nil || r.Generic {
					continue
				}
				it := itn.Type().Underlying().(*types.Interface)
				if it.NumMethods() == 0 {
					continue
				}
				if !types.Implements(named, it) && !types.Implements(types.NewPointer(named), it) {
					continue
				}
				p := pos(tn.Pos())
				if seenImpl[key] == nil {
					seenImpl[key] = map[string]bool{}
				}
				if seenImpl[key][p] {
					continue
				}
				seenImpl[key][p] = true
				r.Impls = append(r.Impls, implRec{Type: tn.Name(), Pkg: rel(vpath), Test: test, Pos: p})
			}
		}
		// consumers
		for id, obj := range v.TypesInfo.Uses {
			tn, ok := obj.(*types.TypeName)
			if !ok || tn.Pkg() == nil {
				continue
			}
			key := strings.TrimSuffix(tn.Pkg().Path(), "_test") + "." + tn.Name()
			if recs[key] == nil {
				continue
			}
			target := prodCons
			if isTestFile(id.Pos()) {
				target = testCons
			}
			if target[key] == nil {
				target[key] = map[string]bool{}
			}
			target[key][rel(vpath)] = true
		}
	}
	var list []*ifaceRec
	for key, r := range recs {
		r.ProdConsumers = keys(prodCons[key])
		r.TestConsumers = keys(testCons[key])
		sort.Slice(r.Impls, func(i, j int) bool { return r.Impls[i].Pos < r.Impls[j].Pos })
		classify(r)
		list = append(list, r)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Key < list[j].Key })
	return list
}

func keys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func classify(r *ifaceRec) {
	var prodImpls, testImpls int
	implPkgs := map[string]bool{}
	for _, im := range r.Impls {
		if im.Test {
			testImpls++
		} else {
			prodImpls++
			implPkgs[im.Pkg] = true
		}
	}
	usedHere, usedElsewhere := false, false
	for _, c := range r.ProdConsumers {
		if c == r.Pkg {
			usedHere = true
		} else {
			usedElsewhere = true
		}
	}
	implHere, implElsewhere := implPkgs[r.Pkg], false
	for p := range implPkgs {
		if p != r.Pkg {
			implElsewhere = true
		}
	}
	switch {
	case r.Generic:
		r.Placement = "constraint/generic"
	case len(r.ProdConsumers) == 0 && len(r.TestConsumers) == 0:
		r.Placement = "unused"
	case implElsewhere && !implHere && usedHere:
		r.Placement = "consumer-side"
	case implElsewhere && implHere:
		r.Placement = "mixed"
	case implHere && !implElsewhere && usedElsewhere:
		r.Placement = "producer-side"
	case implHere && !implElsewhere:
		r.Placement = "package-internal"
	case prodImpls == 0 && usedHere:
		r.Placement = "consumer-side (no module impl)"
	default:
		r.Placement = "other"
	}
	switch {
	case prodImpls == 0 && testImpls == 0:
		r.Flags = append(r.Flags, "no-impl-in-module")
	case prodImpls == 0:
		r.Flags = append(r.Flags, "test-only-impls")
	case prodImpls == 1 && testImpls == 0:
		r.Flags = append(r.Flags, "single-impl")
	case prodImpls == 1:
		r.Flags = append(r.Flags, "single-impl+fakes")
	}
	if r.Methods >= 6 {
		r.Flags = append(r.Flags, "fat")
	}
	if len(r.ProdConsumers) == 0 && len(r.TestConsumers) > 0 {
		r.Flags = append(r.Flags, "test-only-use")
	}
}

type unionFind []int

func (u unionFind) find(i int) int {
	for u[i] != i {
		u[i] = u[u[i]]
		i = u[i]
	}
	return i
}
func (u unionFind) union(a, b int) { u[u.find(a)] = u.find(b) }

func cohesion(prod []*packages.Package, metrics map[string]*pkgMetrics) ([]*structRec, []*funcRec) {
	var structs []*structRec
	var funcs []*funcRec
	for _, p := range prod {
		if strings.HasPrefix(rel(p.PkgPath), "gen/") {
			continue
		}
		type methodUse struct {
			name   string
			file   string
			fields map[string]bool
			calls  map[string]bool
		}
		byType := map[string][]*methodUse{}
		for _, f := range p.Syntax {
			if isTestFile(f.Pos()) {
				continue
			}
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				name := fd.Name.Name
				lines := fset.Position(fd.End()).Line - fset.Position(fd.Pos()).Line + 1
				if fd.Recv == nil || len(fd.Recv.List) == 0 {
					funcs = append(funcs, &funcRec{Pkg: rel(p.PkgPath), Name: name, Pos: pos(fd.Pos()), Lines: lines})
					continue
				}
				recvType := p.TypesInfo.TypeOf(fd.Recv.List[0].Type)
				if ptr, ok := recvType.(*types.Pointer); ok {
					recvType = ptr.Elem()
				}
				named, ok := recvType.(*types.Named)
				if !ok {
					continue
				}
				tname := named.Obj().Name()
				funcs = append(funcs, &funcRec{Pkg: rel(p.PkgPath), Name: "(" + tname + ")." + name, Pos: pos(fd.Pos()), Lines: lines})
				mu := &methodUse{name: name, file: filepath.Base(fset.Position(fd.Pos()).Filename), fields: map[string]bool{}, calls: map[string]bool{}}
				byType[tname] = append(byType[tname], mu)
				if len(fd.Recv.List[0].Names) == 0 {
					continue
				}
				recvObj := p.TypesInfo.Defs[fd.Recv.List[0].Names[0]]
				if recvObj == nil {
					continue
				}
				st, _ := named.Underlying().(*types.Struct)
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					se, ok := n.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					x, ok := se.X.(*ast.Ident)
					if !ok || p.TypesInfo.Uses[x] != recvObj {
						return true
					}
					sel := p.TypesInfo.Selections[se]
					if sel == nil {
						return true
					}
					idx := sel.Index()
					switch {
					case sel.Kind() == types.FieldVal && st != nil:
						mu.fields[st.Field(idx[0]).Name()] = true
					case sel.Kind() == types.MethodVal && len(idx) == 1:
						mu.calls[se.Sel.Name] = true
					case sel.Kind() == types.MethodVal && st != nil:
						mu.fields[st.Field(idx[0]).Name()] = true // promoted from an embedded field
					}
					return true
				})
			}
		}
		for tname, ms := range byType {
			obj, _ := p.Types.Scope().Lookup(tname).(*types.TypeName)
			if obj == nil {
				continue
			}
			st, ok := obj.Type().Underlying().(*types.Struct)
			if !ok || len(ms) < 2 {
				continue
			}
			idx := map[string]int{}
			for i, m := range ms {
				idx[m.name] = i
			}
			u := make(unionFind, len(ms))
			for i := range u {
				u[i] = i
			}
			fieldUsers := map[string][]int{}
			isolated := 0
			for i, m := range ms {
				for f := range m.fields {
					fieldUsers[f] = append(fieldUsers[f], i)
				}
				for c := range m.calls {
					if j, ok := idx[c]; ok {
						u.union(i, j)
					}
				}
				if len(m.fields) == 0 && len(m.calls) == 0 {
					isolated++
				}
			}
			for _, users := range fieldUsers {
				for _, j := range users[1:] {
					u.union(users[0], j)
				}
			}
			comps := map[int]bool{}
			for i := range ms {
				comps[u.find(i)] = true
			}
			hs := -1.0 // undefined: no fields
			if a := st.NumFields(); a > 0 && len(ms) > 1 {
				sum := 0
				for i := 0; i < a; i++ {
					sum += len(fieldUsers[st.Field(i).Name()])
				}
				hs = round((float64(sum)/float64(a) - float64(len(ms))) / (1 - float64(len(ms))))
			}
			rec := &structRec{Pkg: rel(p.PkgPath), Name: tname, Pos: pos(obj.Pos()), Fields: st.NumFields(),
				Methods: len(ms), LCOM4: len(comps), LCOMHS: hs, Isolated: isolated}
			// core components: drop cross-cutting fields
			cu := make(unionFind, len(ms))
			for i := range cu {
				cu[i] = i
			}
			for i, m := range ms {
				for c := range m.calls {
					if j, ok := idx[c]; ok {
						cu.union(i, j)
					}
				}
			}
			coreFields := map[string]bool{}
			for f, users := range fieldUsers {
				if crossCutting(len(users), len(ms)) {
					rec.CrossCut = append(rec.CrossCut, f)
					continue
				}
				coreFields[f] = true
				for _, j := range users[1:] {
					cu.union(users[0], j)
				}
			}
			sort.Strings(rec.CrossCut)
			groups := map[int]*cluster{}
			for i, m := range ms {
				r := cu.find(i)
				if groups[r] == nil {
					groups[r] = &cluster{}
				}
				groups[r].Methods = append(groups[r].Methods, m.name)
				for f := range m.fields {
					if coreFields[f] && !slices.Contains(groups[r].Fields, f) {
						groups[r].Fields = append(groups[r].Fields, f)
					}
				}
			}
			rec.LCOM4Core = len(groups)
			if len(ms) >= 50 {
				rec.Files = map[string]*fileUse{}
				for _, m := range ms {
					fu := rec.Files[m.file]
					if fu == nil {
						fu = &fileUse{}
						rec.Files[m.file] = fu
					}
					fu.Methods++
					for f := range m.fields {
						if coreFields[f] && !slices.Contains(fu.Fields, f) {
							fu.Fields = append(fu.Fields, f)
						}
					}
					sort.Strings(fu.Fields)
				}
			}
			if len(ms) >= 20 {
				for _, g := range groups {
					sort.Strings(g.Methods)
					sort.Strings(g.Fields)
					rec.Clusters = append(rec.Clusters, *g)
				}
				sort.Slice(rec.Clusters, func(i, j int) bool { return len(rec.Clusters[i].Methods) > len(rec.Clusters[j].Methods) })
			}
			structs = append(structs, rec)
			m := metrics[rec.Pkg]
			if rec.LCOM4 > m.LCOM4Max {
				m.LCOM4Max = rec.LCOM4
			}
			if rec.Methods > m.BigMethods {
				m.BigMethods, m.BigStruct = rec.Methods, rec.Name
			}
		}
	}
	sort.Slice(structs, func(i, j int) bool { return structs[i].Methods > structs[j].Methods })
	sort.Slice(funcs, func(i, j int) bool { return funcs[i].Lines > funcs[j].Lines })
	return structs, funcs
}

func mergeCover(metrics map[string]*pkgMetrics) {
	if coverPath == "" {
		return
	}
	b, err := os.ReadFile(coverPath)
	must(err)
	re := regexp.MustCompile(`(\S+)\s.*coverage: ([0-9.]+)% of statements`)
	for _, line := range strings.Split(string(b), "\n") {
		mm := re.FindStringSubmatch(line)
		if mm == nil {
			continue
		}
		fields := strings.Fields(line)
		path := ""
		for _, f := range fields {
			if inModule(f) {
				path = rel(f)
			}
		}
		if m := metrics[path]; m != nil {
			v, _ := strconv.ParseFloat(mm[2], 64)
			m.Coverage = &v
		}
	}
}

// complexity lines: "<score> <pkg> <func> <file>:<line>:<col>"
func readComplexity(path string, apply func(m *pkgMetrics, score int)) {
	if path == "" {
		return
	}
	b, err := os.ReadFile(path)
	must(err)
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || strings.Contains(f[len(f)-1], "_test.go") {
			continue
		}
		score, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		file := strings.SplitN(f[len(f)-1], ":", 2)[0]
		if m := metricsByDir[filepath.Dir(file)]; m != nil {
			apply(m, score)
		}
	}
}

var metricsByDir = map[string]*pkgMetrics{}

func mergeComplexity(metrics map[string]*pkgMetrics) {
	for _, m := range metrics {
		metricsByDir[m.Path] = m
	}
	readComplexity(cognitPath, func(m *pkgMetrics, s int) {
		m.CognitSum += s
		if s > m.CognitMax {
			m.CognitMax = s
		}
		if s > 15 {
			m.CognitOver++
		}
	})
	readComplexity(cycloPath, func(m *pkgMetrics, s int) {
		if s > m.CycloMax {
			m.CycloMax = s
		}
		if s > 15 {
			m.CycloOver++
		}
	})
}

func mergeChurn() {
	if churnPath == "" {
		return
	}
	b, err := os.ReadFile(churnPath)
	must(err)
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		if m := metricsByDir[f[1]]; m != nil {
			m.Churn, _ = strconv.Atoi(f[0])
		}
	}
}

func mergeAstMetrics(metrics map[string]*pkgMetrics) {
	if astmPath == "" {
		return
	}
	b, err := os.ReadFile(astmPath)
	must(err)
	var rep struct {
		ConcernedFiles []struct {
			Path   string `json:"path"`
			Volume struct {
				Loc int `json:"loc"`
			} `json:"volume"`
			Maintainability struct {
				MI float64 `json:"maintainabilityIndex"`
			} `json:"maintainability"`
		} `json:"concernedFiles"`
	}
	must(json.Unmarshal(b, &rep))
	type acc struct{ sum, w, min float64 }
	accs := map[string]*acc{}
	for _, f := range rep.ConcernedFiles {
		dir := filepath.Dir(f.Path)
		var m *pkgMetrics
		for d, pm := range metricsByDir {
			if dir == d || strings.HasSuffix(dir, "/"+d) {
				m = pm
				break
			}
		}
		if m == nil || f.Volume.Loc == 0 || f.Maintainability.MI <= 0 { // MI 0 = ast-metrics could not parse the file
			continue
		}
		a := accs[m.Path]
		if a == nil {
			a = &acc{min: math.Inf(1)}
			accs[m.Path] = a
		}
		a.sum += f.Maintainability.MI * float64(f.Volume.Loc)
		a.w += float64(f.Volume.Loc)
		a.min = math.Min(a.min, f.Maintainability.MI)
	}
	for p, a := range accs {
		avg, mn := round(a.sum/a.w), round(a.min)
		metrics[p].MIAvg, metrics[p].MIMin = &avg, &mn
	}
}

type violation struct {
	From      string `json:"from"`
	To        string `json:"to"`
	FromLayer string `json:"from_layer"`
	ToLayer   string `json:"to_layer"`
}

func violations(rs *rules, metrics map[string]*pkgMetrics) []violation {
	allowed := map[string]map[string]bool{}
	for _, l := range rs.Layers {
		allowed[l.Name] = map[string]bool{l.Name: true}
		for _, x := range l.MayImport {
			allowed[l.Name][x] = true
		}
	}
	var out []violation
	for _, m := range metrics {
		for _, d := range m.Deps {
			to := metrics[d]
			if to == nil || m.Layer == "" || to.Layer == "" {
				continue
			}
			if !allowed[m.Layer][to.Layer] && !allowed[m.Layer]["*"] {
				out = append(out, violation{From: m.Path, To: d, FromLayer: m.Layer, ToLayer: to.Layer})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].From+out[i].To < out[j].From+out[j].To })
	return out
}

func writeJSON(name string, v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	must(err)
	must(os.WriteFile(filepath.Join(out, name), append(b, '\n'), 0o644))
}

func optF(f *float64) string {
	if f == nil {
		return "—"
	}
	return strconv.FormatFloat(*f, 'f', 1, 64)
}

func writePackagesMD(list []*pkgMetrics) {
	var b strings.Builder
	b.WriteString("# Package metrics (generated by archscan)\n\n")
	b.WriteString("Ca/Ce count packages of this module only (production imports). A = interfaces / named types; ")
	b.WriteString("D = |A + I − 1|. Zone: pain = D ≥ 0.7 below the main sequence with Ca ≥ 3; uselessness = D ≥ 0.7 above it. ")
	b.WriteString("Cognit/cyclo columns: max per function and number of functions over 15. MI: ast-metrics maintainability index, LOC-weighted average and worst file. LCOM4: worst struct.\n\n")
	b.WriteString("| package | layer | files | code LOC | test LOC | exported | types | ifaces | Ca | Ce | Ce ext | I | A | D | zone | level | commits | cover % | cognit max | >15 | cyclo max | MI avg | MI min | LCOM4 max | biggest struct (methods) |\n")
	b.WriteString("|---|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|--:|---|--:|--:|--:|--:|--:|--:|--:|--:|--:|---|\n")
	for _, m := range list {
		if m.Generated {
			continue
		}
		big := ""
		if m.BigStruct != "" {
			big = fmt.Sprintf("%s (%d)", m.BigStruct, m.BigMethods)
		}
		fmt.Fprintf(&b, "| %s | %s | %d | %d | %d | %d | %d | %d | %d | %d | %d | %.2f | %.2f | %.2f | %s | %d | %d | %s | %d | %d | %d | %s | %s | %d | %s |\n",
			m.Path, m.Layer, m.Files, m.CodeLOC, m.TestLOC, m.Exported, m.Types, m.Interfaces, m.Ca, m.Ce, m.CeExt,
			m.I, m.A, m.D, m.Zone, m.Level, m.Churn, optF(m.Coverage), m.CognitMax, m.CognitOver, m.CycloMax,
			optF(m.MIAvg), optF(m.MIMin), m.LCOM4Max, big)
	}
	must(os.WriteFile(filepath.Join(out, "packages.md"), []byte(b.String()), 0o644))
}

func writeInterfacesMD(list []*ifaceRec) {
	var b strings.Builder
	b.WriteString("# Interfaces of the module (generated by archscan)\n\n")
	b.WriteString("Implementations are named types of this module (production and `_test.go` fakes) whose value or pointer satisfies the interface; func adapters and types from other modules are not counted. Consumers are packages that name the interface.\n\n")
	counts := map[string]int{}
	for _, r := range list {
		counts[r.Placement]++
		for _, f := range r.Flags {
			counts["flag:"+f]++
		}
	}
	b.WriteString("| placement / flag | count |\n|---|--:|\n")
	for _, k := range keysInt(counts) {
		fmt.Fprintf(&b, "| %s | %d |\n", k, counts[k])
	}
	b.WriteString("\n| interface | methods | placement | flags | prod impls | test impls | prod consumers | declared |\n|---|--:|---|---|---|---|---|---|\n")
	for _, r := range list {
		var pi, ti []string
		for _, im := range r.Impls {
			s := im.Type
			if im.Pkg != r.Pkg {
				s = im.Pkg + "." + im.Type
			}
			if im.Test {
				ti = append(ti, s)
			} else {
				pi = append(pi, s)
			}
		}
		fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | %s | %s | %s |\n", r.Key, r.Methods, r.Placement,
			strings.Join(r.Flags, ", "), strings.Join(pi, ", "), strings.Join(ti, ", "),
			strings.Join(r.ProdConsumers, ", "), r.Pos)
	}
	must(os.WriteFile(filepath.Join(out, "interfaces.md"), []byte(b.String()), 0o644))
}

func keysInt(m map[string]int) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func writeStructsMD(structs []*structRec, funcs []*funcRec) {
	var b strings.Builder
	b.WriteString("# Struct cohesion and function length (generated by archscan)\n\n")
	b.WriteString("LCOM4 = connected components of a struct's methods, linked when they share a field or one calls the other (1 = cohesive; >1 = the struct holds that many unrelated responsibilities; methods touching no field count as their own component). LCOM-HS = Henderson-Sellers, 0 = every method uses every field, 1 = no field shared; >1 possible when few methods.\n\n")
	b.WriteString("## Structs with at least 8 methods, by method count\n\nLCOM4 core: the same after dropping cross-cutting fields (used by more than a quarter of the methods; a tenth for structs with 20+ methods).\n\n| struct | fields | methods | LCOM4 | LCOM4 core | LCOM-HS | methods touching no field | cross-cutting fields | declared |\n|---|--:|--:|--:|--:|--:|--:|---|---|\n")
	for _, s := range structs {
		if s.Methods < 8 {
			continue
		}
		fmt.Fprintf(&b, "| %s.%s | %d | %d | %d | %d | %.2f | %d | %s | %s |\n", s.Pkg, s.Name, s.Fields, s.Methods, s.LCOM4, s.LCOM4Core, s.LCOMHS, s.Isolated, strings.Join(s.CrossCut, ", "), s.Pos)
	}
	b.WriteString("\n## Structs with LCOM4 ≥ 3\n\n| struct | fields | methods | LCOM4 | LCOM-HS | declared |\n|---|--:|--:|--:|--:|---|\n")
	byLCOM := append([]*structRec(nil), structs...)
	sort.SliceStable(byLCOM, func(i, j int) bool { return byLCOM[i].LCOM4 > byLCOM[j].LCOM4 })
	for _, s := range byLCOM {
		if s.LCOM4 < 3 {
			break
		}
		fmt.Fprintf(&b, "| %s.%s | %d | %d | %d | %.2f | %s |\n", s.Pkg, s.Name, s.Fields, s.Methods, s.LCOM4, s.LCOMHS, s.Pos)
	}
	for _, s := range structs {
		if s.Files == nil {
			continue
		}
		fmt.Fprintf(&b, "\n## Seams of %s.%s: fields touched by the methods of each file (cross-cutting: %s)\n\n| file | methods | fields |\n|---|--:|---|\n",
			s.Pkg, s.Name, strings.Join(s.CrossCut, ", "))
		var files []string
		for f := range s.Files {
			files = append(files, f)
		}
		sort.Strings(files)
		for _, f := range files {
			fmt.Fprintf(&b, "| %s | %d | %s |\n", f, s.Files[f].Methods, strings.Join(s.Files[f].Fields, ", "))
		}
	}
	b.WriteString("\n## Longest functions (production code, lines incl. comments)\n\n| function | lines | declared |\n|---|--:|---|\n")
	for i, f := range funcs {
		if i == 40 {
			break
		}
		fmt.Fprintf(&b, "| %s.%s | %d | %s |\n", f.Pkg, f.Name, f.Lines, f.Pos)
	}
	over := map[int]int{}
	for _, f := range funcs {
		switch {
		case f.Lines > 100:
			over[100]++
		case f.Lines > 60:
			over[60]++
		}
	}
	fmt.Fprintf(&b, "\nFunctions longer than 100 lines: %d; 61–100 lines: %d; total functions and methods: %d.\n", over[100], over[60], len(funcs))
	must(os.WriteFile(filepath.Join(out, "structs.md"), []byte(b.String()), 0o644))
}

func writeGraphMD(list []*pkgMetrics, viol []violation) {
	var b strings.Builder
	b.WriteString("# Internal dependency graph (generated by archscan)\n\n")
	b.WriteString("Level = longest import chain down to a package with no internal imports (0 = leaf). Go forbids import cycles, so the graph is a DAG; the level is its layering.\n\n")
	b.WriteString("| package | layer | level | fan-in (Ca) | fan-out (Ce) | transitive deps | imports | imported by |\n|---|---|--:|--:|--:|--:|---|---|\n")
	sorted := append([]*pkgMetrics(nil), list...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Level > sorted[j].Level })
	for _, m := range sorted {
		if m.Generated {
			continue
		}
		fmt.Fprintf(&b, "| %s | %s | %d | %d | %d | %d | %s | %s |\n", m.Path, m.Layer, m.Level, m.Ca, m.Ce, m.TransDeps,
			strings.Join(m.Deps, ", "), strings.Join(m.Dependants, ", "))
	}
	fmt.Fprintf(&b, "\n## Layer-rule violations (%d)\n\n| from | layer | to | layer |\n|---|---|---|---|\n", len(viol))
	for _, v := range viol {
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", v.From, v.FromLayer, v.To, v.ToLayer)
	}
	must(os.WriteFile(filepath.Join(out, "graph.md"), []byte(b.String()), 0o644))
}

func writeDSM(list []*pkgMetrics) {
	var names []string
	idx := map[string]int{}
	for _, m := range list {
		if m.Generated {
			continue
		}
		idx[m.Path] = len(names)
		names = append(names, m.Path)
	}
	f, err := os.Create(filepath.Join(out, "dsm.csv"))
	must(err)
	defer f.Close()
	w := csv.NewWriter(f)
	must(w.Write(append([]string{"row imports column"}, names...)))
	for _, m := range list {
		if m.Generated {
			continue
		}
		row := make([]string, len(names)+1)
		row[0] = m.Path
		for _, d := range m.Deps {
			if j, ok := idx[d]; ok {
				row[j+1] = "1"
			}
		}
		must(w.Write(row))
	}
	w.Flush()
	must(w.Error())
}

func writeDot(list []*pkgMetrics, rs *rules) {
	var b strings.Builder
	b.WriteString("digraph cheshire {\n  rankdir=LR; node [shape=box, fontsize=10];\n")
	for _, m := range list {
		if m.Generated || !strings.HasPrefix(m.Path, "internal/") && !strings.HasPrefix(m.Path, "cmd/cheshire-hub") && !strings.HasPrefix(m.Path, "cmd/cheshire-mcp") {
			continue
		}
		if strings.HasPrefix(m.Path, "internal/audio") || strings.HasPrefix(m.Path, "internal/station") {
			continue
		}
		fmt.Fprintf(&b, "  %q [label=\"%s\\n%s Ca=%d Ce=%d\"];\n", m.Path, m.Path, m.Layer, m.Ca, m.Ce)
		for _, d := range m.Deps {
			if strings.HasPrefix(d, "gen/") {
				continue
			}
			fmt.Fprintf(&b, "  %q -> %q;\n", m.Path, d)
		}
	}
	b.WriteString("}\n")
	must(os.WriteFile(filepath.Join(out, "hub-graph.dot"), []byte(b.String()), 0o644))
}
