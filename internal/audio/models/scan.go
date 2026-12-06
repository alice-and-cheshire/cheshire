package models

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const headerSize = 64

// Scan walks the static and dynamic roots recursively. Dynamic roots
// are needed for mounted copies of /data; the real /data is recognised without
// a separate mark. The function deliberately returns no overall error: every failure
// belongs to a specific path and goes into Inventory.Issues.
func Scan(staticRoots, dynamicRoots []string) Inventory {
	s := scanner{
		inventory:   Inventory{},
		seenFiles:   make(map[string]int),
		visitedDirs: make(map[string]bool),
		metaCache:   make(map[string]dirMetadata),
	}
	for _, root := range mergeRoots(staticRoots, dynamicRoots) {
		s.scanRoot(root)
	}
	s.finish()
	return s.inventory
}

type rootSpec struct {
	path    string
	dynamic bool
}

type scanRoot struct {
	rootSpec
	real string
}

type scanner struct {
	inventory    Inventory
	seenFiles    map[string]int
	visitedDirs  map[string]bool
	metaCache    map[string]dirMetadata
	dynamicKinds []dynamicKind
}

// mergeRoots also sorts the roots: the result depends neither on the order of
// the arguments nor on overlap between the static and dynamic lists.
func mergeRoots(staticRoots, dynamicRoots []string) []rootSpec {
	merged := make(map[string]bool, len(staticRoots)+len(dynamicRoots))
	for _, root := range staticRoots {
		merged[filepath.Clean(root)] = merged[filepath.Clean(root)]
	}
	for _, root := range dynamicRoots {
		merged[filepath.Clean(root)] = true
	}
	roots := make([]rootSpec, 0, len(merged))
	for root, dynamic := range merged {
		roots = append(roots, rootSpec{path: root, dynamic: dynamic})
	}
	sort.Slice(roots, func(i, j int) bool { return roots[i].path < roots[j].path })
	return roots
}

func (s *scanner) scanRoot(spec rootSpec) {
	root, err := filepath.Abs(spec.path)
	if err != nil {
		s.issue(spec.path, "resolve", err)
		return
	}
	root = filepath.Clean(root)
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		s.issue(root, "resolve", err)
		return
	}
	r := scanRoot{rootSpec: rootSpec{path: root, dynamic: spec.dynamic || underData(root)}, real: real}
	if r.dynamic {
		s.loadSpotterRegistry(r)
	}
	info, err := os.Stat(real)
	if err != nil {
		s.issue(root, "stat", err)
		return
	}
	if !info.IsDir() {
		if info.Mode().IsRegular() && modelExtension(root) {
			s.addModel(root, real, info, r)
		}
		return
	}
	s.walk(root, r)
}

// walk resolves links by hand, because filepath.WalkDir does not follow them at all.
// The canonical path and visitedDirs together forbid leaving the root
// and looping on internal links.
func (s *scanner) walk(dir string, root scanRoot) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		s.issue(dir, "resolve", err)
		return
	}
	if !within(root.real, real) {
		return
	}
	visitKey := root.path + "\x00" + real
	if s.visitedDirs[visitKey] {
		return
	}
	s.visitedDirs[visitKey] = true

	entries, err := os.ReadDir(dir)
	if err != nil {
		s.issue(dir, "read directory", err)
		return
	}
	for _, entry := range entries {
		// AppleDouble files from macOS are not weights, even with a .tflite/.nnet extension.
		if strings.HasPrefix(entry.Name(), "._") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		isLink := entry.Type()&fs.ModeSymlink != 0
		if entry.IsDir() {
			s.walk(path, root)
			continue
		}

		realPath := path
		info, err := entry.Info()
		if err != nil {
			s.issue(path, "stat", err)
			continue
		}
		if isLink {
			realPath, err = filepath.EvalSymlinks(path)
			if err != nil {
				s.issue(path, "resolve", err)
				continue
			}
			if !within(root.real, realPath) {
				continue
			}
			info, err = os.Stat(realPath)
			if err != nil {
				s.issue(path, "stat", err)
				continue
			}
		}
		if info.IsDir() {
			s.walk(path, root)
			continue
		}
		if info.Mode().IsRegular() && modelExtension(path) {
			s.addModel(path, realPath, info, root)
		}
	}
}

