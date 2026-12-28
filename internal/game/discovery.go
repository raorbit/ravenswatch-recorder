package game

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows/registry"
)

// steamAppID is Ravenswatch on Steam.
const steamAppID = "2071280"

var (
	vdfPath       = regexp.MustCompile(`"path"\s+"([^"]+)"`)
	acfInstallDir = regexp.MustCompile(`"installdir"\s+"([^"]+)"`)
)

// registryValue is one place Steam records where it is installed.
type registryValue struct {
	root     registry.Key
	rootName string
	path     string
	name     string
}

// steamRegistryValues are tried in order: the per-user SteamPath Steam keeps current, then the
// machine-wide InstallPath the installer wrote.
func steamRegistryValues() []registryValue {
	return []registryValue{
		{registry.CURRENT_USER, "HKCU", `Software\Valve\Steam`, "SteamPath"},
		{registry.LOCAL_MACHINE, "HKLM", `SOFTWARE\WOW6432Node\Valve\Steam`, "InstallPath"},
	}
}

// findEvery is how often a game that wasn't found is looked for again.
const findEvery = 30 * time.Second

// FinderOptions wires a Finder.
type FinderOptions struct {
	// Chosen is the folder the user set, blank for none.
	Chosen func() string
	// Registry reads the Steam install path. Nil skips the registry, leaving only ProgramFilesX86.
	Registry Registry
	// ProgramFilesX86 is %ProgramFiles(x86)%, whose Steam folder is the last place looked. Blank skips it.
	ProgramFilesX86 string
	Logger          *slog.Logger
}

// Finder knows where the game is installed: where the user says, or else where Steam says.
type Finder struct {
	chosen          func() string
	registry        Registry
	programFilesX86 string
	log             *slog.Logger

	mu     sync.Mutex
	found  string
	looked time.Time
}

// NewFinder returns a Finder that hasn't looked yet.
func NewFinder(opts FinderOptions) *Finder {
	return &Finder{chosen: opts.Chosen, registry: opts.Registry, programFilesX86: opts.ProgramFilesX86, log: opts.Logger}
}

// Dir returns the game's folder, or blank while it isn't known. It is cheap enough to ask for on
// every poll: a game Steam has is found once, and one it doesn't have is looked for now and then.
func (f *Finder) Dir() string {
	if chosen := strings.TrimSpace(f.chosen()); chosen != "" {
		return chosen
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.found != "" && IsGameDir(f.found) {
		return f.found
	}
	if !f.looked.IsZero() && time.Since(f.looked) < findEvery {
		return ""
	}
	first := f.looked.IsZero()
	f.looked = time.Now()
	dir, ok := f.FindInstallDir()
	f.found = dir
	if ok {
		f.log.Info("game: found the Ravenswatch install", "dir", dir)
	} else if first {
		f.log.Info("game: no Ravenswatch install found through Steam")
	}
	return dir
}

// IsGameDir reports whether dir holds the game.
func IsGameDir(dir string) bool { return isFile(filepath.Join(dir, Exe)) }

// FindInstallDir returns the game's folder, such as ...\steamapps\common\Ravenswatch, or false when no
// Steam library holds one with the game in it.
func (f *Finder) FindInstallDir() (string, bool) {
	for _, root := range f.steamRoots() {
		if dir, ok := f.findUnderSteamRoot(root); ok {
			return dir, true
		}
	}
	return "", false
}

// steamRoots returns the candidate Steam folders in priority order, without duplicates and only those
// that exist.
func (f *Finder) steamRoots() []string {
	var candidates []string
	if f.registry != nil {
		for _, value := range steamRegistryValues() {
			if path, ok := f.readRegistryPath(value); ok {
				candidates = appendUnique(candidates, path)
			}
		}
	}
	if strings.TrimSpace(f.programFilesX86) != "" {
		candidates = appendUnique(candidates, filepath.Join(f.programFilesX86, "Steam"))
	}
	var existing []string
	for _, candidate := range candidates {
		if isDir(candidate) {
			existing = append(existing, candidate)
		}
	}
	return existing
}

// readRegistryPath degrades to false on any failure, so discovery falls back to the default folder
// instead of failing.
func (f *Finder) readRegistryPath(value registryValue) (string, bool) {
	raw, err := f.registry.StringValue(value.root, value.path, value.name)
	if err != nil {
		if !errors.Is(err, registry.ErrNotExist) {
			f.log.Debug("game: registry read failed", "key", value.rootName+`\`+value.path, "value", value.name, "err", err)
		}
		return "", false
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	// SteamPath is written with forward slashes.
	return filepath.Clean(raw), true
}

// findUnderSteamRoot checks each library of one Steam root, the root itself first and then every
// path in its libraryfolders.vdf, for the game's app manifest, and accepts the first install whose
// folder has the game in it. A manifest left behind by a deleted install is rejected that way.
func (f *Finder) findUnderSteamRoot(steamRoot string) (string, bool) {
	for _, library := range f.libraryRoots(steamRoot) {
		steamapps := filepath.Join(library, "steamapps")
		manifest := filepath.Join(steamapps, "appmanifest_"+steamAppID+".acf")
		if !isFile(manifest) {
			continue
		}
		content, err := os.ReadFile(manifest)
		if err != nil {
			f.log.Debug("game: could not read the game's manifest", "path", manifest, "err", err)
			continue
		}
		installDir, ok := parseInstallDir(string(content))
		if !ok {
			continue
		}
		dir := filepath.Join(steamapps, "common", installDir)
		if IsGameDir(dir) {
			return dir, true
		}
	}
	return "", false
}

// libraryRoots returns the Steam root followed by every library its libraryfolders.vdf declares.
func (f *Finder) libraryRoots(steamRoot string) []string {
	roots := []string{steamRoot}
	vdf := filepath.Join(steamRoot, "steamapps", "libraryfolders.vdf")
	if !isFile(vdf) {
		return roots
	}
	content, err := os.ReadFile(vdf)
	if err != nil {
		f.log.Debug("game: could not read libraryfolders.vdf", "path", vdf, "err", err)
		return roots
	}
	for _, path := range parseLibraryPaths(string(content)) {
		roots = appendUnique(roots, path)
	}
	return roots
}

// parseLibraryPaths extracts the "path" values of a libraryfolders.vdf in order, undoing the doubled
// backslashes Valve writes. Scanning for path entries copes with both the legacy and the nested shape.
func parseLibraryPaths(vdf string) []string {
	var paths []string
	for _, match := range vdfPath.FindAllStringSubmatch(vdf, -1) {
		paths = append(paths, filepath.Clean(unescape(match[1])))
	}
	return paths
}

// parseInstallDir extracts the "installdir" value of an appmanifest_*.acf.
func parseInstallDir(acf string) (string, bool) {
	match := acfInstallDir.FindStringSubmatch(acf)
	if match == nil {
		return "", false
	}
	return unescape(match[1]), true
}

func unescape(value string) string {
	return strings.ReplaceAll(value, `\\`, `\`)
}

// appendUnique compares case-insensitively, as Windows paths are.
func appendUnique(paths []string, path string) []string {
	for _, existing := range paths {
		if strings.EqualFold(existing, path) {
			return paths
		}
	}
	return append(paths, path)
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
