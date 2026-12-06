package models

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

const maxMetadataSize = 1 << 20

var flagsVersion = regexp.MustCompile(`(?m)^[\t ]*(?:--)?version[\t ]*(?:[:=][\t ]*|[\t ]+)["']?([^\t\s;"']+)`)

type dirMetadata struct {
	spotterDir string
	version    string
}

type versionFile struct {
	exists  bool
	version string
}

// modelMetadata climbs no higher than its root. This rules out borrowing the
// version from a random config.json above the quasar directory.
func (s *scanner) modelMetadata(dir string, root scanRoot) dirMetadata {
	var result dirMetadata
	for {
		metadata := s.readDirMetadata(dir, root)
		if result.spotterDir == "" && metadata.spotterDir != "" {
			result.spotterDir = metadata.spotterDir
		}
		if result.version == "" {
			result.version = metadata.version
		}
		if dir == root.path {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir || !within(root.path, parent) {
			break
		}
		dir = parent
	}
	return result
}

func (s *scanner) readDirMetadata(dir string, root scanRoot) dirMetadata {
	key := root.path + "\x00" + dir
	if cached, ok := s.metaCache[key]; ok {
		return cached
	}
	var result dirMetadata
	flags := s.readVersionFile(filepath.Join(dir, "flags.txt"), root, parseFlagsVersion)
	if flags.exists {
		result.spotterDir = dir
		result.version = flags.version
	}
	if result.version == "" {
		config := s.readVersionFile(filepath.Join(dir, "config.json"), root, parseJSONVersion)
		result.version = config.version
	}
	if result.version == "" {
		meta := s.readVersionFile(filepath.Join(dir, "meta.json"), root, parseJSONVersion)
		result.version = meta.version
	}
	s.metaCache[key] = result
	return result
}

// readVersionFile does not open even metadata through a link outside the root:
// the symlink restriction applies to every read of the scanner, not only to weights.
func (s *scanner) readVersionFile(path string, root scanRoot, parse func([]byte) (string, error)) versionFile {
	real, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		return versionFile{}
	}
	if err != nil {
		s.issue(path, "resolve metadata", err)
		return versionFile{}
	}
	if !within(root.real, real) {
		return versionFile{}
	}
	info, err := os.Stat(real)
	if errors.Is(err, fs.ErrNotExist) {
		return versionFile{}
	}
	if err != nil {
		s.issue(path, "stat metadata", err)
		return versionFile{}
	}
	if !info.Mode().IsRegular() {
		return versionFile{}
	}

	file, err := os.Open(path)
	if err != nil {
		s.issue(path, "open metadata", err)
		return versionFile{exists: true}
	}
	data, readErr := io.ReadAll(io.LimitReader(file, maxMetadataSize+1))
	closeErr := file.Close()
	if readErr != nil {
		s.issue(path, "read metadata", readErr)
		return versionFile{exists: true}
	}
	if closeErr != nil {
		s.issue(path, "close metadata", closeErr)
		return versionFile{exists: true}
	}
	if len(data) > maxMetadataSize {
		s.issue(path, "read metadata", errors.New("metadata file larger than 1 MiB"))
		return versionFile{exists: true}
	}
	version, err := parse(data)
	if err != nil {
		s.issue(path, "parse metadata", err)
		return versionFile{exists: true}
	}
	return versionFile{exists: true, version: version}
}

func parseFlagsVersion(data []byte) (string, error) {
	match := flagsVersion.FindSubmatch(data)
	if match == nil {
		return "", nil
	}
	return string(match[1]), nil
}

// parseJSONVersion accepts string and numeric versions, including ones inside
// a nested model/meta. Keys are walked sorted so that the choice does not depend on the map.
func parseJSONVersion(data []byte) (string, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return "", err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return "", errors.New("several JSON values")
		}
		return "", err
	}
	return findJSONVersion(value), nil
}

func findJSONVersion(value any) string {
	object, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	if raw, ok := object["version"]; ok {
		switch version := raw.(type) {
		case string:
			return version
		case json.Number:
			return version.String()
		}
	}
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if version := findJSONVersion(object[key]); version != "" {
			return version
		}
	}
	return ""
}
