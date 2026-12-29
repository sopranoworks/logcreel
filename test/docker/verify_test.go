//go:build docker

package dockertest

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// §14.4: a line sent to the TCP port compose published is held and read
// through the MCP URL it published. test/docker/run.sh gives the two as
// LOGCREEL_E2E_TCP_ADDR and LOGCREEL_E2E_MCP_URL.
func TestComposedLogCreelServes(t *testing.T) {
	tcpAddr, endpoint := os.Getenv("LOGCREEL_E2E_TCP_ADDR"), os.Getenv("LOGCREEL_E2E_MCP_URL")
	if tcpAddr == "" || endpoint == "" {
		t.Fatal("LOGCREEL_E2E_TCP_ADDR and LOGCREEL_E2E_MCP_URL are not given")
	}
	c, err := net.Dial("tcp", tcpAddr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte(`{"logcreel.project":"compose","log.level":"WARN","message":"sent to LogCreel in Docker"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	c.Close()

	client := mcp.NewClient(&mcp.Implementation{Name: "logcreel-docker-test", Version: "0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	t.Logf("server %s %s", cs.InitializeResult().ServerInfo.Name, cs.InitializeResult().ServerInfo.Version)
	var text string
	for i := 0; i < 250; i++ {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "grep_logs",
			Arguments: map[string]any{"project_id": "compose", "pattern": "in Docker"}})
		if err != nil {
			t.Fatal(err)
		}
		text = res.Content[0].(*mcp.TextContent).Text
		if !res.IsError && strings.Contains(text, "sent to LogCreel in Docker") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Logf("grep_logs:\n%s", text)
	if !strings.Contains(text, "WARN") || !strings.Contains(text, "sent to LogCreel in Docker") {
		t.Errorf("the line is not served:\n%s", text)
	}
}
