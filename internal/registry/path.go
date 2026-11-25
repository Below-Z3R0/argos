package registry

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/Below-Z3R0/argos/internal/config"
)

// UserCatalogPath is the optional override file. It sits next to the config,
// inside the state root.
//
// The root is the one the application uses, not the one the environment
// happens to point at. `config.Load()` freezes `paths.home` in the Config and
// every consumer of that Config —the model store, the bases, the runtime—
// works inside it: a catalogue outside that root is a catalogue nobody reads
// next to the models it pins.
//
// When the configuration moves the state root, a catalogue left in the old
// location keeps being used: the pins are content hashes, not paths, and
// losing them would silently drop the user's overrides.
func UserCatalogPath() (string, error) {
	root, err := stateRoot()
	if err != nil {
		return "", err
	}
	path, err := UserCatalogPathIn(root)
	if err != nil {
		return "", err
	}
	legacy, err := legacyCatalogPath()
	if err == nil && legacy != path && fileExists(legacy) && !fileExists(path) {
		return legacy, nil
	}
	return path, nil
}

// UserCatalogPathIn is the catalogue path inside an explicit root. It reads
// no environment and no file: two calls with the same root give the same
// path. A caller that already holds a Config uses this with
// `cfg.Paths.Home`.
func UserCatalogPathIn(root string) (string, error) {
	if root == "" {
		return "", errors.New("cannot resolve the home directory")
	}
	return filepath.Join(root, "models.yaml"), nil
}

// stateRoot is the directory the application keeps its state in.
//
// It is the `paths.home` of the loaded configuration when there is one: the
// configuration can move the state root somewhere else than the environment
// suggests, and then the catalogue has to move with it. Without a readable
// configuration the environment decides, as it did before.
func stateRoot() (string, error) {
	if path, err := config.FilePath(); err == nil {
		if cfg, err := config.Load(path); err == nil && cfg.Paths.Home != "" {
			return cfg.Paths.Home, nil
		}
	}
	home := config.Home()
	if home == "" {
		return "", errors.New("cannot resolve the home directory")
	}
	return home, nil
}

// legacyCatalogPath is where the catalogue lived before it followed the
// configuration: the home the environment points at.
func legacyCatalogPath() (string, error) {
	home := config.Home()
	if home == "" {
		return "", errors.New("cannot resolve the home directory")
	}
	return filepath.Join(home, "models.yaml"), nil
}

// fileExists reports whether path is a file that can be read.
func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
