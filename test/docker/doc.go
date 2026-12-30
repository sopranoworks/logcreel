// Package dockertest holds the test of the Dockerfile and compose.yaml
// (specification §14.4): LogCreel is brought up with docker compose on
// ports of the host's loopback, and a line sent to the TCP port is held
// and read through the MCP URL. Start it with
//
//	sh test/docker/run.sh
//
// The Go test in this directory is built with the tag "docker" and is run
// by that script in a golang container, which reaches the host's ports at
// host.docker.internal on Docker Desktop and at 127.0.0.1 from the host's
// network on Docker Engine on Linux.
package dockertest
