package tools

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"jira-mcp/internal/jira"
	"jira-mcp/internal/mcp"
)

func registerPlanning(s *mcp.Server, client *jira.Client, cfg UploadConfig, uploadDirs []string) {
	key := map[string]any{"type": "string", "minLength": 1, "description": "Chave ou ID da issue."}
	s.RegisterTool(mcp.Tool{Name: "jira_upload_attachment", Description: cfg.uploadToolDescription(uploadDirs), InputSchema: mcp.InputSchema{Type: "object", Required: []string{"issue_key"}, Properties: map[string]any{
		"issue_key": key, "filename": map[string]any{"type": "string", "minLength": 1, "description": "Nome do anexo, sem caminho. Obrigatório com data; com path, o padrão é o nome do arquivo."},
		"path": map[string]any{"type": "string", "minLength": 1, "description": uploadPathDescription(uploadDirs)},
		"data": map[string]any{"type": "string", "maxLength": base64.StdEncoding.EncodedLen(cfg.dataLimit()), "description": "Conteúdo do arquivo em Base64."},
	}}}, textTool(client, func(client *jira.Client) func(json.RawMessage) (string, error) {
		return handleUpload(client, cfg, uploadDirs)
	}))
	s.RegisterTool(mcp.Tool{Name: "jira_move_issue", Description: "Move uma issue para sprint ou backlog e consulta o destino após a escrita.", InputSchema: mcp.InputSchema{Type: "object", Required: []string{"issue_key", "destination"}, Properties: map[string]any{
		"issue_key": key, "destination": map[string]any{"type": "string", "enum": []string{"sprint", "backlog"}}, "sprint_id": map[string]any{"type": "integer", "minimum": 1, "description": "Obrigatório apenas para destino sprint."},
	}}}, textTool(client, handleMove))
	s.RegisterTool(mcp.Tool{Name: "jira_get_issue_changelog", Description: "Lista mudanças de uma issue com autor e data. field filtra pelo nome ou ID na página.", InputSchema: mcp.InputSchema{Type: "object", Required: []string{"issue_key"}, Properties: map[string]any{
		"issue_key": key, "field": map[string]any{"type": "string"}, "start_at": offsetSchema(), "max_results": map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
	}}}, textTool(client, handleHistory))
}

func handleUpload(client *jira.Client, cfg UploadConfig, uploadDirs []string) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args struct {
			Key      string  `json:"issue_key"`
			Filename string  `json:"filename"`
			Data     *string `json:"data"`
			Path     *string `json:"path"`
		}
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if (args.Data == nil) == (args.Path == nil) {
			return "", fmt.Errorf("informe exatamente um: data (Base64) ou path (caminho do arquivo)")
		}
		var data []byte
		var originalName string
		if args.Path != nil {
			name, content, err := cfg.readUploadFile(*args.Path, uploadDirs)
			if err != nil {
				return "", err
			}
			data = content
			originalName = name
			if args.Filename == "" {
				args.Filename = name
			}
		}
		if strings.TrimSpace(args.Key) == "" || strings.TrimSpace(args.Filename) == "" || strings.ContainsAny(args.Filename, `/\`) || strings.IndexFunc(args.Filename, unicode.IsControl) >= 0 {
			return "", fmt.Errorf("informe issue_key e filename sem caminho ou caracteres de controle")
		}
		if err := cfg.checkType(args.Filename); err != nil {
			return "", err
		}
		if originalName != "" && jira.UploadContentType(jira.UploadExtension(originalName)) != jira.UploadContentType(jira.UploadExtension(args.Filename)) {
			return "", fmt.Errorf("filename não pode alterar o tipo do arquivo original")
		}
		if args.Data != nil {
			if len(*args.Data) > base64.StdEncoding.EncodedLen(cfg.dataLimit()) {
				return "", uploadTooLarge(cfg.dataLimit())
			}
			decoded, err := base64.StdEncoding.Strict().DecodeString(*args.Data)
			if err != nil {
				return "", fmt.Errorf("data não é Base64 válido")
			}
			if len(decoded) > cfg.dataLimit() {
				return "", uploadTooLarge(cfg.dataLimit())
			}
			data = decoded
		}
		attachment, err := client.UploadAttachment(args.Key, args.Filename, data)
		if err != nil {
			return "", friendlyError(err)
		}
		return fmt.Sprintf("ID: %s | Nome: %s | Tamanho: %d bytes", attachment.ID, attachment.Filename, attachment.Size), nil
	}
}

func handleMove(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args struct {
			Key         string `json:"issue_key"`
			Destination string `json:"destination"`
			SprintID    *int   `json:"sprint_id"`
		}
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if strings.TrimSpace(args.Key) == "" {
			return "", fmt.Errorf("informe issue_key")
		}
		switch args.Destination {
		case "sprint":
			if args.SprintID != nil && *args.SprintID > 0 {
				return client.MoveIssue(args.Key, *args.SprintID)
			}
		case "backlog":
			if args.SprintID == nil {
				return client.MoveIssue(args.Key, 0)
			}
		}
		return "", fmt.Errorf("use destination=sprint com sprint_id positivo ou destination=backlog sem sprint_id")
	}
}

func handleHistory(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args struct {
			Key   string `json:"issue_key"`
			Field string `json:"field"`
			Start int    `json:"start_at"`
			Limit int    `json:"max_results"`
		}
		args.Limit = 25
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if strings.TrimSpace(args.Key) == "" || args.Start < 0 || args.Limit < 1 || args.Limit > 100 {
			return "", fmt.Errorf("informe issue_key, start_at não negativo e max_results entre 1 e 100")
		}
		page, err := client.Changelog(args.Key, args.Field, args.Start, args.Limit)
		if err != nil {
			return "", friendlyError(err)
		}
		encoded, err := json.Marshal(page)
		return string(encoded), err
	}
}
