package main

// compare.go — before/after: -baseline reads an earlier metrics.json and writes delta.md with the
// module totals and every package whose key numbers moved; -gate reads thresholds and makes the
// run fail (exit 1) when the current numbers break them, so CI can hold the line between steps.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// gate — limits for CI. Zero values are "no limit"; MaxViolations uses -1 for "no limit" so that
// 0 can be enforced.
type gate struct {
	MaxViolations       int                `json:"max_violations"`
	MaxFuncsCognitOver  int                `json:"max_funcs_cognit_over_15"`
	MaxFuncCognitIntern int                `json:"max_func_cognit_internal"` // worst production function under internal/
	MaxDuplGroups       int                `json:"max_dupl_groups"`
	MaxPackageCodeLOC   map[string]int     `json:"max_package_code_loc"`
	MaxCe               map[string]int     `json:"max_ce"`
	MaxStructMethods    map[string]int     `json:"max_struct_methods"`
	MinCoverage         map[string]float64 `json:"min_coverage"`
	MaxInterfaceMethods int                `json:"max_interface_methods"`
	// MaxFatInterfaces — interfaces with 6+ methods; absent = not checked.
	MaxFatInterfaces *int `json:"max_fat_interfaces"`
	// MaxStructFields — fields of a struct, keyed like MaxStructMethods.
	MaxStructFields map[string]int `json:"max_struct_fields"`
	// MaxStructLCOMHS — Henderson-Sellers LCOM of a struct (structs.md: 0 = every method uses every
	// field, 1 = no field shared), keyed like MaxStructMethods.
	MaxStructLCOMHS map[string]float64 `json:"max_struct_lcom_hs"`
	// MaxLevel — longest import chain of a package down to a leaf (graph.md), by package path.
	MaxLevel map[string]int `json:"max_level"`
	// MaxTransDeps — packages of the module a package depends on, transitively, by package path.
	MaxTransDeps map[string]int `json:"max_transitive_deps"`
}

type totals struct {
	Packages, CodeLOC, TestLOC, Violations, CognitOver, Interfaces, FatInterfaces int
}

func totalsOf(list []*pkgMetrics, viol int, ifaces []*ifaceRec) totals {
	t := totals{Violations: viol}
	for _, m := range list {
		if m.Generated {
			continue
		}
		t.Packages++
		t.CodeLOC += m.CodeLOC
		t.TestLOC += m.TestLOC
		t.CognitOver += m.CognitOver
	}
	for _, r := range ifaces {
		t.Interfaces++
		if r.Methods >= 6 {
			t.FatInterfaces++
		}
	}
	return t
}

func compare(baselinePath string, cur []*pkgMetrics, curViol int) {
	b, err := os.ReadFile(baselinePath)
	must(err)
	var base []*pkgMetrics
	must(json.Unmarshal(b, &base))
	old := map[string]*pkgMetrics{}
	for _, m := range base {
		old[m.Path] = m
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "# Metrics delta against %s\n\n", filepath.Base(filepath.Dir(baselinePath))+"/"+filepath.Base(baselinePath))
	sb.WriteString("| package | code LOC | Ca | Ce | D | funcs cognit>15 | cover % | biggest struct methods |\n|---|---|---|---|---|---|---|---|\n")
	f := func(a, b int) string {
		if a == b {
			return fmt.Sprint(b)
		}
		return fmt.Sprintf("%d → %d", a, b)
	}
	ff := func(a, b float64) string {
		if a == b {
			return fmt.Sprintf("%.2f", b)
		}
		return fmt.Sprintf("%.2f → %.2f", a, b)
	}
	cov := func(p *float64) float64 {
		if p == nil {
			return 0
		}
		return *p
	}
	seen := map[string]bool{}
	for _, m := range cur {
		seen[m.Path] = true
		if m.Generated {
			continue
		}
		o := old[m.Path]
		if m.Coverage == nil && o != nil {
			m2 := *m // coverage not measured in this run (SKIP_TESTS): not a change
			m2.Coverage = o.Coverage
			m = &m2
		}
		if o == nil {
			fmt.Fprintf(&sb, "| %s (new) | %d | %d | %d | %.2f | %d | %.1f | %d |\n", m.Path, m.CodeLOC, m.Ca, m.Ce, m.D, m.CognitOver, cov(m.Coverage), m.BigMethods)
			continue
		}
		if o.CodeLOC == m.CodeLOC && o.Ca == m.Ca && o.Ce == m.Ce && o.D == m.D && o.CognitOver == m.CognitOver &&
			cov(o.Coverage) == cov(m.Coverage) && o.BigMethods == m.BigMethods {
			continue
		}
		fmt.Fprintf(&sb, "| %s | %s | %s | %s | %s | %s | %s | %s |\n", m.Path, f(o.CodeLOC, m.CodeLOC), f(o.Ca, m.Ca), f(o.Ce, m.Ce),
			ff(o.D, m.D), f(o.CognitOver, m.CognitOver), ff(cov(o.Coverage), cov(m.Coverage)), f(o.BigMethods, m.BigMethods))
	}
	var gone []string
	for p := range old {
		if !seen[p] {
			gone = append(gone, p)
		}
	}
	sort.Strings(gone)
	for _, p := range gone {
		fmt.Fprintf(&sb, "| %s (removed) | | | | | | | |\n", p)
	}
	fmt.Fprintf(&sb, "\nLayer violations now: %d.\n", curViol)
	must(os.WriteFile(filepath.Join(out, "delta.md"), []byte(sb.String()), 0o644))
}

