// Package version holds the build version, set with -ldflags at build time.
package version

// Development is the version of a build that the release tool did not make (go build, go run).
const Development = "0.0.0-dev"

// Version is overridden by -X github.com/HosHaggag/rubban/internal/version.Version=<v>.
var Version = Development
