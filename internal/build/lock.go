package build

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/CatalinDabuleanu/ai-language/internal/spec"
)

const (
	lockFile     = "build.lock"
	generatedDir = "generated"
	privateDir   = ".ailang" // cache and work in progress; not for git
	lockVersion  = 1
)

// lock records what generated/ was built from. It belongs in git, next to the
// generated code, so that a fresh clone has nothing to rebuild.
type lock struct {
	Version int       `json:"version"`
	Type    spec.Type `json:"type"`
	// App is the fingerprint of the whole program that last passed its checks.
	App      string                  `json:"app"`
	Features map[string]*lockFeature `json:"features"`
	// Files has the hash of every generated file, to notice edits by hand.
	Files map[string]string `json:"files"`
}

type lockFeature struct {
	Key         string   `json:"key"`      // the spec this code was written for
	Verified    string   `json:"verified"` // the code and examples that passed
	Model       string   `json:"model"`
	Assumptions []string `json:"assumptions,omitempty"`
}

func readLock(dir string) (*lock, error) {
	l := &lock{Version: lockVersion, Features: map[string]*lockFeature{}, Files: map[string]string{}}
	data, err := os.ReadFile(filepath.Join(dir, lockFile))
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, l); err != nil {
		return nil, fmt.Errorf("%s is damaged (%v); restore it from git, or delete it and build with --discard-edits", lockFile, err)
	}
	if l.Version != lockVersion {
		return nil, fmt.Errorf("%s was written by a different version of ailang (format %d, this one uses %d)", lockFile, l.Version, lockVersion)
	}
	return l, nil
}

func (l *lock) write(dir string) error {
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, lockFile), append(data, '\n'))
}

// handEdits lists generated files that are not as the last build left them.
// Missing files are not listed: there is nothing in them to lose.
func (l *lock) handEdits(generated map[string]string) []string {
	var edited []string
	for _, path := range slices.Sorted(maps.Keys(generated)) {
		if hash(generated[path]) != l.Files[path] {
			edited = append(edited, path)
		}
	}
	return edited
}

// hash is unambiguous: moving text from one part to the next changes it.
func hash(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		fmt.Fprintf(h, "%d:%s", len(part), part)
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

func hashFiles(files map[string]string) string {
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(files)) {
		parts = append(parts, name, files[name])
	}
	return hash(parts...)
}

// plain ignores changes that cannot alter the meaning of a text: spaces at the
// end of lines and the number of blank lines between paragraphs.
func plain(text string) string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRightFunc(line, unicode.IsSpace)
		if line == "" && (len(lines) == 0 || lines[len(lines)-1] == "") {
			continue
		}
		lines = append(lines, line)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// key identifies what a feature's code has to do. It leaves out the examples,
// because those can be checked by running them, and the dependencies' code,
// because compiling and running shows whether a change there matters here.
func key(p *spec.Project, f *spec.Feature) string {
	return hash(string(p.Type), plain(p.Rules), f.Name, plain(f.Purpose), plain(f.Behavior), strings.Join(f.DependsOn, ","))
}

// cache keeps every version of a feature that passed its checks, so neither
// undoing a change nor repeating a failed build pays for the same code twice.
type cache struct{ dir string }

type cacheEntry struct {
	Files       map[string]string `json:"files"`
	Model       string            `json:"model"`
	Assumptions []string          `json:"assumptions,omitempty"`
}

func (c cache) get(key string) (cacheEntry, bool) {
	var entry cacheEntry
	data, err := os.ReadFile(filepath.Join(c.dir, key+".json"))
	if err != nil || json.Unmarshal(data, &entry) != nil || len(entry.Files) == 0 {
		return cacheEntry{}, false
	}
	return entry, true
}

func (c cache) put(key string, entry cacheEntry) error {
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(c.dir, key+".json"), data)
}

// writeFile replaces a file in one step, and leaves it alone if nothing changed.
func writeFile(path string, data []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Chmod(0o644), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// readTree returns the text of every file under dir, by slash-separated path.
func readTree(dir string) (map[string]string, error) {
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && path == dir {
			return fs.SkipAll
		}
		if err != nil {
			return err
		}
		if d.IsDir() || d.Name() == ".DS_Store" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	return files, err
}

// writeTree makes dir hold exactly these files.
func writeTree(dir string, files map[string]string) error {
	old, err := readTree(dir)
	if err != nil {
		return err
	}
	for path := range old {
		if _, ok := files[path]; !ok {
			if err := os.Remove(filepath.Join(dir, filepath.FromSlash(path))); err != nil {
				return err
			}
		}
	}
	for path, text := range files {
		if err := writeFile(filepath.Join(dir, filepath.FromSlash(path)), []byte(text)); err != nil {
			return err
		}
	}
	return nil
}
