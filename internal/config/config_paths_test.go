package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// configEnvVars are every environment variable this package reads. The tests
// clear all of them first so the developer's real shell cannot change the
// outcome.
//
// t.Setenv forbids t.Parallel: the process environment is global state, so
// these tests are deliberately sequential.
var configEnvVars = []string{
	"ARGOS_HOME",
	"ARGOS_CONFIG",
	"ARGOS_COMPOSE_DIR",
	"ARGOS_VAULT",
	"ARGOS_QDRANT_URL",
	"ARGOS_SERVICE_URL",
	"ARGOS_LAYOUT_URL",
	"ARGOS_LAYOUT",
}

// clearConfigEnv unsets every variable the package reads. t.Setenv restores
// the previous values when the test ends.
func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, key := range configEnvVars {
		t.Setenv(key, "")
	}
}

// writeConfig writes a YAML config into a fresh temp dir and returns its path.
func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

// validConfig is Default() with an absolute home: the baseline every save
// and validation test starts from.
func validConfig(t *testing.T) Config {
	t.Helper()
	cfg := Default()
	cfg.Paths.Home = t.TempDir()
	return cfg
}

// loadConfig writes body as a config.yaml and loads it back.
func loadConfig(t *testing.T, body string) (Config, error) {
	t.Helper()
	return Load(writeConfig(t, body))
}

// --- paths ----------------------------------------------------------------

func TestHomeUsesArgosHome(t *testing.T) {
	clearConfigEnv(t)
	dir := t.TempDir()
	t.Setenv("ARGOS_HOME", dir)
	if got := Home(); got != dir {
		t.Fatalf("Home() = %q, want %q", got, dir)
	}
}

func TestHomeFallsBackToUserHome(t *testing.T) {
	clearConfigEnv(t)
	fake := t.TempDir()
	t.Setenv("HOME", fake)
	want := filepath.Join(fake, "Services", "argos")
	if got := Home(); got != want {
		t.Fatalf("Home() = %q, want %q", got, want)
	}
}

func TestHomeIsEmptyWithoutUserHome(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("HOME", "")
	if got := Home(); got != "" {
		t.Fatalf("Home() = %q, want empty", got)
	}
}

func TestFilePathPrefersArgosConfig(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("ARGOS_HOME", t.TempDir())
	t.Setenv("ARGOS_CONFIG", "/etc/argos/config.yaml")
	got, err := FilePath()
	if err != nil {
		t.Fatalf("FilePath: %v", err)
	}
	if got != "/etc/argos/config.yaml" {
		t.Fatalf("FilePath() = %q, want the ARGOS_CONFIG value", got)
	}
}

func TestFilePathLivesInsideArgosHome(t *testing.T) {
	clearConfigEnv(t)
	dir := t.TempDir()
	t.Setenv("ARGOS_HOME", dir)
	got, err := FilePath()
	if err != nil {
		t.Fatalf("FilePath: %v", err)
	}
	want := filepath.Join(dir, "config.yaml")
	if got != want {
		t.Fatalf("FilePath() = %q, want %q", got, want)
	}
}

func TestFilePathRejectsARelativeArgosHome(t *testing.T) {
	// BUG-10: a relative ARGOS_HOME used to produce a config path relative
	// to the working directory: the same value meant two different files
	// depending on where the binary was run.
	clearConfigEnv(t)
	t.Setenv("ARGOS_HOME", "relative/path")
	if _, err := FilePath(); err == nil {
		t.Fatal("FilePath must fail when ARGOS_HOME is relative")
	}
}

func TestHomeIsEmptyWithARelativeArgosHome(t *testing.T) {
	// BUG-10: Home() hands out the state root. A relative one is not a
	// usable root: every path built from it depends on the cwd.
	clearConfigEnv(t)
	t.Setenv("ARGOS_HOME", "relative/path")
	if got := Home(); got != "" {
		t.Fatalf("Home() = %q, want empty", got)
	}
}

func TestFilePathFailsWithoutHome(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("HOME", "")
	if _, err := FilePath(); err == nil {
		t.Fatal("FilePath must fail when the home directory cannot be resolved")
	}
}

