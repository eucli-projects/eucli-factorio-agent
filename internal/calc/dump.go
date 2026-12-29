package calc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	// DefaultDumpTimeout bounds a full `factorio --dump-data` invocation when the
	// caller passes timeout <= 0.
	DefaultDumpTimeout = 60 * time.Second

	// DefaultVersionProbeTimeout bounds the lightweight `factorio --version` probe
	// used to compute the cache key before deciding whether to run a full dump.
	DefaultVersionProbeTimeout = 15 * time.Second
)

var (
	versionFlagLineRe = regexp.MustCompile(`(?m)^Version:\s*(\d+\.\d+\.\d+)`)
	factorioBannerRe  = regexp.MustCompile(`Factorio\s+(\d+\.\d+\.\d+)`)
	modLoadLineRe     = regexp.MustCompile(`Loading mod (\S+) (\S+) \(data\.lua\)`)

	builtinMods = map[string]bool{
		"base":           true,
		"elevated-rails": true,
		"quality":        true,
		"recycler":       true,
		"space-age":      true,
	}
)

type modRef struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type modListFile struct {
	Mods []struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	} `json:"mods"`
}

type dumpCacheMeta struct {
	FactorioVersion string   `json:"factorio_version"`
	Mods            []string `json:"mods,omitempty"`
}

// LoadFromBytes builds a DataEngine from raw data-raw-dump.json bytes and explicit source metadata.
func LoadFromBytes(raw []byte, sourceInfo SourceInfo) (*DataEngine, error) {
	if strings.TrimSpace(sourceInfo.Mode) == "" {
		sourceInfo.Mode = "static"
	}
	return NewEngine(raw, sourceInfo)
}

// LoadFromFile loads data-raw-dump.json from disk and builds a DataEngine.
func LoadFromFile(path string, sourceInfo SourceInfo) (*DataEngine, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("data-raw file path is required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read data-raw file %q: %w", path, err)
	}
	return LoadFromBytes(raw, sourceInfo)
}

// DumpFromFactorio runs `factorio --dump-data` in an isolated temporary write-data
// directory (avoiding `.lock` contention with a running game session).
//
// The caller MUST explicitly supply factorioBin; automatic scanning of host game
// directories is deliberately prohibited. When cacheDir is non-empty, results are
// cached by Factorio version and enabled mod-list.json fingerprint, honestly
// reporting SourceInfo.Mode as "cache" on cache hits and "live_dump" on fresh dumps.
func DumpFromFactorio(ctx context.Context, factorioBin, modDir, cacheDir string, timeout time.Duration) (*DataEngine, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	factorioBin = strings.TrimSpace(factorioBin)
	if factorioBin == "" {
		return nil, fmt.Errorf("factorio binary path is required; automatic host directory scanning is disabled")
	}
	info, err := os.Stat(factorioBin)
	if err != nil {
		return nil, fmt.Errorf("stat factorio binary %q: %w", factorioBin, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("factorio binary path %q is a directory", factorioBin)
	}

	effectiveTimeout := timeout
	if effectiveTimeout <= 0 {
		effectiveTimeout = DefaultDumpTimeout
	}

	probeTimeout := DefaultVersionProbeTimeout
	if effectiveTimeout < probeTimeout {
		probeTimeout = effectiveTimeout
	}
	quickVersion, err := probeFactorioVersion(ctx, factorioBin, probeTimeout)
	if err != nil {
		return nil, err
	}
	quickMods := readEnabledModsQuick(modDir, quickVersion)
	key := computeDumpCacheKey(quickVersion, quickMods)

	if cacheDir != "" {
		if cachedEng, ok := tryLoadDumpCache(cacheDir, key); ok {
			return cachedEng, nil
		}
	}

	raw, parsedVersion, parsedMods, err := runIsolatedDump(ctx, factorioBin, modDir, effectiveTimeout)
	if err != nil {
		return nil, err
	}

	finalVersion := parsedVersion
	if finalVersion == "" {
		finalVersion = quickVersion
	}
	modNames := formatModNames(parsedMods, quickMods)
	src := SourceInfo{
		Mode:            "live_dump",
		FactorioVersion: finalVersion,
		Mods:            modNames,
	}

	eng, err := LoadFromBytes(raw, src)
	if err != nil {
		return nil, err
	}
	if cacheDir != "" {
		_ = writeDumpCache(cacheDir, key, raw, dumpCacheMeta{
			FactorioVersion: finalVersion,
			Mods:            modNames,
		})
	}
	return eng, nil
}

func probeFactorioVersion(ctx context.Context, factorioBin string, probeTimeout time.Duration) (string, error) {
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	stdout, stderr, err := runFactorioCommand(probeCtx, factorioBin, []string{"--version"})
	if err != nil {
		return "", fmt.Errorf("factorio --version failed: %w (stderr: %s)", err, strings.TrimSpace(stderr))
	}
	if m := versionFlagLineRe.FindStringSubmatch(stdout); len(m) == 2 {
		return m[1], nil
	}
	if m := factorioBannerRe.FindStringSubmatch(stdout); len(m) == 2 {
		return m[1], nil
	}
	return "", fmt.Errorf("could not parse Factorio version from --version output")
}

func runIsolatedDump(ctx context.Context, factorioBin, modDir string, dumpTimeout time.Duration) ([]byte, string, []modRef, error) {
	workDir, err := os.MkdirTemp("", "efactorio-dump-*")
	if err != nil {
		return nil, "", nil, fmt.Errorf("create temp dump directory: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(workDir)
	}()

	writeDataDir := filepath.Join(workDir, "write-data")
	if err := os.MkdirAll(writeDataDir, 0o755); err != nil {
		return nil, "", nil, fmt.Errorf("create isolated write-data dir: %w", err)
	}

	configPath := filepath.Join(workDir, "config.ini")
	configContent := fmt.Sprintf("[path]\nread-data=__PATH__system-read-data__\nwrite-data=%s\n", filepath.Clean(writeDataDir))
	if err := os.WriteFile(configPath, []byte(configContent), 0o600); err != nil {
		return nil, "", nil, fmt.Errorf("write isolated config.ini: %w", err)
	}

	args := []string{"--config", configPath}
	if strings.TrimSpace(modDir) != "" {
		args = append(args, "--mod-directory", modDir)
	}
	args = append(args, "--dump-data")

	dumpCtx, cancel := context.WithTimeout(ctx, dumpTimeout)
	defer cancel()

	stdout, stderr, err := runFactorioCommand(dumpCtx, factorioBin, args)
	if err != nil {
		detail := strings.TrimSpace(stderr)
		if detail == "" {
			detail = strings.TrimSpace(stdout)
		}
		return nil, "", nil, fmt.Errorf("factorio --dump-data failed: %w (%s)", err, detail)
	}

	dumpPath := filepath.Join(writeDataDir, "script-output", "data-raw-dump.json")
	raw, err := os.ReadFile(dumpPath)
	if err != nil {
		return nil, "", nil, fmt.Errorf("read dumped data-raw-dump.json: %w", err)
	}

	version, mods := parseDumpStdout(stdout)
	return raw, version, mods, nil
}

func runFactorioCommand(ctx context.Context, binary string, args []string) (string, string, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf
	err := cmd.Run()
	return stdoutBuf.String(), stderrBuf.String(), err
}

func parseDumpStdout(stdout string) (string, []modRef) {
	var version string
	if m := factorioBannerRe.FindStringSubmatch(stdout); len(m) == 2 {
		version = m[1]
	}
	matches := modLoadLineRe.FindAllStringSubmatch(stdout, -1)
	mods := make([]modRef, 0, len(matches))
	for _, m := range matches {
		if len(m) != 3 || m[1] == "core" {
			continue
		}
		mods = append(mods, modRef{Name: m[1], Version: m[2]})
	}
	return version, mods
}

func readEnabledModsQuick(modDir, factorioVersion string) []modRef {
	if strings.TrimSpace(modDir) == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(modDir, "mod-list.json"))
	if err != nil {
		return nil
	}
	var parsed modListFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}

	dirEntries, _ := os.ReadDir(modDir)
	entryNames := make([]string, 0, len(dirEntries))
	for _, e := range dirEntries {
		entryNames = append(entryNames, e.Name())
	}
	sort.Strings(entryNames)

	mods := make([]modRef, 0, len(parsed.Mods))
	for _, m := range parsed.Mods {
		if !m.Enabled || m.Name == "" {
			continue
		}
		if builtinMods[m.Name] {
			mods = append(mods, modRef{Name: m.Name, Version: factorioVersion})
			continue
		}
		mods = append(mods, modRef{
			Name:    m.Name,
			Version: resolveThirdPartyModVersion(m.Name, entryNames),
		})
	}
	return mods
}

