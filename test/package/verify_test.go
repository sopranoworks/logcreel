//go:build package

package packagetest

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The installed LogCreel runs with /etc/logcreel/config.yaml of the
// package: the default addresses, on the loopback of the container whose
// network this test shares.
const (
	tcpAddr  = "127.0.0.1:9514"
	endpoint = "http://127.0.0.1:9515/mcp"
)

// §14.2: a line sent to 127.0.0.1:9514 is held and served at
// http://127.0.0.1:9515/mcp, by the version the package was built with.
func TestInstalledLogCreelServes(t *testing.T) {
	c, err := net.Dial("tcp", tcpAddr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte(`{"logcreel.project":"pkg","log.level":"INFO","message":"sent to the packaged LogCreel"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	c.Close()

	client := mcp.NewClient(&mcp.Implementation{Name: "logcreel-package-test", Version: "0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if v := cs.InitializeResult().ServerInfo.Version; v != "1.0.0-rc1" {
		t.Errorf("server version %q, want 1.0.0-rc1", v)
	}
	var text string
	for i := 0; i < 250; i++ {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "grep_logs",
			Arguments: map[string]any{"project_id": "pkg", "pattern": "packaged LogCreel"}})
		if err != nil {
			t.Fatal(err)
		}
		text = res.Content[0].(*mcp.TextContent).Text
		if !res.IsError && strings.Contains(text, "sent to the packaged LogCreel") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Logf("grep_logs:\n%s", text)
	if !strings.Contains(text, "sent to the packaged LogCreel") {
		t.Errorf("the line is not served:\n%s", text)
	}
}