func TestDefaultComposePointsAtAnExistingCheckout(t *testing.T) {
	// BUG-3: the default used to be a hardcoded path that no longer existed
	// (~/Documents/Github/argos), so `argosctl init` wrote no .env and said
	// nothing about it. The default is now the first checkout that really
	// holds a compose.yaml, and empty when there is none.
	clearConfigEnv(t)
	fake := t.TempDir()
	t.Setenv("HOME", fake)
	if got := composeDefault(); got != "" {
		t.Fatalf("composeDefault() = %q, want empty when no checkout exists", got)
	}

	checkout := filepath.Join(fake, "Documents", "Github", "Argos", "argos")
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := composeDefault(); got != "" {
		t.Fatalf("composeDefault() = %q, want empty when the checkout has no compose.yaml", got)
	}
	if err := os.WriteFile(filepath.Join(checkout, "compose.yaml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := composeDefault(); got != checkout {
		t.Fatalf("composeDefault() = %q, want %q", got, checkout)
	}
}

// TestComposeDefaultIgnoresTheEnvironment es el test invertido del que
// decía que defaultCompose() leía ARGOS_COMPOSE_DIR: los defaults son los
// del binario. El env lo aplica Load(), después del archivo.
func TestComposeDefaultIgnoresTheEnvironment(t *testing.T) {
	clearConfigEnv(t)
	dir := t.TempDir()
	t.Setenv("ARGOS_COMPOSE_DIR", dir)
	fake := t.TempDir()
	t.Setenv("HOME", fake)
	if got := composeDefault(); got != "" {
		t.Fatalf("composeDefault() = %q, want empty when no checkout exists", got)
	}
}

// TestVaultDefaultIgnoresTheEnvironment es el test invertido del que decía
// que defaultVault() leía ARGOS_VAULT: los defaults son los del binario. El
// env lo aplica Load(), después del archivo.
func TestVaultDefaultIgnoresTheEnvironment(t *testing.T) {
	clearConfigEnv(t)
	dir := t.TempDir()
	t.Setenv("ARGOS_VAULT", dir)
	fake := t.TempDir()
	t.Setenv("HOME", fake)
	want := filepath.Join(fake, "Documents", "Knowledge")
	if got := vaultDefault(); got != want {
		t.Fatalf("vaultDefault() = %q, want %q", got, want)
	}
}

func TestDefaultVaultFallsBackToUserHome(t *testing.T) {
	clearConfigEnv(t)
	fake := t.TempDir()
	t.Setenv("HOME", fake)
	want := filepath.Join(fake, "Documents", "Knowledge")
	if got := vaultDefault(); got != want {
		t.Fatalf("vaultDefault() = %q, want %q", got, want)
	}
}

func TestDefaultVaultAndComposeAreEmptyWithoutUserHome(t *testing.T) {
	// os.UserHomeDir fails when HOME is unset: both helpers give up and
	// return the empty string instead of a broken path.
	clearConfigEnv(t)
	t.Setenv("HOME", "")
	if got := vaultDefault(); got != "" {
		t.Fatalf("vaultDefault() = %q, want empty", got)
	}
	if got := composeDefault(); got != "" {
		t.Fatalf("composeDefault() = %q, want empty", got)
	}
}

func TestLoadExpandsTildeInThePathFields(t *testing.T) {
	// BUG-9: a leading "~" is expanded when the file is read: "~/Knowledge"
	// is the natural way to write a path and it used to be rejected as
	// relative.
	clearConfigEnv(t)
	fake := t.TempDir()
	t.Setenv("HOME", fake)

	cfg, err := loadConfig(t, "paths:\n  home: ~/Services/argos\n  vault: ~/Knowledge\n  compose: ~/Documents/Github/Argos/argos\n")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if want := filepath.Join(fake, "Services", "argos"); cfg.Paths.Home != want {
		t.Fatalf("paths.home = %q, want %q", cfg.Paths.Home, want)
	}
	if want := filepath.Join(fake, "Knowledge"); cfg.Paths.Vault != want {
		t.Fatalf("paths.vault = %q, want %q", cfg.Paths.Vault, want)
	}
	if want := filepath.Join(fake, "Documents", "Github", "Argos", "argos"); cfg.Paths.Compose != want {
		t.Fatalf("paths.compose = %q, want %q", cfg.Paths.Compose, want)
	}
}

func TestExpandTildeLeavesTheOtherPathsAlone(t *testing.T) {
	// Only a leading "~" is expanded: "~user/x" is another user's home and
	// "a~b" is a plain relative path.
	clearConfigEnv(t)
	fake := t.TempDir()
	t.Setenv("HOME", fake)
	if got := expandTilde("~user/x"); got != "~user/x" {
		t.Fatalf("expandTilde(~user/x) = %q, want it unchanged", got)
	}
	if got := expandTilde("a~b"); got != "a~b" {
		t.Fatalf("expandTilde(a~b) = %q, want it unchanged", got)
	}
	if got := expandTilde(""); got != "" {
		t.Fatalf("expandTilde(\"\") = %q, want empty", got)
	}
	if got, want := expandTilde("~"), fake; got != want {
		t.Fatalf("expandTilde(~) = %q, want %q", got, want)
	}
}

func TestExpandTildeKeepsThePathWhenTheHomeIsUnknown(t *testing.T) {
	// Without a home there is nothing to expand to: the path is returned as
	// it is and Validate() rejects it with its usual message.
	clearConfigEnv(t)
	t.Setenv("HOME", "")
	if got := expandTilde("~/Services/argos"); got != "~/Services/argos" {
		t.Fatalf("expandTilde = %q, want it unchanged", got)
	}
}

func TestDefaultHomeExpandsATilde(t *testing.T) {
	// BUG-9: the env overrides go through the same expansion as the file.
	clearConfigEnv(t)
	fake := t.TempDir()
	t.Setenv("HOME", fake)
	t.Setenv("ARGOS_HOME", "~/Services/argos")
	if want := filepath.Join(fake, "Services", "argos"); Home() != want {
		t.Fatalf("Home() = %q, want %q", Home(), want)
	}
}

// --- defaults -------------------------------------------------------------

// TestDefaultIgnoresTheEnvironment es el test invertido del que decía que
// Default() leía el entorno: los defaults son los del binario y nada más.
// El entorno lo aplica Load(), después del archivo.
func TestDefaultIgnoresTheEnvironment(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("ARGOS_QDRANT_URL", "http://qdrant:6334")
	t.Setenv("ARGOS_SERVICE_URL", "http://argosd:7712")
	t.Setenv("ARGOS_LAYOUT_URL", "http://docling:5001")
	t.Setenv("ARGOS_LAYOUT", "never")

	cfg := Default()
	if cfg.Qdrant.URL != "127.0.0.1:6334" {
		t.Fatalf("qdrant.url = %q, want the default of the binary", cfg.Qdrant.URL)
	}
	if cfg.Service.URL != "http://127.0.0.1:7712" {
		t.Fatalf("service.url = %q, want the default of the binary", cfg.Service.URL)
	}
	if cfg.Layout.URL != "http://127.0.0.1:5001" {
		t.Fatalf("layout.url = %q, want the default of the binary", cfg.Layout.URL)
	}
	if cfg.Layout.Mode != "auto" {
		t.Fatalf("layout.mode = %q, want the default of the binary", cfg.Layout.Mode)
	}
}

// TestLoadIgnoresABlankEnvironment es el test invertido del que decía que
// Default() caía al default con una variable en blanco: una variable en
// blanco no está puesta, así que no pisa el archivo.
func TestLoadIgnoresABlankEnvironment(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("ARGOS_QDRANT_URL", "   ")
	t.Setenv("ARGOS_SERVICE_URL", "")
	t.Setenv("ARGOS_LAYOUT_URL", " ")
	t.Setenv("ARGOS_LAYOUT", "")

	cfg, err := loadConfig(t, "qdrant:\n  url: 10.0.0.1:6334\n")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Qdrant.URL != "10.0.0.1:6334" {
		t.Fatalf("qdrant.url = %q, want the file value", cfg.Qdrant.URL)
	}
	if cfg.Service.URL != "http://127.0.0.1:7712" {
		t.Fatalf("service.url = %q, want the default", cfg.Service.URL)
	}
	if cfg.Layout.URL != "http://127.0.0.1:5001" {
		t.Fatalf("layout.url = %q, want the default", cfg.Layout.URL)
	}
	if cfg.Layout.Mode != "auto" {
		t.Fatalf("layout.mode = %q, want auto", cfg.Layout.Mode)
	}
}

func TestEnvOrStripsSchemesAndSpaces(t *testing.T) {
	cases := map[string]string{
		"http://qdrant:6334":  "qdrant:6334",
		"https://qdrant:6334": "qdrant:6334",
		"  qdrant:6334  ":     "qdrant:6334",
		"":                    "",
	}
	for in, want := range cases {
		t.Setenv("ARGOS_TEST_ENVOR", in)
		if got := envOr("ARGOS_TEST_ENVOR"); got != want {
			t.Fatalf("envOr(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFirstNonEmpty(t *testing.T) {
	if got := firstNonEmpty("", "   ", "value"); got != "value" {
		t.Fatalf("firstNonEmpty = %q", got)
	}
	if got := firstNonEmpty("", "  "); got != "" {
		t.Fatalf("firstNonEmpty = %q, want empty", got)
	}
}

// --- load -----------------------------------------------------------------

func TestLoadEnvironmentOverridesFile(t *testing.T) {
	// BUG-5 invertido: el entorno gana sobre el archivo. Load unmarshals
	// the document over the defaults and applies the environment after, so
	// a variable can override a file without editing the disk.
	clearConfigEnv(t)
	t.Setenv("ARGOS_QDRANT_URL", "qdrant:6334")
	t.Setenv("ARGOS_HOME", t.TempDir())

	cfg, err := loadConfig(t, "qdrant:\n  url: 127.0.0.1:6334\n")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Qdrant.URL != "qdrant:6334" {
		t.Fatalf("qdrant.url = %q, want the environment value", cfg.Qdrant.URL)
	}
}

// TestLoadEnvironmentOverridesEachKey is the table of the seven keys with an
// environment variable: the environment wins over the file, one key at a
// time.
func TestLoadEnvironmentOverridesEachKey(t *testing.T) {
	cases := []struct {
		name  string
		env   string
		value string
		file  string
		want  func(Config) string
	}{
		{
			name:  "qdrant.url",
			env:   "ARGOS_QDRANT_URL",
			value: "http://qdrant:6334",
			file:  "qdrant:\n  url: 127.0.0.1:6334\n",
			want:  func(c Config) string { return c.Qdrant.URL },
		},
		{
			name:  "service.url",
			env:   "ARGOS_SERVICE_URL",
			value: "http://argosd:7712",
			file:  "service:\n  url: http://127.0.0.1:7712\n",
			want:  func(c Config) string { return c.Service.URL },
		},
		{
			name:  "layout.url",
			env:   "ARGOS_LAYOUT_URL",
			value: "http://docling:5001",
			file:  "layout:\n  url: http://127.0.0.1:5001\n",
			want:  func(c Config) string { return c.Layout.URL },
		},
		{
			name:  "layout.mode",
			env:   "ARGOS_LAYOUT",
			value: "never",
			file:  "layout:\n  mode: always\n",
			want:  func(c Config) string { return c.Layout.Mode },
		},
		{
			name:  "paths.home",
			env:   "ARGOS_HOME",
			value: "/mnt/datos/argos",
			file:  "paths:\n  home: /srv/argos\n",
			want:  func(c Config) string { return c.Paths.Home },
		},
		{
			name:  "paths.vault",
			env:   "ARGOS_VAULT",
			value: "/mnt/datos/Knowledge",
			file:  "paths:\n  vault: /srv/Knowledge\n",
			want:  func(c Config) string { return c.Paths.Vault },
		},
		{
			name:  "paths.compose",
			env:   "ARGOS_COMPOSE_DIR",
			value: "/mnt/datos/compose",
			file:  "paths:\n  compose: /srv/compose\n",
			want:  func(c Config) string { return c.Paths.Compose },
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			clearConfigEnv(t)
			t.Setenv(c.env, c.value)

			cfg, err := loadConfig(t, c.file)
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			if got := c.want(cfg); got != c.value && got != strings.TrimPrefix(strings.TrimPrefix(c.value, "http://"), "https://") {
				t.Fatalf("%s = %q, want the environment value %q", c.name, got, c.value)
			}
		})
	}
}

// TestArgosConfigStillChoosesTheFile pins the exception: ARGOS_CONFIG picks
// the file that is read, before anything else.
func TestArgosConfigStillChoosesTheFile(t *testing.T) {
	clearConfigEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "otro.yaml")
	if err := os.WriteFile(path, []byte("qdrant:\n  url: 10.0.0.1:6334\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARGOS_CONFIG", path)
	t.Setenv("ARGOS_HOME", filepath.Join(dir, "home"))

	got, err := FilePath()
	if err != nil {
		t.Fatalf("FilePath: %v", err)
	}
	if got != path {
		t.Fatalf("FilePath() = %q, want %q", got, path)
	}
	cfg, err := Load(got)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Qdrant.URL != "10.0.0.1:6334" {
		t.Fatalf("qdrant.url = %q, want the value of the ARGOS_CONFIG file", cfg.Qdrant.URL)
	}
}

func TestLoadKeepsEnvironmentWhenFileOmitsTheKey(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("ARGOS_QDRANT_URL", "qdrant:6334")

	cfg, err := loadConfig(t, "search:\n  hybrid: false\n")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Qdrant.URL != "qdrant:6334" {
		t.Fatalf("qdrant.url = %q, want the environment value", cfg.Qdrant.URL)
	}
	if cfg.Search.Hybrid {
		t.Fatal("search.hybrid = true, want the file value false")
	}
}

func TestLoadMergesPartialSections(t *testing.T) {
	clearConfigEnv(t)

	cfg, err := loadConfig(t, "paths:\n  home: /srv/argos\n")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Paths.Home != "/srv/argos" {
		t.Fatalf("paths.home = %q", cfg.Paths.Home)
	}
	if cfg.Paths.Vault != vaultDefault() {
		t.Fatalf("paths.vault = %q, want the default", cfg.Paths.Vault)
	}
}

func TestLoadRejectsInvalidYaml(t *testing.T) {
	clearConfigEnv(t)

	_, err := loadConfig(t, "paths: [unterminated\n")
	if err == nil {
		t.Fatal("invalid YAML must fail")
	}
	if !strings.Contains(err.Error(), "parse config") {
		t.Fatalf("error = %v, want a parse error", err)
	}
}

func TestLoadRejectsSemanticallyInvalidConfig(t *testing.T) {
	clearConfigEnv(t)

	_, err := loadConfig(t, "resources:\n  mode: turbo\n")
	if err == nil {
		t.Fatal("an invalid mode must fail")
	}
	if !strings.Contains(err.Error(), "resources.mode") {
		t.Fatalf("error = %v, want the validation error", err)
	}
}

func TestLoadFailsOnUnreadablePath(t *testing.T) {
	clearConfigEnv(t)
	// A directory cannot be read as a file: the error is not "not exist".
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil {
		t.Fatal("reading a directory must fail")
	}
	if !strings.Contains(err.Error(), "read config") {
		t.Fatalf("error = %v, want a read error", err)
	}
}

func TestLoadMissingFileValidatesTheDefaults(t *testing.T) {
	// BUG-7: a missing file returns the defaults, and those defaults are
	// validated like any other config: a relative ARGOS_HOME fails here
	// instead of three layers down (or in Save).
	clearConfigEnv(t)
	t.Setenv("ARGOS_HOME", "relative/path")

	_, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if err == nil {
		t.Fatal("a relative ARGOS_HOME must fail the load")
	}
	if !strings.Contains(err.Error(), "paths.home must be absolute") {
		t.Fatalf("error = %v, want the home validation error", err)
	}
}

func TestLoadRejectsUnknownKeys(t *testing.T) {
	// BUG-8: a typo in a key was accepted silently: the section kept its
	// default and the user believed they had configured it.
	clearConfigEnv(t)

	_, err := loadConfig(t, "chuncking:\n  max_tokens: 100\n")
	if err == nil {
		t.Fatal("an unknown key must fail")
	}
	if !strings.Contains(err.Error(), "parse config") {
		t.Fatalf("error = %v, want a parse error", err)
	}
	if !strings.Contains(err.Error(), "chuncking") {
		t.Fatalf("error = %v, want the offending key in the message", err)
	}
}

func TestLoadAcceptsAnEmptyFile(t *testing.T) {
	// An empty config file is not an error: the defaults stand.
	clearConfigEnv(t)

	cfg, err := loadConfig(t, "")
	if err != nil {
		t.Fatalf("an empty file must load: %v", err)
	}
	if cfg.Chunking.MaxTokens != Default().Chunking.MaxTokens {
		t.Fatalf("chunking.max_tokens = %d, want the default", cfg.Chunking.MaxTokens)
	}
}

// --- save -----------------------------------------------------------------

func TestLoadRejectsTwoDocuments(t *testing.T) {
	// A config file with two YAML documents is a mistake, not a merge: the
	// second one would be silently ignored.
	clearConfigEnv(t)

	_, err := loadConfig(t, "search:\n  hybrid: true\n---\nsearch:\n  hybrid: false\n")
	if err == nil {
		t.Fatal("two documents must fail")
	}
	if !strings.Contains(err.Error(), "single document") {
		t.Fatalf("error = %v, want the single-document error", err)
	}
}

func TestSaveDoesNotPersistAnEmptyCompose(t *testing.T) {
	// The empty compose would shadow the detected default: the file wins
	// over the default, so a "compose: \"\"" saved once would leave the
	// config without compose forever, even after the checkout appears.
	clearConfigEnv(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := validConfig(t)
	cfg.Paths.Compose = ""
	if err := cfg.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "compose:") {
		t.Fatalf("an empty compose must not be written:\n%s", data)
	}
}

func TestLoadKeepsTheDetectedComposeWhenTheFileHasNone(t *testing.T) {
	// A file without compose keeps the detected default: the compose is
	// where the stack is, and the file does not get to freeze it at "no
	// checkout".
	clearConfigEnv(t)
	fake := t.TempDir()
	t.Setenv("HOME", fake)
	checkout := filepath.Join(fake, "Documents", "Github", "Argos", "argos")
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, "compose.yaml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := loadConfig(t, "paths:\n  home: /srv/argos\n")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Paths.Compose != checkout {
		t.Fatalf("paths.compose = %q, want the detected %q", cfg.Paths.Compose, checkout)
	}
}

func TestLoadFallsBackToTheDetectedComposeWhenTheFileSetsItEmpty(t *testing.T) {
	// An explicit "compose: \"\"" in the file is "not set": the file wins
	// over the default everywhere else, but a frozen empty value would
	// leave the config without compose forever.
	clearConfigEnv(t)
	fake := t.TempDir()
	t.Setenv("HOME", fake)
	checkout := filepath.Join(fake, "Documents", "Github", "Argos", "argos")
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, "compose.yaml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := loadConfig(t, "paths:\n  compose: \"\"\n")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Paths.Compose != checkout {
		t.Fatalf("paths.compose = %q, want the detected %q", cfg.Paths.Compose, checkout)
	}
}

func TestSaveCreatesTheDirectory(t *testing.T) {
	clearConfigEnv(t)
	path := filepath.Join(t.TempDir(), "a", "b", "config.yaml")
	cfg := validConfig(t)
	if err := cfg.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("stat: %v", err)
	}
}

