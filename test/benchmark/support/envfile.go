package support

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// EnvFileVar names a file of benchmark settings to read instead of the
// default test/benchmark/benchmark.env.
const EnvFileVar = "BENCHMARK_ENV_FILE"

// settingKey is what the settings file may set: BENCHMARK_* variables.
var settingKey = regexp.MustCompile(`^BENCHMARK_[A-Z0-9_]+$`)

// envOnly are BENCHMARK_* variables the file may not set. They decide whether
// a run rewrites the baseline, or which file is read, so they must come from
// the environment (the CI job), never from a PR's edit to the file.
var envOnly = map[string]bool{
	"BENCHMARK_REGENERATE_BASELINE": true,
	EnvFileVar:                      true,
}

// DefaultEnvFilePath is <repo-root>/test/benchmark/benchmark.env.
func DefaultEnvFilePath() string {
	return filepath.Join(repoRoot(), "test", "benchmark", "benchmark.env")
}

// defaultEnvFilePath is DefaultEnvFilePath. Injectable for tests.
var defaultEnvFilePath = DefaultEnvFilePath

// ParseEnvFile parses benchmark settings: one KEY=VALUE per line, with
// blank lines and #-comments ignored, an optional leading "export ", and
// optional matching single or double quotes around the value. Only
// BENCHMARK_* keys are accepted, excluding BENCHMARK_REGENERATE_BASELINE and
// BENCHMARK_ENV_FILE; RUN_BENCHMARK_TESTS is not a BENCHMARK_* key, so it is
// rejected too. A key set twice is an error.
func ParseEnvFile(content string) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(content))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: want KEY=VALUE, got %q", n, line)
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !settingKey.MatchString(key) {
			return nil, fmt.Errorf("line %d: only BENCHMARK_* settings belong in the settings file, got %q", n, key)
		}
		if envOnly[key] {
			return nil, fmt.Errorf("line %d: %s chooses what a run does, so it cannot come from the settings file; set it in the environment", n, key)
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("line %d: %s set twice", n, key)
		}
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		out[key] = value
	}
	return out, sc.Err()
}

// loadEnvFile reads the settings file: BENCHMARK_ENV_FILE when set (it must
// exist), otherwise the default path (ignored when absent). It returns the
// settings and the path read, or "" when no file was read.
func loadEnvFile() (map[string]string, string, error) {
	path, explicit := os.LookupEnv(EnvFileVar)
	if !explicit || path == "" {
		path = defaultEnvFilePath()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && !explicit {
			return nil, "", nil
		}
		return nil, "", fmt.Errorf("%s: reading %s: %w", EnvFileVar, path, err)
	}
	settings, err := ParseEnvFile(string(data))
	if err != nil {
		return nil, "", fmt.Errorf("settings file %s: %w", path, err)
	}
	return settings, path, nil
}

// settingsLookup returns a lookup that prefers the environment over the
// settings file; used, which lists the file settings that took effect
// (KEY=VALUE, sorted) for logging; and unknown, which lists file keys that
// were never looked up (misspelled or unsupported settings), sorted.
func settingsLookup(file map[string]string) (lookup func(string) (string, bool), used func() []string, unknown func() []string) {
	applied := map[string]string{}
	consulted := map[string]bool{}
	lookup = func(name string) (string, bool) {
		consulted[name] = true
		if v, ok := os.LookupEnv(name); ok {
			return v, true
		}
		v, ok := file[name]
		if ok {
			applied[name] = v
		}
		return v, ok
	}
	used = func() []string {
		out := make([]string, 0, len(applied))
		for k, v := range applied {
			out = append(out, k+"="+v)
		}
		sort.Strings(out)
		return out
	}
	unknown = func() []string {
		var out []string
		for k := range file {
			if !consulted[k] {
				out = append(out, k)
			}
		}
		sort.Strings(out)
		return out
	}
	return lookup, used, unknown
}
