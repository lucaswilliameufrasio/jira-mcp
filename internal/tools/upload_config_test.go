package tools

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"jira-mcp/internal/jira"
)

func TestUploadRejectsDisguisedContent(t *testing.T) {
	dir := t.TempDir()
	f := newUploadFixture(t, dir)
	for name, content := range map[string]string{
		"clip.mp4": "MZ\x90\x00", "app.txt": "\x7fELF", "script.log": "#!/bin/sh\n",
		"fake.png": "%PDF-1.5", "bad.svg": `<svg><script/></svg>`,
		"bad.xml": `<svg onload="alert(1)"/>`,
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		f.expectRefusal(t, map[string]any{"path": path}, "conteúdo")
		f.expectRefusal(t, map[string]any{"filename": name, "data": base64.StdEncoding.EncodeToString([]byte(content))}, "conteúdo")
	}
	f.expectRefusal(t, map[string]any{"path": writeUploadFile(t, dir, "clip.mp4"), "filename": "clip.txt"}, "tipo")
}

func testUploadConfig(t *testing.T, key, value string) UploadConfig {
	t.Helper()
	cfg, err := parseUploadConfig(func(k string) (string, bool) { return value, k == key })
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestUploadMP4(t *testing.T) {
	dir := t.TempDir()
	f := newUploadFixture(t, dir)
	text, failed := f.upload(t, map[string]any{"path": writeUploadFile(t, dir, "Tela.MP4")})
	if failed || f.contentType != "video/mp4" || string(f.content) != mp4Marker {
		t.Fatalf("upload %s: %q", text, f.contentType)
	}
}

func TestUploadConfiguredExtensions(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{UploadExtensionsEnv, UploadExtraEnv} {
		cfg := testUploadConfig(t, key, " .WAV "+string(filepath.ListSeparator)+"wav")
		f := configuredUploadFixture(t, cfg, dir)
		mp4 := map[string]any{"path": writeUploadFile(t, dir, "clip.mp4")}
		if key == UploadExtensionsEnv {
			f.expectRefusal(t, mp4, "tipo de arquivo")
			f.expectRefusal(t, map[string]any{"filename": "a.pdf", "data": "YQ=="}, "tipo de arquivo")
		} else if text, failed := f.upload(t, mp4); failed {
			t.Fatal(text)
		}
		if text, failed := f.upload(t, map[string]any{"filename": "a.wav", "data": base64.StdEncoding.EncodeToString([]byte("RIFF\x04\x00\x00\x00WAVE"))}); failed || f.contentType != "audio/wav" {
			t.Fatal(text)
		}
		list, err := f.session.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var desc string
		for _, tool := range list.Tools {
			if tool.Name == "jira_upload_attachment" {
				desc = tool.Description
			}
		}
		if strings.Count(desc, "wav") != 1 || strings.Contains(desc, "mp4") != (key == UploadExtraEnv) || !strings.Contains(desc, "100 MiB") || !strings.Contains(desc, "15 MiB") {
			t.Fatal(desc)
		}
	}
}

func TestInvalidUploadConfig(t *testing.T) {
	for _, key := range []string{UploadExtensionsEnv, UploadExtraEnv, UploadMaxEnv} {
		values := []string{"", ".", "mp4" + string(filepath.ListSeparator), "../png", "..jpg", "sh", ".EXE", "app", "dmg", "js", "py", "bat", "ps1", "jar", "cmd", "vbs"}
		if key == UploadMaxEnv {
			values = []string{"", "0", "-1", "1.5", "513"}
		}
		for _, v := range values {
			_, err := parseUploadConfig(func(k string) (string, bool) { return v, k == key })
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("%s=%q: %v", key, v, err)
			}
		}
	}
	if _, err := parseUploadConfig(func(string) (string, bool) { return "png", true }); err == nil {
		t.Fatal("accepted conflicting lists")
	}
}

func TestUploadDataLimit(t *testing.T) {
	f := configuredUploadFixture(t, testUploadConfig(t, UploadMaxEnv, "1"))
	// One byte over has the same Base64 length as the allowed size.
	for _, n := range []int{mib + 1, mib} {
		args := map[string]any{"filename": "a.txt", "data": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("a"), n))}
		if n > mib {
			f.expectRefusal(t, args, "1 MiB")
		} else if text, failed := f.upload(t, args); failed || len(f.content) != mib {
			t.Fatal(text)
		}
	}
}

func TestUploadJiraSizeError(t *testing.T) {
	session := planningSession(t, jira.DeploymentCloud, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, fileMarker, http.StatusRequestEntityTooLarge)
	})
	result, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: "jira_upload_attachment", Arguments: map[string]any{"issue_key": "A-1", "filename": "a.mp4", "data": base64.StdEncoding.EncodeToString([]byte(mp4Marker))}})
	if err != nil || !result.IsError {
		t.Fatalf("expected size refusal: %v", err)
	}
	text := result.Content[0].(*sdk.TextContent).Text
	if !strings.Contains(text, "Jira") || !strings.Contains(text, "limite de tamanho") || strings.Contains(text, fileMarker) {
		t.Fatal(text)
	}
}
