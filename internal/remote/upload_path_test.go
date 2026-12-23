package remote

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"jira-mcp/internal/tools"
)

// A remote caller must never read files from the host, even when the operator
// has the stdio variable set.
func TestRemoteMCPRefusesUploadByPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "host.txt")
	if err := os.WriteFile(path, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(tools.UploadDirsEnv, dir)
	var hits atomic.Int32
	fake := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer fake.Close()

	key := make([]byte, 32)
	store := &memoryStore{values: make(map[string][]byte)}
	accessToken, err := seal(key, "synthetic-access-token")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(t.Context(), "mcp:user:user-1", userRecord{AccountID: "account-1", CloudID: "cloud-1", Tools: []string{"jira_upload_attachment"}, AccessToken: accessToken, ExpiresAt: time.Now().Add(time.Hour)}, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(t.Context(), "mcp:token:mcp-token", accessSession{UserID: "user-1"}, time.Hour); err != nil {
		t.Fatal(err)
	}
	server, err := New(Config{PublicURL: "https://mcp.example", AtlassianID: "client", AtlassianKey: "secret", AtlassianAPIURL: fake.URL, Store: store, EncryptionKey: key})
	if err != nil {
		t.Fatal(err)
	}
	host := httptest.NewServer(server)
	defer host.Close()
	transport := &sdk.StreamableClientTransport{Endpoint: host.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerTransport{token: "mcp-token", base: http.DefaultTransport}}, DisableStandaloneSSE: true}
	session, err := sdk.NewClient(&sdk.Implementation{Name: "unit-client", Version: "1.0.0"}, nil).Connect(t.Context(), transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	result, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: "jira_upload_attachment", Arguments: map[string]any{"issue_key": "A-1", "path": path}})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError || !strings.Contains(result.Content[0].(*sdk.TextContent).Text, "path está desativado") || hits.Load() != 0 {
		t.Fatalf("result = %v, Jira requests = %d", result.Content[0], hits.Load())
	}
}
