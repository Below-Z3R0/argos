package runtime

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	ort "github.com/yalue/onnxruntime_go"
)

// The ONNX Runtime environment is a process-wide singleton: the C library
// accepts one initialization and refuses the next one with "The onnxruntime
// has already been initialized". The first caller's shared library also wins
// for the rest of the process.
//
// So the state lives here, in one place, and every package that opens a
// session goes through InitORT: the first caller initializes, the rest
// reuse the environment that is already up. Two independent inits (one per
// package) is what made the load order decide whether the app started.
//
// The lock is not a sync.Once on purpose: a failed initialization must not
// freeze the error for the whole process, because the next caller may know
// a library that works. A successful initialization is remembered forever,
// so InitializeEnvironment runs exactly once.
var (
	ortMu          sync.Mutex
	ortInitialized bool
)

// DiscoverRuntime resolves the ONNX Runtime shared library: the explicit
// ARGOS_ORT_LIB first, then the copy bundled under <home>/runtime, then the
// system one.
//
// The bundled copy wins over the system package because the system one can
// be older than the API the Go binding asks for.
func DiscoverRuntime(home string) string {
	if lib := os.Getenv("ARGOS_ORT_LIB"); lib != "" {
		return lib
	}
	if home != "" {
		matches, _ := filepath.Glob(filepath.Join(home, "runtime", "onnxruntime-*", "lib", "libonnxruntime.so"))
		if len(matches) > 0 {
			sort.Strings(matches)
			return matches[len(matches)-1]
		}
	}
	return "/usr/lib/libonnxruntime.so"
}

// InitORT initializes the ONNX Runtime environment once per process and
// returns the shared result.
//
// library is the path to libonnxruntime.so. When it is empty the library is
// discovered (see DiscoverRuntime). The first successful call fixes the
// library for the rest of the process; later calls return without touching
// it, because the runtime is already loaded.
func InitORT(library string) error {
	ortMu.Lock()
	defer ortMu.Unlock()
	if ortInitialized {
		return nil
	}
	if library == "" {
		library = DiscoverRuntime(os.Getenv("ARGOS_HOME"))
	}
	ort.SetSharedLibraryPath(library)
	if err := ort.InitializeEnvironment(); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "already") {
			// Somebody else brought the environment up. It is usable, so
			// this is not a failure.
			ortInitialized = true
			return nil
		}
		return err
	}
	ortInitialized = true
	return nil
}
