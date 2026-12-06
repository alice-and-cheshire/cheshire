package models

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// dynamicKind links the contents of spotter.json to the UUID directory. Without it
// command and VAD cannot be told from activation by file names.
type dynamicKind struct {
	path string
	kind Kind
}

type spotterRegistry struct {
	Models []struct {
		Path string `json:"path"`
		Type string `json:"type"`
	} `json:"models"`
}

// ResolveSpotter returns the directory of the dynamic model of the given type from
// the standard spotter.json. A missing registry or an already removed directory is not
// an error: the caller uses the model from the rootfs.
func ResolveSpotter(dynamicRoot, modelType string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(dynamicRoot, "spotter.json"))
	if err != nil {
		return "", false
	}
	var registry spotterRegistry
	if err := json.Unmarshal(data, &registry); err != nil {
		return "", false
	}
	for _, model := range registry.Models {
		if model.Type != modelType || model.Path == "" {
			continue
		}
		path := filepath.Clean(model.Path)
		if !filepath.IsAbs(path) {
			path = filepath.Join(dynamicRoot, path)
		}
		info, err := os.Stat(path)
		if err == nil && info.IsDir() {
			return path, true
		}
	}
	return "", false
}

func (s *scanner) loadSpotterRegistry(root scanRoot) {
	path := filepath.Join(root.path, "spotter.json")
	real, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		s.issue(path, "resolve registry", err)
		return
	}
	if !within(root.real, real) {
		return
	}
	data, err := os.ReadFile(real)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		s.issue(path, "read registry", err)
		return
	}
	var registry spotterRegistry
	if err := json.Unmarshal(data, &registry); err != nil {
		s.issue(path, "parse registry", err)
		return
	}
	for _, model := range registry.Models {
		if model.Path == "" || model.Type == "" {
			continue
		}
		path := filepath.Clean(model.Path)
		if !filepath.IsAbs(path) {
			path = filepath.Join(root.path, path)
		}
		kind := registryKind(model.Type)
		if kind != KindUnknown {
			s.dynamicKinds = append(s.dynamicKinds, dynamicKind{path: path, kind: kind})
		}
	}
}

func registryKind(modelType string) Kind {
	modelType = strings.ToLower(strings.TrimSpace(modelType))
	switch {
	case strings.HasPrefix(modelType, "activation/") || modelType == "activation":
		return KindActivation
	case modelType == "command":
		return KindCommand
	case modelType == "vad":
		return KindVAD
	case modelType == "intonationinterruption":
		return KindIntonationInterruption
	case modelType == "intonation":
		return KindIntonation
	case modelType == "counteractivation":
		return KindCounteractivation
	default:
		return KindUnknown
	}
}

func (s *scanner) registryKind(path string) Kind {
	found := KindUnknown
	longest := -1
	for _, item := range s.dynamicKinds {
		if within(item.path, path) && len(item.path) > longest {
			found = item.kind
			longest = len(item.path)
		}
	}
	return found
}
