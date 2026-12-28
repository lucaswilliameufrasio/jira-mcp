package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"jira-mcp/internal/jira"
)

const (
	UploadExtensionsEnv = "JIRA_MCP_UPLOAD_ALLOWED_EXTENSIONS"
	UploadExtraEnv      = "JIRA_MCP_UPLOAD_ADD_EXTENSIONS"
	UploadMaxEnv        = "JIRA_MCP_UPLOAD_MAX_MIB"
	defaultExtensions   = "png jpg jpeg gif webp heic svg mp4 mov webm m4v pdf docx xlsx pptx odt ods txt log md csv tsv json xml yaml yml har zip gz tar"
	mib                 = 1 << 20
)

type UploadConfig struct {
	extensions []string
	maxBytes   int
}

func defaultUploadConfig() UploadConfig {
	return UploadConfig{extensions: strings.Fields(defaultExtensions), maxBytes: 100 * mib}
}

func LoadUploadConfig() (UploadConfig, error) {
	return parseUploadConfig(os.LookupEnv)
}

func parseUploadConfig(lookup func(string) (string, bool)) (UploadConfig, error) {
	cfg := defaultUploadConfig()
	value, replace := lookup(UploadExtensionsEnv)
	extra, add := lookup(UploadExtraEnv)
	if replace && add {
		return UploadConfig{}, fmt.Errorf("defina apenas uma de %s e %s", UploadExtensionsEnv, UploadExtraEnv)
	}
	if replace || add {
		key := UploadExtensionsEnv
		if replace {
			cfg.extensions = nil
		} else {
			key, value = UploadExtraEnv, extra
		}
		for i, entry := range strings.Split(value, string(filepath.ListSeparator)) {
			ext := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(entry), "."))
			if jira.UploadContentType(ext) == "" {
				return UploadConfig{}, fmt.Errorf("%s: extensão vazia, inválida ou não permitida na posição %d (separador %q)", key, i+1, filepath.ListSeparator)
			}
			if !slices.Contains(cfg.extensions, ext) {
				cfg.extensions = append(cfg.extensions, ext)
			}
		}
	}
	if raw, ok := lookup(UploadMaxEnv); ok {
		size, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || size < 1 || size > 512 {
			return UploadConfig{}, fmt.Errorf("%s deve ser um inteiro entre 1 e 512 MiB", UploadMaxEnv)
		}
		cfg.maxBytes = size * mib
	}
	return cfg, nil
}

func (c UploadConfig) dataLimit() int {
	return min(c.maxBytes, maxInlineAttachmentBytes)
}

func (c UploadConfig) checkType(name string) error {
	ext := jira.UploadExtension(name)
	if !slices.Contains(c.extensions, ext) {
		return fmt.Errorf("tipo de arquivo não permitido; use: %s", strings.Join(c.extensions, ", "))
	}
	return nil
}
