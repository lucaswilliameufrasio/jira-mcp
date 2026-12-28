//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestBinaryUploadsByPathOnlyFromConfiguredDirs(t *testing.T) {
	binary := os.Getenv("JIRA_MCP_BINARY")
	if binary == "" {
		t.Skip("JIRA_MCP_BINARY is required for e2e tests")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "screen.png")
	const content = "\x89PNG\r\n\x1a\n\x00\xff"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		dirs     string
		accepted bool
	}{
		"configured":     {dir, true},
		"not configured": {"", false},
		"other folder":   {t.TempDir(), false},
	} {
		t.Run(name, func(t *testing.T) {
			received := make(chan string, 1)
			fakeJira := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				file, header, err := r.FormFile("file")
				if err != nil {
					http.Error(w, "invalid upload", http.StatusBadRequest)
					return
				}
				defer file.Close()
				body, _ := io.ReadAll(file)
				received <- header.Filename + ":" + string(body)
				_, _ = fmt.Fprintf(w, `[{"id":"42","filename":"screen.png","size":%d}]`, len(body))
			}))
			defer fakeJira.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cmd := exec.Command(binary)
			cmd.Env = append(os.Environ(), "JIRA_BASE_URL="+fakeJira.URL, "JIRA_DEPLOYMENT=cloud", "JIRA_EMAIL=e2e@example.com", "JIRA_API_TOKEN=e2e-token", "XDG_CONFIG_HOME="+t.TempDir(), "XDG_STATE_HOME="+t.TempDir(), "JIRA_MCP_UPLOAD_DIRS="+tc.dirs)
			session, err := mcp.NewClient(&mcp.Implementation{Name: "e2e-client", Version: "1.0.0"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "jira_upload_attachment", Arguments: map[string]any{"issue_key": "E2E-1", "path": path}})
			if err != nil {
				t.Fatal(err)
			}
			if result.IsError == tc.accepted {
				t.Fatalf("accepted = %v, result = %v", !result.IsError, result.Content[0])
			}
			if !tc.accepted {
				if len(received) != 0 {
					t.Fatal("refused upload reached Jira")
				}
				return
			}
			if got := <-received; got != "screen.png:"+content {
				t.Fatalf("Jira received %q", got)
			}
		})
	}
}

func TestBinaryRejectsInvalidUploadConfig(t *testing.T) {
	binary := os.Getenv("JIRA_MCP_BINARY")
	if binary == "" {
		t.Skip("JIRA_MCP_BINARY is required for e2e tests")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for setting, want := range map[string]string{
		"JIRA_MCP_UPLOAD_DIRS=relative":       "must contain only absolute paths",
		"JIRA_MCP_UPLOAD_ALLOWED_EXTENSIONS=": "JIRA_MCP_UPLOAD_ALLOWED_EXTENSIONS",
		"JIRA_MCP_UPLOAD_ADD_EXTENSIONS=.EXE": "JIRA_MCP_UPLOAD_ADD_EXTENSIONS",
		"JIRA_MCP_UPLOAD_MAX_MIB=0":           "JIRA_MCP_UPLOAD_MAX_MIB",
	} {
		cmd := exec.CommandContext(ctx, binary)
		cmd.Env = append(os.Environ(), "JIRA_BASE_URL=http://127.0.0.1:1", "JIRA_DEPLOYMENT=cloud", "JIRA_EMAIL=e2e@example.com", "JIRA_API_TOKEN=e2e-token", "XDG_CONFIG_HOME="+t.TempDir(), "XDG_STATE_HOME="+t.TempDir(), setting)
		output, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(output), want) {
			t.Fatalf("%s: err = %v, output = %s", setting, err, output)
		}
	}
}
