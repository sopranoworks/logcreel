// Package logback holds the test that sends to LogCreel from a real
// Logback JVM through logstash-logback-encoder's LogstashTcpSocketAppender
// and default LogstashEncoder, with the sample logback.xml the skill
// ships (skills/logcreel/senders/logback/) and no json_mapping in the
// daemon's configuration.
//
// It runs entirely in throwaway Docker containers; start it with
//
//	sh test/logback/run.sh
//
// The Go test in this directory is built with the tag "logback" and is
// run by that script inside the container where LogCreel runs.
package logback