func TestSaveRejectsAnInvalidConfig(t *testing.T) {
	clearConfigEnv(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := Default()
	cfg.Paths.Home = "relative/path"
	if err := cfg.Save(path); err == nil {
		t.Fatal("save must validate first")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("nothing must be written when the config is invalid")
	}
}

func TestSaveFailsWhenTheDirectoryCannotBeCreated(t *testing.T) {
	clearConfigEnv(t)
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := validConfig(t)
	if err := cfg.Save(filepath.Join(blocker, "config.yaml")); err == nil {
		t.Fatal("save must fail when the parent is a file")
	}
}

func TestSaveFailsWhenTheDirectoryIsReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	clearConfigEnv(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	cfg := validConfig(t)
	if err := cfg.Save(filepath.Join(dir, "config.yaml")); err == nil {
		t.Fatal("save must fail on a read-only directory")
	}
}

func TestSaveRoundTripsEverySection(t *testing.T) {
	clearConfigEnv(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := validConfig(t)
	cfg.Paths.Vault = t.TempDir()
	cfg.Paths.Compose = t.TempDir()
	cfg.Defaults.Embedding = "qwen3-embed-0.6b"
	cfg.Defaults.Reranker = "qwen3-reranker-0.6b"
	cfg.Filters.Include = []string{".md", ".pdf"}
	cfg.Filters.Exclude = []string{"draft"}
	cfg.Filters.ExcludeDirs = []string{".git"}
	cfg.Chunking = Chunking{MaxTokens: 512, MinTokens: 256, Overlap: 64}
	cfg.Qdrant = Qdrant{URL: "qdrant:6334", RESTURL: "http://qdrant:6333", SnapshotsPath: "/qdrant/snapshots"}
	cfg.Service = Service{URL: "http://argosd:7712"}
	cfg.Layout = Layout{URL: "http://docling:5001", Mode: "always"}
	cfg.Index = Index{Collection: "argos_knowledge", Dims: 512, Quantization: "none"}
	cfg.Search = Search{Hybrid: false}
	cfg.Resources = Resources{Mode: "cpu", Devices: Devices{Embed: "cpu", Rerank: "gpu"}, Threads: 4, Batch: 8, PauseAtPct: 50}

	if err := cfg.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !reflect.DeepEqual(got, cfg) {
		t.Fatalf("round trip mismatch:\n got %+v\nwant %+v", got, cfg)
	}
}

func TestSaveUsesTheYamlKeys(t *testing.T) {
	clearConfigEnv(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := validConfig(t)
	cfg.Resources.PauseAtPct = 42
	if err := cfg.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	for _, key := range []string{"paths:", "defaults:", "filters:", "chunking:", "qdrant:", "service:", "layout:", "index:", "search:", "resources:", "pause_at_pct: 42"} {
		if !strings.Contains(body, key) {
			t.Fatalf("the saved YAML must contain %q:\n%s", key, body)
		}
	}
}

// --- validate -------------------------------------------------------------

func TestValidateRejectsEveryBadValue(t *testing.T) {
	cases := map[string]func(*Config){
		"empty home":        func(c *Config) { c.Paths.Home = "" },
		"relative home":     func(c *Config) { c.Paths.Home = "relative/path" },
		"empty vault":       func(c *Config) { c.Paths.Vault = "" },
		"relative vault":    func(c *Config) { c.Paths.Vault = "relative/path" },
		"relative compose":  func(c *Config) { c.Paths.Compose = "relative/path" },
		"unknown mode":      func(c *Config) { c.Resources.Mode = "turbo" },
		"empty qdrant url":  func(c *Config) { c.Qdrant.URL = "" },
		"unknown layout":    func(c *Config) { c.Layout.Mode = "sometimes" },
		"unknown quant":     func(c *Config) { c.Index.Quantization = "fp16" },
		"negative dims":     func(c *Config) { c.Index.Dims = -1 },
		"huge dims":         func(c *Config) { c.Index.Dims = 9000 },
		"bad embed device":  func(c *Config) { c.Resources.Devices.Embed = "tpu" },
		"bad rerank device": func(c *Config) { c.Resources.Devices.Rerank = "tpu" },
		"min above max":     func(c *Config) { c.Chunking = Chunking{MaxTokens: 100, MinTokens: 200} },
		"negative min":      func(c *Config) { c.Chunking = Chunking{MaxTokens: 100, MinTokens: -1} },
		"overlap too big":   func(c *Config) { c.Chunking = Chunking{MaxTokens: 100, Overlap: 100} },
		"negative overlap":  func(c *Config) { c.Chunking = Chunking{MaxTokens: 100, Overlap: -1} },
		"pause too high":    func(c *Config) { c.Resources.PauseAtPct = 101 },
		"negative pause":    func(c *Config) { c.Resources.PauseAtPct = -1 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := validConfig(t)
			mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected a validation error for %q", name)
			}
		})
	}
}

// TestValidateAcceptsAnEmptyCollection es el test invertido del que decía
// que la colección vacía era inválida: `index.collection` es vacío por
// defecto (no hay colección hasta que se crea una base) y una config así es
// legal.
func TestValidateAcceptsAnEmptyCollection(t *testing.T) {
	cfg := validConfig(t)
	cfg.Index.Collection = ""
	if err := cfg.Validate(); err != nil {
		t.Fatalf("una colección vacía es legal (es el default): %v", err)
	}
}

func TestValidateAcceptsAnAbsoluteVaultAndAnEmptyCompose(t *testing.T) {
	// BUG-6: the vault is the corpus root and is validated like the home.
	// An empty compose is legal: it means "no checkout", and `argosctl init`
	// skips the compose step when it is empty.
	cfg := validConfig(t)
	cfg.Paths.Vault = t.TempDir()
	cfg.Paths.Compose = ""
	if err := cfg.Validate(); err != nil {
		t.Fatalf("an absolute vault and an empty compose must be accepted: %v", err)
	}
}

func TestValidateAcceptsTheAllowedValues(t *testing.T) {
	cases := map[string][]string{
		"resources.mode":     {"", "auto", "cpu", "gpu", "mixed"},
		"layout.mode":        {"", "auto", "always", "never"},
		"index.quantization": {"", "none", "int8"},
		"resources.devices":  {"", "auto", "cpu", "gpu"},
	}
	apply := map[string]func(*Config, string){
		"resources.mode":     func(c *Config, v string) { c.Resources.Mode = v },
		"layout.mode":        func(c *Config, v string) { c.Layout.Mode = v },
		"index.quantization": func(c *Config, v string) { c.Index.Quantization = v },
		"resources.devices":  func(c *Config, v string) { c.Resources.Devices = Devices{Embed: v, Rerank: v} },
	}
	for field, values := range cases {
		for _, v := range values {
			t.Run(field+"="+v, func(t *testing.T) {
				cfg := validConfig(t)
				apply[field](&cfg, v)
				if err := cfg.Validate(); err != nil {
					t.Fatalf("%s %q must be accepted: %v", field, v, err)
				}
			})
		}
	}
}

func TestValidateIgnoresChunkingWhenMaxTokensIsZero(t *testing.T) {
	cfg := validConfig(t)
	cfg.Chunking = Chunking{MaxTokens: 0, MinTokens: 500, Overlap: 120}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("chunking must be ignored when max_tokens is 0: %v", err)
	}
}