func (s *scanner) addModel(path, realPath string, info fs.FileInfo, root scanRoot) {
	key, err := filepath.EvalSymlinks(realPath)
	if err != nil {
		s.issue(path, "resolve", err)
		return
	}
	if previous, ok := s.seenFiles[key]; ok {
		if root.dynamic {
			s.inventory.Models[previous].Dynamic = true
		}
		return
	}

	file, err := os.Open(path)
	if err != nil {
		s.issue(path, "open", err)
		return
	}
	header, readErr := io.ReadAll(io.LimitReader(file, headerSize))
	closeErr := file.Close()
	if readErr != nil {
		s.issue(path, "read header", readErr)
		return
	}
	if closeErr != nil {
		s.issue(path, "close", closeErr)
		return
	}

	model := Model{
		Path:    path,
		Size:    info.Size(),
		Format:  detectFormat(header),
		Kind:    kindFromPath(path),
		Dynamic: root.dynamic || underData(path),
	}
	if kind := s.registryKind(path); kind != KindUnknown {
		model.Kind = kind
	}
	metadata := s.modelMetadata(filepath.Dir(path), root)
	model.SpotterDir = metadata.spotterDir
	model.Version = metadata.version
	// verifier-model/flags.txt describes only the second stage, not a separate
	// spotter: the configuration is run from the parent activation directory.
	if model.Format == FormatVPMN && filepath.Base(filepath.Dir(path)) == "verifier-model" {
		parent := s.modelMetadata(filepath.Dir(filepath.Dir(path)), root)
		if parent.spotterDir != "" {
			model.SpotterDir = parent.spotterDir
			model.Version = parent.version
		}
	}
	s.inventory.Models = append(s.inventory.Models, model)
	s.seenFiles[key] = len(s.inventory.Models) - 1
}

// detectFormat checks TFLite first: its signature does not start with a zero
// byte, so the .nnet extension must not affect the decision.
func detectFormat(header []byte) Format {
	switch {
	case len(header) >= 8 && bytes.Equal(header[4:8], []byte("TFL3")):
		return FormatTFLite
	case bytes.HasPrefix(header, []byte("\x00B<Nnet3>")):
		return FormatKaldiNnet3
	case bytes.HasPrefix(header, []byte("VPMN")):
		return FormatVPMN
	default:
		return FormatUnknown
	}
}

func modelExtension(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".nnet", ".nb", ".tflite":
		return true
	default:
		return false
	}
}

func underData(path string) bool {
	volume := filepath.VolumeName(path)
	rest := strings.TrimPrefix(path, volume)
	parts := strings.Split(rest, string(filepath.Separator))
	return len(parts) > 1 && parts[0] == "" && parts[1] == "data"
}

// within uses filepath.Rel instead of a string prefix: /quasar2 is not
// a subdirectory of /quasar.
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func (s *scanner) finish() {
	sort.Slice(s.inventory.Models, func(i, j int) bool {
		return s.inventory.Models[i].Path < s.inventory.Models[j].Path
	})

	bundles := make(map[string]*SpotterBundle)
	for _, model := range s.inventory.Models {
		if model.SpotterDir == "" {
			continue
		}
		bundle := bundles[model.SpotterDir]
		if bundle == nil {
			bundle = &SpotterBundle{Dir: model.SpotterDir}
			bundles[model.SpotterDir] = bundle
		}
		bundle.Models = append(bundle.Models, model)
		bundle.Dynamic = bundle.Dynamic || model.Dynamic
		if bundle.Version == "" {
			bundle.Version = model.Version
		}
	}
	for _, bundle := range bundles {
		s.inventory.Spotters = append(s.inventory.Spotters, *bundle)
	}
	sort.Slice(s.inventory.Spotters, func(i, j int) bool {
		return s.inventory.Spotters[i].Dir < s.inventory.Spotters[j].Dir
	})
	sort.Slice(s.inventory.Issues, func(i, j int) bool {
		a, b := s.inventory.Issues[i], s.inventory.Issues[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Op != b.Op {
			return a.Op < b.Op
		}
		return a.Error() < b.Error()
	})
}

func (s *scanner) issue(path, op string, err error) {
	if err != nil {
		s.inventory.Issues = append(s.inventory.Issues, Issue{Path: path, Op: op, Err: err})
	}
}
