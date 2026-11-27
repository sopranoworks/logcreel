// Package throughput holds the measurement of LogCreel's receipt
// throughput (specification §2): lines per second received and held with
// the default configuration, from one connection and from four at once,
// with no trap and with traps.max_per_run regex traps on the run.
//
// It is run on demand, not by go test ./...: the Go test in this
// directory is built with the tag "throughput". Start it with
//
//	nice -n 10 go test -tags throughput -count=1 -v ./test/throughput/
//
// README.md states the result and the machine it was measured on.
package throughput