func TestValidateAcceptsTheBoundaries(t *testing.T) {
	cfg := validConfig(t)
	// BUG-11: 8192 was accepted because the ceiling was a round number, not
	// a fact about the catalogue: no model in it produces more than 1024.
	cfg.Index.Dims = 1024
	cfg.Resources.PauseAtPct = 0
	cfg.Chunking = Chunking{MaxTokens: 100, MinTokens: 100, Overlap: 99}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("the boundaries must be accepted: %v", err)
	}

	cfg.Index.Dims = 1025
	if err := cfg.Validate(); err == nil {
		t.Fatal("dims above the biggest catalogue model must be rejected")
	}
	cfg.Index.Dims = 1024

	cfg.Resources.PauseAtPct = 100
	cfg.Chunking = Chunking{MaxTokens: 100, MinTokens: 0, Overlap: 0}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("the boundaries must be accepted: %v", err)
	}
}

func TestValidateAcceptsATildePathOnlyAsNonAbsolute(t *testing.T) {
	// The expansion happens in Load() and in the path helpers, before the
	// validation. Validate() receives an already built Config: a "~" path in
	// it is still relative and is rejected as such.
	cfg := Default()
	cfg.Paths.Home = "~/Services/argos"
	err := cfg.Validate()
	if err == nil {
		t.Fatal("a tilde path must not validate")
	}
	if !strings.Contains(err.Error(), "must be absolute") {
		t.Fatalf("error = %v, want an absolute-path error", err)
	}
}
