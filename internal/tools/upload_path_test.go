package tools

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"jira-mcp/internal/jira"
	"jira-mcp/internal/mcp"
)

// fileMarker is synthetic content that must never appear in an error.
const fileMarker = "synthetic-file-content"
const mp4Marker = "\x00\x00\x00\x18ftypisom\x00\x00\x00\x00isommp42"
const pngMarker = "\x89PNG\r\n\x1a\n" + fileMarker

type uploadFixture struct {
	session     *sdk.ClientSession
	requests    atomic.Int32
	filename    string
	contentType string
	content     []byte
}

func newUploadFixture(t *testing.T, dirs ...string) *uploadFixture {
	return configuredUploadFixture(t, defaultUploadConfig(), dirs...)
}

func configuredUploadFixture(t *testing.T, cfg UploadConfig, dirs ...string) *uploadFixture {
	t.Helper()
	fixture := &uploadFixture{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.requests.Add(1)
		file, header, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = file.Close() }()
		fixture.filename = header.Filename
		fixture.contentType = header.Header.Get("Content-Type")
		if fixture.content, err = io.ReadAll(file); err != nil {
			t.Error(err)
		}
		_, _ = fmt.Fprintf(w, `[{"id":"42","filename":%q,"size":%d}]`, header.Filename, len(fixture.content))
	}))
	t.Cleanup(api.Close)
	client := jira.NewClient(jira.Config{BaseURL: api.URL, BearerToken: "fixture"})
	host := httptest.NewServer(mcp.NewHTTPHandler(func(*http.Request) *mcp.Server {
		server := mcp.NewServer("jira", "test")
		RegisterWithUploads(server, client, cfg, dirs...)
		return server
	}))
	t.Cleanup(host.Close)
	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), &sdk.StreamableClientTransport{Endpoint: host.URL, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	fixture.session = session
	return fixture
}

func (f *uploadFixture) upload(t *testing.T, args map[string]any) (string, bool) {
	t.Helper()
	args["issue_key"] = "A-1"
	result, err := f.session.CallTool(t.Context(), &sdk.CallToolParams{Name: "jira_upload_attachment", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return result.Content[0].(*sdk.TextContent).Text, result.IsError
}

func (f *uploadFixture) expectRefusal(t *testing.T, args map[string]any, want string) {
	t.Helper()
	text, isError := f.upload(t, args)
	if !isError || !strings.Contains(text, want) {
		t.Fatalf("expected error containing %q, got isError=%v %q", want, isError, text)
	}
	if strings.Contains(text, fileMarker) {
		t.Fatalf("error exposes file content: %q", text)
	}
	if f.requests.Load() != 0 {
		t.Fatal("refused upload reached Jira")
	}
}

func writeUploadFile(t *testing.T, parts ...string) string {
	t.Helper()
	path := filepath.Join(parts...)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	content := fileMarker
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4":
		content = mp4Marker
	case ".png":
		content = pngMarker
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func symlink(t *testing.T, target, link string) string {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	return link
}

func TestUploadByPathSendsFile(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	image := writeUploadFile(t, second, "nested", "Tela.PNG")
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"default filename":  {map[string]any{"path": image}, "Tela.PNG"},
		"explicit filename": {map[string]any{"path": image, "filename": "erro.png"}, "erro.png"},
		"dot dot inside":    {map[string]any{"path": second + "/nested/../nested/Tela.PNG"}, "Tela.PNG"},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newUploadFixture(t, first, second)
			text, isError := fixture.upload(t, tc.args)
			if isError || !strings.Contains(text, "ID: 42") {
				t.Fatal(text)
			}
			if fixture.filename != tc.want || string(fixture.content) != pngMarker {
				t.Fatalf("Jira received %q with %d bytes", fixture.filename, len(fixture.content))
			}
		})
	}
}

func TestUploadByPathAcceptsCommonTypes(t *testing.T) {
	dir := t.TempDir()
	cfg := defaultUploadConfig()
	for _, extension := range cfg.extensions {
		if _, _, err := cfg.readUploadFile(writeUploadFile(t, dir, "file."+extension), []string{dir}); err != nil || jira.UploadContentType(extension) == "" {
			t.Errorf("%s: %v", extension, err)
		}
	}
}