func checkGate(path string, list []*pkgMetrics, viol int, structs []*structRec, ifaces []*ifaceRec, duplGroups int) []string {
	b, err := os.ReadFile(path)
	must(err)
	g := gate{MaxViolations: -1}
	must(json.Unmarshal(b, &g))
	var fails []string
	t := totalsOf(list, viol, ifaces)
	if g.MaxViolations >= 0 && viol > g.MaxViolations {
		fails = append(fails, fmt.Sprintf("layer violations %d > %d", viol, g.MaxViolations))
	}
	if g.MaxFuncsCognitOver > 0 && t.CognitOver > g.MaxFuncsCognitOver {
		fails = append(fails, fmt.Sprintf("production functions with cognitive complexity > 15: %d > %d", t.CognitOver, g.MaxFuncsCognitOver))
	}
	if g.MaxFuncCognitIntern > 0 {
		for _, m := range list {
			if strings.HasPrefix(m.Path, "internal/") && m.CognitMax > g.MaxFuncCognitIntern {
				fails = append(fails, fmt.Sprintf("%s: a function with cognitive complexity %d > %d", m.Path, m.CognitMax, g.MaxFuncCognitIntern))
			}
		}
	}
	if g.MaxDuplGroups > 0 && duplGroups > g.MaxDuplGroups {
		fails = append(fails, fmt.Sprintf("dupl clone groups %d > %d", duplGroups, g.MaxDuplGroups))
	}
	by := map[string]*pkgMetrics{}
	for _, m := range list {
		by[m.Path] = m
	}
	for p, max := range g.MaxPackageCodeLOC {
		if m := by[p]; m != nil && m.CodeLOC > max {
			fails = append(fails, fmt.Sprintf("%s: code LOC %d > %d", p, m.CodeLOC, max))
		}
	}
	for p, max := range g.MaxCe {
		if m := by[p]; m != nil && m.Ce > max {
			fails = append(fails, fmt.Sprintf("%s: Ce %d > %d", p, m.Ce, max))
		}
	}
	for key, max := range g.MaxStructLCOMHS {
		for _, s := range structs {
			if s.Pkg+"."+s.Name == key && s.LCOMHS > max {
				fails = append(fails, fmt.Sprintf("%s: LCOM-HS %.2f > %.2f", key, s.LCOMHS, max))
			}
		}
	}
	for p, max := range g.MaxLevel {
		if m := by[p]; m != nil && m.Level > max {
			fails = append(fails, fmt.Sprintf("%s: level %d > %d", p, m.Level, max))
		}
	}
	for p, max := range g.MaxTransDeps {
		if m := by[p]; m != nil && m.TransDeps > max {
			fails = append(fails, fmt.Sprintf("%s: transitive deps %d > %d", p, m.TransDeps, max))
		}
	}
	for p, min := range g.MinCoverage {
		if m := by[p]; m != nil && m.Coverage != nil && *m.Coverage < min {
			fails = append(fails, fmt.Sprintf("%s: coverage %.1f%% < %.1f%%", p, *m.Coverage, min))
		}
	}
	for key, max := range g.MaxStructMethods {
		for _, s := range structs {
			if s.Pkg+"."+s.Name == key && s.Methods > max {
				fails = append(fails, fmt.Sprintf("%s: %d methods > %d", key, s.Methods, max))
			}
		}
	}
	if g.MaxFatInterfaces != nil && t.FatInterfaces > *g.MaxFatInterfaces {
		fails = append(fails, fmt.Sprintf("interfaces with 6+ methods: %d > %d", t.FatInterfaces, *g.MaxFatInterfaces))
	}
	for key, max := range g.MaxStructFields {
		for _, s := range structs {
			if s.Pkg+"."+s.Name == key && s.Fields > max {
				fails = append(fails, fmt.Sprintf("%s: %d fields > %d", key, s.Fields, max))
			}
		}
	}
	if g.MaxInterfaceMethods > 0 {
		for _, r := range ifaces {
			if r.Methods > g.MaxInterfaceMethods {
				fails = append(fails, fmt.Sprintf("interface %s: %d methods > %d", r.Key, r.Methods, g.MaxInterfaceMethods))
			}
		}
	}
	sort.Strings(fails)
	return fails
}
