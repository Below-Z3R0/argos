// Package runtime holds the primitives that describe the running process:
// its build identity, its behaviour metrics, and the data contract shared
// between the indexer and the store.
//
// Nothing here imports the rest of the project, which keeps the dependency
// graph acyclic.
package runtime

import "fmt"

// Set at build time with -ldflags.
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

// String returns a one-line build identifier.
func String() string {
	return fmt.Sprintf("%s (commit %s, built %s)", Version, Commit, Date)
}
