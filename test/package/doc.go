// Package packagetest holds the test of the release packages (specification
// §14.2, §14.3, §14.5): scripts/package.sh builds them, the .deb is
// installed and run in throwaway Ubuntu containers, the macOS archives
// are checked on the host. Start it with
//
//	sh test/package/run.sh <scratch directory>
//
// The Go test in this directory is built with the tag "package" and is run
// by that script in a container that shares the network of the Ubuntu
// container where the installed LogCreel runs.
package packagetest