func TestUploadByPathFollowsLinksOnlyInsideAllowedDirs(t *testing.T) {
	base := t.TempDir()
	allowed := filepath.Join(base, "allowed")
	inside := writeUploadFile(t, allowed, "real.png")
	link := symlink(t, inside, filepath.Join(allowed, "link.txt"))
	linkedDir := symlink(t, allowed, filepath.Join(base, "linked-dir"))

	name, _, err := defaultUploadConfig().readUploadFile(link, []string{linkedDir})
	if err != nil || name != "real.png" {
		t.Fatalf("name = %q, err = %v", name, err)
	}
}

func TestUploadByPathRefusals(t *testing.T) {
	base := t.TempDir()
	allowed := filepath.Join(base, "allowed")
	image := writeUploadFile(t, allowed, "ok.png")
	outside := writeUploadFile(t, base, "outside.txt")
	sibling := writeUploadFile(t, base, "allowed-sibling", "file.txt")
	hidden := writeUploadFile(t, allowed, ".hidden.txt")
	hiddenDir := writeUploadFile(t, allowed, ".aws", "file.txt")
	key := writeUploadFile(t, allowed, "id_rsa")
	pem := writeUploadFile(t, allowed, "server.pem")
	if err := os.Mkdir(filepath.Join(allowed, "folder.png"), 0o700); err != nil {
		t.Fatal(err)
	}
	const forbidden = "fora das pastas permitidas"
	cases := map[string]struct {
		args map[string]any
		want string
	}{
		"neither source":       {map[string]any{"filename": "a.png"}, "exatamente um"},
		"both sources":         {map[string]any{"path": image, "data": "", "filename": "a.png"}, "exatamente um"},
		"data needs filename":  {map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("x"))}, "filename"},
		"empty path":           {map[string]any{"path": ""}, "absoluto"},
		"relative path":        {map[string]any{"path": "ok.png"}, "absoluto"},
		"outside":              {map[string]any{"path": outside}, forbidden},
		"missing":              {map[string]any{"path": filepath.Join(allowed, "missing.png")}, forbidden},
		"sibling prefix":       {map[string]any{"path": sibling}, forbidden},
		"dot dot escape":       {map[string]any{"path": allowed + "/../outside.txt"}, forbidden},
		"hidden file":          {map[string]any{"path": hidden}, "oculta"},
		"hidden folder":        {map[string]any{"path": hiddenDir}, "oculta"},
		"directory":            {map[string]any{"path": filepath.Join(allowed, "folder.png")}, "diretório"},
		"allowed dir itself":   {map[string]any{"path": allowed}, "diretório"},
		"no extension":         {map[string]any{"path": key}, "tipo de arquivo"},
		"unsupported type":     {map[string]any{"path": pem}, "tipo de arquivo"},
		"script":               {map[string]any{"path": writeUploadFile(t, allowed, "run.sh"), "filename": "safe.mp4"}, "tipo de arquivo"},
		"inline script":        {map[string]any{"data": "YQ==", "filename": "run.SH"}, "tipo de arquivo"},
		"unsupported filename": {map[string]any{"path": image, "filename": "run.exe"}, "tipo de arquivo"},
		"filename with path":   {map[string]any{"path": image, "filename": "../a.png"}, "sem caminho"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			newUploadFixture(t, allowed).expectRefusal(t, tc.args, tc.want)
		})
	}

	links := map[string]struct{ target, want string }{
		"link to outside file": {outside, forbidden},
		"link to hidden file":  {hidden, "oculta"},
		"link hiding type":     {pem, "tipo de arquivo"},
	}
	for name, tc := range links {
		t.Run(name, func(t *testing.T) {
			link := symlink(t, tc.target, filepath.Join(allowed, strings.ReplaceAll(name, " ", "-")+".png"))
			newUploadFixture(t, allowed).expectRefusal(t, map[string]any{"path": link}, tc.want)
		})
	}
	t.Run("link to outside folder", func(t *testing.T) {
		link := symlink(t, base, filepath.Join(allowed, "up"))
		newUploadFixture(t, allowed).expectRefusal(t, map[string]any{"path": filepath.Join(link, "outside.txt")}, forbidden)
	})
}

