// Package log4j2 holds the test that sends to LogCreel from a real Log4j2
// JVM using the shipped template and sample configuration unchanged.
//
// It runs entirely in throwaway Docker containers; start it with
//
//	sh test/log4j2/run.sh
//
// The Go test in this directory is built with the tag "log4j2" and is run
// by that script inside the container where LogCreel runs.
package log4j2