func resolveThirdPartyModVersion(modName string, sortedEntries []string) string {
	prefix := modName + "_"
	for _, entry := range sortedEntries {
		if !strings.HasPrefix(entry, prefix) {
			continue
		}
		v := strings.TrimPrefix(entry, prefix)
		v = strings.TrimSuffix(v, ".zip")
		if v != "" {
			return v
		}
	}
	return "unknown"
}

func computeDumpCacheKey(factorioVersion string, mods []modRef) string {
	normalized := make([]modRef, len(mods))
	copy(normalized, mods)
	sort.Slice(normalized, func(i, j int) bool {
		if normalized[i].Name != normalized[j].Name {
			return normalized[i].Name < normalized[j].Name
		}
		return normalized[i].Version < normalized[j].Version
	})
	parts := make([]string, len(normalized))
	for i, m := range normalized {
		parts[i] = m.Name + "@" + m.Version
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, ",")))
	return factorioVersion + "__" + hex.EncodeToString(sum[:])[:12]
}

func formatModNames(parsedMods, quickMods []modRef) []string {
	src := parsedMods
	if len(src) == 0 {
		src = quickMods
	}
	if len(src) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(src))
	out := make([]string, 0, len(src))
	for _, m := range src {
		if m.Name == "" || seen[m.Name] {
			continue
		}
		seen[m.Name] = true
		out = append(out, m.Name)
	}
	sort.Strings(out)
	return out
}

func tryLoadDumpCache(cacheDir, key string) (*DataEngine, bool) {
	entryDir := filepath.Join(cacheDir, key)
	raw, err := os.ReadFile(filepath.Join(entryDir, "data-raw-dump.json"))
	if err != nil {
		return nil, false
	}
	metaBytes, err := os.ReadFile(filepath.Join(entryDir, "meta.json"))
	if err != nil {
		return nil, false
	}
	var meta dumpCacheMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		return nil, false
	}
	eng, err := LoadFromBytes(raw, SourceInfo{
		Mode:            "cache",
		FactorioVersion: meta.FactorioVersion,
		Mods:            meta.Mods,
	})
	if err != nil {
		return nil, false
	}
	return eng, true
}

func writeDumpCache(cacheDir, key string, raw []byte, meta dumpCacheMeta) error {
	entryDir := filepath.Join(cacheDir, key)
	if err := os.MkdirAll(entryDir, 0o755); err != nil {
		return err
	}
	metaBytes, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(entryDir, "data-raw-dump.json"), raw); err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(entryDir, "meta.json"), metaBytes)
}

func writeFileAtomic(dst string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