func TestUploadByPathHidesWhetherOutsideFileExists(t *testing.T) {
	base := t.TempDir()
	allowed := filepath.Dir(writeUploadFile(t, base, "allowed", "ok.png"))
	_, _, existing := defaultUploadConfig().readUploadFile(writeUploadFile(t, base, "outside.txt"), []string{allowed})
	_, _, missing := defaultUploadConfig().readUploadFile(filepath.Join(base, "missing.txt"), []string{allowed})
	if existing == nil || missing == nil || existing.Error() != missing.Error() {
		t.Fatalf("existing = %v, missing = %v", existing, missing)
	}
}

func TestUploadByPathIsDisabledWithoutConfiguredDirs(t *testing.T) {
	path := writeUploadFile(t, t.TempDir(), "ok.png")
	t.Setenv(UploadDirsEnv, filepath.Dir(path))
	newUploadFixture(t).expectRefusal(t, map[string]any{"path": path}, UploadDirsEnv)
}

func TestUploadByPathIgnoresMissingConfiguredDir(t *testing.T) {
	path := writeUploadFile(t, t.TempDir(), "ok.png")
	missing := filepath.Join(t.TempDir(), "missing")
	if _, _, err := defaultUploadConfig().readUploadFile(path, []string{missing}); err == nil {
		t.Fatal("expected refusal when the only configured directory is missing")
	}
	if _, _, err := defaultUploadConfig().readUploadFile(path, []string{missing, filepath.Dir(path)}); err != nil {
		t.Fatal(err)
	}
}

func TestUploadByPathSizeLimit(t *testing.T) {
	path := writeUploadFile(t, t.TempDir(), "large.mp4")
	cfg := testUploadConfig(t, UploadMaxEnv, "16")
	fixture := configuredUploadFixture(t, cfg, filepath.Dir(path))
	if cfg.dataLimit() != 15*mib || cfg.maxBytes != 16*mib {
		t.Fatal("unexpected limits")
	}
	if err := os.Truncate(path, int64(cfg.maxBytes)+1); err != nil {
		t.Fatal(err)
	}
	fixture.expectRefusal(t, map[string]any{"path": path}, "16 MiB")
	if err := os.Truncate(path, int64(cfg.maxBytes)); err != nil {
		t.Fatal(err)
	}
	if text, isError := fixture.upload(t, map[string]any{"path": path}); isError || len(fixture.content) != cfg.maxBytes {
		t.Fatalf("upload at limit: %s (%d bytes)", text, len(fixture.content))
	}
}

func TestParseUploadDirs(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	separator := string(filepath.ListSeparator)
	dirs, err := ParseUploadDirs(first + separator + separator + " " + second + " ")
	if err != nil || len(dirs) != 2 || dirs[0] != first || dirs[1] != second {
		t.Fatalf("dirs = %v, err = %v", dirs, err)
	}
	if dirs, err := ParseUploadDirs(""); err != nil || len(dirs) != 0 {
		t.Fatalf("empty value: dirs = %v, err = %v", dirs, err)
	}
	for _, value := range []string{"relative", "~/files", first + separator + "."} {
		if _, err := ParseUploadDirs(value); err == nil {
			t.Errorf("%q: expected error", value)
		}
	}
}

func TestUploadToolTellsAgentWhereToPutFiles(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	for name, tc := range map[string]struct {
		dirs []string
		want []string
	}{
		"configured":     {[]string{first, second}, []string{first, second, "copie"}},
		"not configured": {nil, []string{"Desativado", UploadDirsEnv}},
	} {
		t.Run(name, func(t *testing.T) {
			listed, err := newUploadFixture(t, tc.dirs...).session.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, tool := range listed.Tools {
				if tool.Name != "jira_upload_attachment" {
					continue
				}
				if recommendsPath := strings.Contains(tool.Description, "prefira"); recommendsPath != (len(tc.dirs) > 0) {
					t.Errorf("tool description recommends path = %v: %q", recommendsPath, tool.Description)
				}
				properties := tool.InputSchema.(map[string]any)["properties"].(map[string]any)
				description := properties["path"].(map[string]any)["description"].(string)
				for _, want := range tc.want {
					if !strings.Contains(description, want) {
						t.Errorf("description %q does not contain %q", description, want)
					}
				}
				return
			}
			t.Fatal("jira_upload_attachment is not listed")
		})
	}
}
