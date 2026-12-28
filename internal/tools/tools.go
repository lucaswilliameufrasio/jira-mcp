// Package tools wires Jira operations up as MCP tools: it declares each
// tool's JSON schema and turns raw JSON arguments into calls against the
// jira.Client, formatting the results as plain text for the model to read.
package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"jira-mcp/internal/jira"
	"jira-mcp/internal/mcp"
)

// maxInlineAttachmentBytes caps raw bytes before Base64 encoding.
const maxInlineAttachmentBytes = 15 * 1024 * 1024 // 15 MiB

type textFactory func(*jira.Client) func(json.RawMessage) (string, error)

func textTool(client *jira.Client, factory textFactory) mcp.ContextHandler {
	return func(ctx context.Context, args json.RawMessage) ([]mcp.ContentBlock, error) {
		return mcp.TextHandler(factory(client.WithContext(ctx)))(args)
	}
}
func contentTool(client *jira.Client, factory func(*jira.Client) mcp.ToolHandler) mcp.ContextHandler {
	return func(ctx context.Context, args json.RawMessage) ([]mcp.ContentBlock, error) {
		return factory(client.WithContext(ctx))(args)
	}
}

// Register attaches every Jira tool to the given MCP server. uploadDirs are the
// local directories jira_upload_attachment may read; multi-user servers must
// not pass any, because the files belong to the host, not to the caller.
func Register(s *mcp.Server, client *jira.Client, uploadDirs ...string) {
	RegisterWithUploads(s, client, defaultUploadConfig(), uploadDirs...)
}

func RegisterWithUploads(s *mcp.Server, client *jira.Client, cfg UploadConfig, uploadDirs ...string) {
	s.RegisterTool(mcp.Tool{
		Name:        "jira_search",
		Description: "Busca issues no Jira usando uma consulta JQL. Retorna chave, tipo, status, responsável e resumo de cada issue encontrada.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"jql": map[string]interface{}{
					"type":        "string",
					"description": "Consulta JQL, ex: 'project = ABC AND status = \"In Progress\" ORDER BY updated DESC'",
				},
				"max_results": map[string]interface{}{
					"type":        "integer",
					"description": "Número máximo de issues a retornar (padrão 25, máximo 100).",
				},
				"fields": map[string]interface{}{
					"type":        "array",
					"items":       map[string]interface{}{"type": "string"},
					"description": "Campos específicos a retornar, ex: [\"summary\",\"status\",\"assignee\"]. Se omitido, usa um conjunto padrão útil.",
				},
				"start_at": offsetSchema(),
				"page_token": map[string]interface{}{
					"type":        "string",
					"description": "Token de paginação retornado por uma chamada anterior (apenas Jira Cloud), para buscar a próxima página.",
				},
			},
			Required: []string{"jql"},
		},
	}, contentTool(client, handleSearch))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_get_issue",
		Description: "Busca os detalhes completos de uma issue específica pelo seu identificador (ex: 'PROJ-123').",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"issue_key": map[string]interface{}{
					"type":        "string",
					"description": "Chave ou ID da issue, ex: 'PROJ-123'.",
				},
				"fields": map[string]interface{}{
					"type":        "array",
					"items":       map[string]interface{}{"type": "string"},
					"description": "Campos específicos a retornar. Se omitido, retorna todos os campos, incluindo customfield_*.",
				},
			},
			Required: []string{"issue_key"},
		},
	}, textTool(client, handleGetIssue))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_get_field_metadata",
		Description: "Busca metadata dos campos editáveis de uma issue, incluindo nome, tipo, obrigatoriedade, operações e valores permitidos dos customfield_*.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"issue_key":   map[string]interface{}{"type": "string", "description": "Chave ou ID da issue."},
				"custom_only": map[string]interface{}{"type": "boolean", "description": "Se true (padrão), retorna apenas campos customfield_*. Use false para incluir campos padrão."},
			},
			Required: []string{"issue_key"},
		},
	}, textTool(client, handleGetFieldMetadata))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_set_issue_epic",
		Description: "Associa uma issue a um Epic usando parent ou o campo Epic Link legado detectado pela metadata Jira.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"issue_key": map[string]interface{}{"type": "string", "description": "Issue que será associada ao Epic."},
				"epic_key":  map[string]interface{}{"type": "string", "description": "Chave da issue cujo tipo deve ser Epic."},
			},
			Required: []string{"issue_key", "epic_key"},
		},
	}, textTool(client, handleSetIssueEpic))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_get_issue_hierarchy",
		Description: "Retorna o parent e o Epic atual de uma issue, incluindo o mecanismo usado pela instância Jira.",
		InputSchema: mcp.InputSchema{
			Type:       "object",
			Properties: map[string]interface{}{"issue_key": map[string]interface{}{"type": "string", "description": "Chave ou ID da issue."}},
			Required:   []string{"issue_key"},
		},
	}, textTool(client, handleGetIssueHierarchy))

	s.RegisterTool(mcp.Tool{
		Name: "jira_link_issue_parent", Description: "Vincula uma issue a um pai, incluindo épico ou iniciativa, sujeito às regras do Jira.",
		InputSchema: mcp.InputSchema{Type: "object", Properties: map[string]interface{}{
			"issue_key":  map[string]interface{}{"type": "string", "description": "Issue filha."},
			"parent_key": map[string]interface{}{"type": "string", "description": "Issue pai."},
		}, Required: []string{"issue_key", "parent_key"}},
	}, textTool(client, handleLinkIssueParent))
	s.RegisterTool(mcp.Tool{
		Name: "jira_unlink_issue_parent", Description: "Desvincula a issue de seu pai sem excluí-la.",
		InputSchema: mcp.InputSchema{Type: "object", Properties: map[string]interface{}{"issue_key": map[string]interface{}{"type": "string"}}, Required: []string{"issue_key"}},
	}, textTool(client, handleUnlinkIssueParent))
	s.RegisterTool(mcp.Tool{
		Name: "jira_delete_issue", Description: "Exclui definitivamente uma issue do Jira. Use somente quando a exclusão for explicitamente solicitada; não exclui subtarefas automaticamente.",
		InputSchema: mcp.InputSchema{Type: "object", Properties: map[string]interface{}{"issue_key": map[string]interface{}{"type": "string"}, "confirm": map[string]interface{}{"type": "boolean", "description": "Deve ser true após solicitação explícita de exclusão."}}, Required: []string{"issue_key", "confirm"}},
	}, textTool(client, handleDeleteIssue))
	s.RegisterTool(mcp.Tool{
		Name: "jira_list_issue_children", Description: "Lista issues filhas diretas de um épico, iniciativa ou outra issue pai usando JQL; a disponibilidade depende do Jira.",
		InputSchema: mcp.InputSchema{Type: "object", Properties: map[string]interface{}{
			"parent_key":  map[string]interface{}{"type": "string"},
			"max_results": map[string]interface{}{"type": "integer"},
			"start_at":    offsetSchema(),
			"page_token":  map[string]interface{}{"type": "string", "description": "Token de página para Jira Cloud."},
		}, Required: []string{"parent_key"}},
	}, textTool(client, handleListIssueChildren))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_create_issue",
		Description: "Cria uma nova issue no Jira.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"project_key": map[string]interface{}{
					"type":        "string",
					"description": "Chave do projeto, ex: 'PROJ'.",
				},
				"issue_type": map[string]interface{}{
					"type":        "string",
					"description": "Tipo da issue, ex: 'Task', 'Bug', 'Story'.",
				},
				"summary": map[string]interface{}{
					"type":        "string",
					"description": "Título/resumo da issue.",
				},
				"description": map[string]interface{}{
					"type":        "string",
					"description": "Descrição em texto simples (parágrafos separados por linha em branco).",
				},
				"extra_fields": map[string]interface{}{
					"type":        "object",
					"description": "Campos adicionais do Jira por nome de API, ex: {\"priority\":{\"name\":\"High\"},\"labels\":[\"backend\"]}.",
				},
			},
			Required: []string{"project_key", "issue_type", "summary"},
		},
	}, textTool(client, handleCreateIssue))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_update_issue",
		Description: "Atualiza campos de uma issue existente (atualização parcial).",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"issue_key": map[string]interface{}{
					"type":        "string",
					"description": "Chave ou ID da issue a atualizar.",
				},
				"fields": map[string]interface{}{
					"type":        "object",
					"description": "Mapa de campos a atualizar por nome de API do Jira, incluindo customfield_*, ex: {\"summary\":\"Novo título\",\"priority\":{\"name\":\"High\"}}.",
				},
				"custom_fields": map[string]interface{}{
					"type":        "object",
					"description": "Mapa explícito de campos customizados, por exemplo {\"customfield_10001\":\"valor\"}. As chaves devem ser os nomes API customfield_*.",
				},
			},
			Required: []string{"issue_key"},
		},
	}, textTool(client, handleUpdateIssue))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_add_comment",
		Description: "Adiciona comentário de texto ou documento ADF no Jira Cloud, incluindo menções.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"issue_key": map[string]interface{}{"type": "string", "description": "Chave ou ID da issue."},
				"comment":   map[string]interface{}{"anyOf": []interface{}{map[string]interface{}{"type": "string"}, map[string]interface{}{"type": "object"}}, "description": "Texto ou documento ADF (Cloud)."},
			},
			Required: []string{"issue_key", "comment"},
		},
	}, textTool(client, handleAddComment))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_get_comment",
		Description: "Busca um comentário pelo ID dentro de uma issue.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"issue_key":  map[string]interface{}{"type": "string", "description": "Chave ou ID da issue."},
				"comment_id": map[string]interface{}{"type": "string", "description": "ID do comentário."},
			},
			Required: []string{"issue_key", "comment_id"},
		},
	}, textTool(client, handleGetComment))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_list_comments",
		Description: "Lista os comentários de uma issue, com paginação opcional.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"issue_key":   map[string]interface{}{"type": "string", "description": "Chave ou ID da issue."},
				"max_results": map[string]interface{}{"type": "integer", "description": "Quantidade máxima de comentários (padrão 50)."},
				"start_at":    map[string]interface{}{"type": "integer", "description": "Índice inicial da página (padrão 0)."},
				"order_by":    map[string]interface{}{"type": "string", "description": "Ordenação aceita pelo Jira, por exemplo created ou -created."},
			},
			Required: []string{"issue_key"},
		},
	}, textTool(client, handleListComments))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_update_comment",
		Description: "Atualiza comentário com texto ou documento ADF no Jira Cloud.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"issue_key":  map[string]interface{}{"type": "string", "description": "Chave ou ID da issue."},
				"comment_id": map[string]interface{}{"type": "string", "description": "ID do comentário."},
				"comment":    map[string]interface{}{"anyOf": []interface{}{map[string]interface{}{"type": "string"}, map[string]interface{}{"type": "object"}}, "description": "Texto ou documento ADF (Cloud)."},
			},
			Required: []string{"issue_key", "comment_id", "comment"},
		},
	}, textTool(client, handleUpdateComment))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_list_transitions",
		Description: "Lista as transições de workflow disponíveis para uma issue no momento (nome, status de destino e ID necessário para executá-la).",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"issue_key": map[string]interface{}{"type": "string", "description": "Chave ou ID da issue."},
			},
			Required: []string{"issue_key"},
		},
	}, textTool(client, handleListTransitions))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_transition_issue",
		Description: "Move uma issue pelo workflow (ex: 'To Do' -> 'In Progress' -> 'Done'). Use jira_list_transitions primeiro para descobrir o ID ou o nome exato da transição.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"issue_key": map[string]interface{}{"type": "string", "description": "Chave ou ID da issue."},
				"transition_id": map[string]interface{}{
					"type":        "string",
					"description": "ID da transição (obtido via jira_list_transitions). Use isto ou transition_name.",
				},
				"transition_name": map[string]interface{}{
					"type":        "string",
					"description": "Nome da transição ou do status de destino (ex: 'Done'). Usado se transition_id não for informado.",
				},
				"comment": map[string]interface{}{
					"type":        "string",
					"description": "Comentário opcional a adicionar junto com a transição.",
				},
			},
			Required: []string{"issue_key"},
		},
	}, textTool(client, handleTransitionIssue))

	// --- Issue links ---

	s.RegisterTool(mcp.Tool{
		Name:        "jira_list_issue_link_types",
		Description: "Lista os tipos formais de links disponíveis no Jira, incluindo as descrições inward e outward (por exemplo, Relates/relates to e Blocks/blocks/blocked by).",
		InputSchema: mcp.InputSchema{Type: "object", Properties: map[string]interface{}{}},
	}, textTool(client, handleListIssueLinkTypes))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_list_issue_links",
		Description: "Lê os links de uma issue, mostrando ID, tipo, direção e issue relacionada.",
		InputSchema: mcp.InputSchema{
			Type:       "object",
			Properties: map[string]interface{}{"issue_key": map[string]interface{}{"type": "string", "description": "Chave ou ID da issue."}},
			Required:   []string{"issue_key"},
		},
	}, textTool(client, handleListIssueLinks))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_create_issue_link",
		Description: "Cria um link formal entre duas issues. Use jira_list_issue_link_types para consultar os nomes e as direções suportadas.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"link_type":     map[string]interface{}{"type": "string", "description": "Nome formal do tipo, ex: Relates ou Blocks. Também aceita aliases como 'relates to', 'blocks' e 'blocked by'."},
				"inward_issue":  map[string]interface{}{"type": "string", "description": "Issue no lado inward da relação."},
				"outward_issue": map[string]interface{}{"type": "string", "description": "Issue no lado outward da relação."},
				"comment":       map[string]interface{}{"type": "string", "description": "Comentário opcional adicionado à issue outward."},
			},
			Required: []string{"link_type", "inward_issue", "outward_issue"},
		},
	}, textTool(client, handleCreateIssueLink))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_update_issue_link",
		Description: "Atualiza um link formal. Como o Jira não oferece PUT para tipo/direção, a operação recria o link e o novo link recebe outro ID.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"link_id":       map[string]interface{}{"type": "string", "description": "ID do link retornado por jira_list_issue_links."},
				"link_type":     map[string]interface{}{"type": "string", "description": "Novo tipo formal ou alias."},
				"inward_issue":  map[string]interface{}{"type": "string", "description": "Nova issue inward, opcional."},
				"outward_issue": map[string]interface{}{"type": "string", "description": "Nova issue outward, opcional."},
				"comment":       map[string]interface{}{"type": "string", "description": "Novo comentário opcional."},
			},
			Required: []string{"link_id"},
		},
	}, textTool(client, handleUpdateIssueLink))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_delete_issue_link",
		Description: "Remove um link entre issues pelo ID retornado por jira_list_issue_links.",
		InputSchema: mcp.InputSchema{
			Type:       "object",
			Properties: map[string]interface{}{"link_id": map[string]interface{}{"type": "string", "description": "ID do link."}},
			Required:   []string{"link_id"},
		},
	}, textTool(client, handleDeleteIssueLink))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_list_projects",
		Description: "Lista os projetos do Jira visíveis para o usuário autenticado.",
		InputSchema: mcp.InputSchema{
			Type:       "object",
			Properties: map[string]interface{}{},
		},
	}, textTool(client, handleListProjects))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_assign_issue",
		Description: "Atribui, troca ou remove o responsável de uma issue. Aceita nome, e-mail, accountId/username, 'me' (você) ou 'unassign' — o nome é resolvido entre os usuários atribuíveis à issue.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"issue_key": map[string]interface{}{"type": "string", "description": "Chave ou ID da issue."},
				"assignee": map[string]interface{}{
					"type":        "string",
					"description": "Quem será o responsável: nome de exibição, e-mail, accountId (Cloud) ou username (Server/DC). Use 'me' para o usuário autenticado e 'unassign' para remover o responsável.",
				},
			},
			Required: []string{"issue_key", "assignee"},
		},
	}, textTool(client, handleAssignIssue))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_search_users",
		Description: "Busca usuários do Jira por nome ou e-mail e retorna o accountId (Cloud) ou username (Server/DC). Com issue_key, lista apenas quem pode ser responsável por aquela issue.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"query":       map[string]interface{}{"type": "string", "description": "Trecho do nome ou e-mail. Pode ser omitido quando issue_key é informado, para listar todos os atribuíveis."},
				"issue_key":   map[string]interface{}{"type": "string", "description": "Chave da issue; restringe a busca aos usuários que podem ser responsáveis por ela."},
				"max_results": map[string]interface{}{"type": "integer", "description": "Máximo de usuários (padrão 20, máximo 100)."},
			},
		},
	}, textTool(client, handleSearchUsers))

	// --- Agile: boards & sprints ---

	s.RegisterTool(mcp.Tool{
		Name:        "jira_list_boards",
		Description: "Lista os boards (Scrum/Kanban) do Jira Software visíveis para o usuário, opcionalmente filtrados por projeto.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"project_key": map[string]interface{}{
					"type":        "string",
					"description": "Filtra por chave do projeto, ex: 'PROJ'. Se omitido, lista todos os boards visíveis.",
				},
				"max_results": map[string]interface{}{
					"type":        "integer",
					"description": "Número máximo de boards a retornar após paginação (padrão 50).",
				},
			},
		},
	}, textTool(client, handleListBoards))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_get_board",
		Description: "Retorna detalhes de um board específico (nome, tipo Scrum/Kanban, projeto associado) pelo seu ID.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"board_id": map[string]interface{}{"type": "integer", "description": "ID numérico do board."},
			},
			Required: []string{"board_id"},
		},
	}, textTool(client, handleGetBoard))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_get_issue_rank",
		Description: "Verifica a posição de uma issue na ordem de um board, incluindo o card anterior e o próximo.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"board_id":  map[string]interface{}{"type": "integer", "description": "ID numérico do board."},
				"issue_key": map[string]interface{}{"type": "string", "description": "Chave ou ID da issue."},
			},
			Required: []string{"board_id", "issue_key"},
		},
	}, textTool(client, handleGetIssueRank))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_update_issue_rank",
		Description: "Move uma issue na ordem do Jira antes ou depois de outra issue.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"issue_key":    map[string]interface{}{"type": "string", "description": "Chave ou ID da issue a mover."},
				"before_issue": map[string]interface{}{"type": "string", "description": "Coloca a issue antes desta issue."},
				"after_issue":  map[string]interface{}{"type": "string", "description": "Coloca a issue depois desta issue."},
			},
			Required: []string{"issue_key"},
		},
	}, textTool(client, handleUpdateIssueRank))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_list_sprints",
		Description: "Lista as sprints de um board Scrum (com estado, datas e meta), opcionalmente filtradas por estado.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"board_id": map[string]interface{}{"type": "integer", "description": "ID numérico do board."},
				"state": map[string]interface{}{
					"type":        "string",
					"description": "Filtra por estado: 'active', 'closed', 'future', ou combinações separadas por vírgula.",
				},
			},
			Required: []string{"board_id"},
		},
	}, textTool(client, handleListSprints))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_board_issues",
		Description: "Lista as issues de um board (backlog + sprint ativa em Scrum, ou colunas em Kanban), opcionalmente filtradas por JQL adicional.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"board_id":    map[string]interface{}{"type": "integer", "description": "ID numérico do board."},
				"jql":         map[string]interface{}{"type": "string", "description": "Filtro JQL adicional, opcional."},
				"start_at":    offsetSchema(),
				"max_results": map[string]interface{}{"type": "integer", "description": "Número máximo de issues (padrão 50)."},
			},
			Required: []string{"board_id"},
		},
	}, textTool(client, handleBoardIssues))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_sprint_issues",
		Description: "Lista as issues de uma sprint específica pelo seu ID.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"sprint_id":   map[string]interface{}{"type": "integer", "description": "ID numérico da sprint."},
				"jql":         map[string]interface{}{"type": "string", "description": "Filtro JQL adicional, opcional."},
				"start_at":    offsetSchema(),
				"max_results": map[string]interface{}{"type": "integer", "description": "Número máximo de issues (padrão 50)."},
			},
			Required: []string{"sprint_id"},
		},
	}, textTool(client, handleSprintIssues))

	// --- Attachments (imagens, vídeos e outros arquivos) ---

	s.RegisterTool(mcp.Tool{
		Name:        "jira_list_attachments",
		Description: "Lista os anexos (imagens, vídeos, documentos etc.) de uma issue, com nome, tamanho, tipo e um identificador para baixar cada um.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"issue_key": map[string]interface{}{"type": "string", "description": "Chave ou ID da issue."},
			},
			Required: []string{"issue_key"},
		},
	}, textTool(client, handleListAttachments))

	s.RegisterTool(mcp.Tool{
		Name:        "jira_get_attachment",
		Description: "Mostra uma prévia inline de imagens anexadas a uma issue. Para baixar o arquivo original de qualquer tipo, use jira_download_attachment.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"issue_key": map[string]interface{}{"type": "string", "description": "Chave ou ID da issue."},
				"filename": map[string]interface{}{
					"type":        "string",
					"description": "Nome do arquivo a baixar, exatamente como aparece em jira_list_attachments. Use isto ou attachment_id.",
				},
				"attachment_id": map[string]interface{}{
					"type":        "string",
					"description": "ID do anexo (retornado por jira_list_attachments). Usado se filename não for informado.",
				},
			},
			Required: []string{"issue_key"},
		},
	}, contentTool(client, handleGetAttachment))

	s.RegisterTool(mcp.Tool{
		Name: "jira_download_attachment",
		Description: "Baixa o arquivo original de um anexo do Jira (PDF, ZIP, vídeo, imagem etc.) até 15 MiB. " +
			"Retorna os bytes em um recurso MCP embutido (resource.blob em Base64). Informe issue_key e exatamente um entre attachment_id e filename.",
		InputSchema: mcp.InputSchema{
			Type: "object",
			Properties: map[string]interface{}{
				"issue_key":     map[string]interface{}{"type": "string", "description": "Chave ou ID da issue."},
				"attachment_id": map[string]interface{}{"type": "string", "description": "ID retornado por jira_list_attachments."},
				"filename":      map[string]interface{}{"type": "string", "description": "Nome exato; se houver nomes repetidos, use o ID."},
			},
			Required: []string{"issue_key"},
		},
	}, contentTool(client, handleDownloadAttachment))
	registerPlanning(s, client, cfg, uploadDirs)
}

func AvailableToolNames() []string {
	return []string{
		"jira_search", "jira_get_issue", "jira_get_field_metadata", "jira_set_issue_epic", "jira_get_issue_hierarchy", "jira_link_issue_parent", "jira_unlink_issue_parent", "jira_list_issue_children", "jira_delete_issue", "jira_create_issue", "jira_update_issue",
		"jira_add_comment", "jira_get_comment", "jira_list_comments", "jira_update_comment", "jira_list_transitions", "jira_transition_issue",
		"jira_list_issue_link_types", "jira_list_issue_links", "jira_create_issue_link",
		"jira_update_issue_link", "jira_delete_issue_link",
		"jira_list_projects", "jira_assign_issue", "jira_search_users", "jira_list_boards", "jira_get_board", "jira_get_issue_rank", "jira_update_issue_rank",
		"jira_list_sprints", "jira_board_issues", "jira_sprint_issues",
		"jira_list_attachments", "jira_get_attachment", "jira_download_attachment", "jira_upload_attachment", "jira_move_issue", "jira_get_issue_changelog",
	}
}

// --- argument structs ---

type searchArgs struct {
	JQL        string   `json:"jql"`
	MaxResults int      `json:"max_results"`
	Fields     []string `json:"fields"`
	StartAt    int      `json:"start_at"`
	PageToken  string   `json:"page_token"`
}

type getIssueArgs struct {
	IssueKey string   `json:"issue_key"`
	Fields   []string `json:"fields"`
}

type getFieldMetadataArgs struct {
	IssueKey   string `json:"issue_key"`
	CustomOnly *bool  `json:"custom_only"`
}

type issueEpicArgs struct {
	IssueKey string `json:"issue_key"`
	EpicKey  string `json:"epic_key"`
}

type createIssueArgs struct {
	ProjectKey  string                 `json:"project_key"`
	IssueType   string                 `json:"issue_type"`
	Summary     string                 `json:"summary"`
	Description string                 `json:"description"`
	ExtraFields map[string]interface{} `json:"extra_fields"`
}

type updateIssueArgs struct {
	IssueKey     string                 `json:"issue_key"`
	Fields       map[string]interface{} `json:"fields"`
	CustomFields map[string]interface{} `json:"custom_fields"`
}

type addCommentArgs struct {
	IssueKey string      `json:"issue_key"`
	Comment  interface{} `json:"comment"`
}

type commentArgs struct {
	IssueKey  string      `json:"issue_key"`
	CommentID string      `json:"comment_id"`
	Comment   interface{} `json:"comment"`
}

type listCommentsArgs struct {
	IssueKey   string `json:"issue_key"`
	MaxResults int    `json:"max_results"`
	StartAt    int    `json:"start_at"`
	OrderBy    string `json:"order_by"`
}

type listTransitionsArgs struct {
	IssueKey string `json:"issue_key"`
}

type transitionIssueArgs struct {
	IssueKey       string `json:"issue_key"`
	TransitionID   string `json:"transition_id"`
	TransitionName string `json:"transition_name"`
	Comment        string `json:"comment"`
}

type listIssueLinksArgs struct {
	IssueKey string `json:"issue_key"`
}

type issueLinkArgs struct {
	LinkID       string `json:"link_id"`
	LinkType     string `json:"link_type"`
	InwardIssue  string `json:"inward_issue"`
	OutwardIssue string `json:"outward_issue"`
	Comment      string `json:"comment"`
}

type assignIssueArgs struct {
	IssueKey string `json:"issue_key"`
	Assignee string `json:"assignee"`
}

type searchUsersArgs struct {
	Query      string `json:"query"`
	IssueKey   string `json:"issue_key"`
	MaxResults int    `json:"max_results"`
}

type issueRankArgs struct {
	BoardID     int    `json:"board_id"`
	IssueKey    string `json:"issue_key"`
	BeforeIssue string `json:"before_issue"`
	AfterIssue  string `json:"after_issue"`
}

var defaultIssueFields = []string{"summary", "status", "issuetype", "assignee", "reporter", "priority", "updated"}

// --- handlers ---

func handleListIssueChildren(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args struct {
			ParentKey  string `json:"parent_key"`
			MaxResults int    `json:"max_results"`
			StartAt    int    `json:"start_at"`
			PageToken  string `json:"page_token"`
		}
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if strings.TrimSpace(args.ParentKey) == "" {
			return "", fmt.Errorf("o parâmetro 'parent_key' é obrigatório")
		}
		result, err := client.SearchIssues("parent = "+strconv.Quote(args.ParentKey), args.MaxResults, []string{"*all"}, args.PageToken, args.StartAt)
		if err != nil {
			return "", friendlyError(err)
		}
		return formatSearchResult(result), nil
	}
}

func handleLinkIssueParent(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args struct {
			IssueKey  string `json:"issue_key"`
			ParentKey string `json:"parent_key"`
		}
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if err := client.SetIssueParent(args.IssueKey, args.ParentKey); err != nil {
			return "", friendlyError(err)
		}
		return fmt.Sprintf("Issue %s vinculada a %s.", args.IssueKey, args.ParentKey), nil
	}
}

func handleUnlinkIssueParent(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args getIssueArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if err := client.UnlinkIssueParent(args.IssueKey); err != nil {
			return "", friendlyError(err)
		}
		return fmt.Sprintf("Issue %s desvinculada do pai.", args.IssueKey), nil
	}
}

func handleDeleteIssue(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args struct {
			IssueKey string `json:"issue_key"`
			Confirm  bool   `json:"confirm"`
		}
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if !args.Confirm {
			return "", fmt.Errorf("exclusão definitiva exige confirm=true")
		}
		if err := client.DeleteIssue(args.IssueKey); err != nil {
			return "", friendlyError(err)
		}
		return fmt.Sprintf("Issue %s excluída definitivamente.", args.IssueKey), nil
	}
}

func handleSearch(client *jira.Client) mcp.ToolHandler {
	return func(raw json.RawMessage) ([]mcp.ContentBlock, error) {
		var args searchArgs
		if err := unmarshal(raw, &args); err != nil {
			return nil, err
		}
		if strings.TrimSpace(args.JQL) == "" {
			return nil, fmt.Errorf("o parâmetro 'jql' é obrigatório")
		}
		fields := args.Fields
		if len(fields) == 0 {
			fields = defaultIssueFields
		}
		result, err := client.SearchIssues(args.JQL, args.MaxResults, fields, args.PageToken, args.StartAt)
		if err != nil {
			return nil, friendlyError(err)
		}
		page := struct {
			*jira.SearchResult
			NextStartAt *int `json:"next_start_at,omitempty"`
		}{SearchResult: result}
		next := result.StartAt + len(result.Issues)
		if len(result.Issues) > 0 && next < result.Total {
			page.NextStartAt = &next
		}
		return []mcp.ContentBlock{{Type: "text", Text: formatSearchResult(result, args.Fields...), Structured: page}}, nil
	}
}

func handleGetIssue(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args getIssueArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if strings.TrimSpace(args.IssueKey) == "" {
			return "", fmt.Errorf("o parâmetro 'issue_key' é obrigatório")
		}
		fields := args.Fields
		if len(fields) == 0 {
			fields = []string{"*all"}
		}
		issue, err := client.GetIssue(args.IssueKey, fields, nil)
		if err != nil {
			return "", friendlyError(err)
		}
		return formatIssue(issue), nil
	}
}

func handleGetFieldMetadata(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args getFieldMetadataArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if strings.TrimSpace(args.IssueKey) == "" {
			return "", fmt.Errorf("o parâmetro 'issue_key' é obrigatório")
		}
		metadata, err := client.GetFieldMetadata(args.IssueKey)
		if err != nil {
			return "", friendlyError(err)
		}
		customOnly := args.CustomOnly == nil || *args.CustomOnly
		return formatFieldMetadata(args.IssueKey, metadata, customOnly), nil
	}
}

func handleSetIssueEpic(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args issueEpicArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if strings.TrimSpace(args.IssueKey) == "" || strings.TrimSpace(args.EpicKey) == "" {
			return "", fmt.Errorf("'issue_key' e 'epic_key' são obrigatórios")
		}
		if err := client.SetIssueEpic(args.IssueKey, args.EpicKey); err != nil {
			return "", friendlyError(err)
		}
		return fmt.Sprintf("Issue %s associada ao Epic %s.", args.IssueKey, args.EpicKey), nil
	}
}

func handleGetIssueHierarchy(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args listIssueLinksArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if strings.TrimSpace(args.IssueKey) == "" {
			return "", fmt.Errorf("o parâmetro 'issue_key' é obrigatório")
		}
		hierarchy, err := client.GetIssueHierarchy(args.IssueKey)
		if err != nil {
			return "", friendlyError(err)
		}
		parent := hierarchy.ParentKey
		if parent == "" {
			parent = "(nenhum)"
		}
		epic := hierarchy.EpicKey
		if epic == "" {
			epic = "(nenhum)"
		}
		mechanism := hierarchy.EpicField
		if mechanism == "" {
			mechanism = "parent"
		}
		return fmt.Sprintf("Hierarquia de %s:\n- parent: %s\n- epic: %s\n- mecanismo: %s", args.IssueKey, parent, epic, mechanism), nil
	}
}

func handleCreateIssue(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args createIssueArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if args.ProjectKey == "" || args.IssueType == "" || args.Summary == "" {
			return "", fmt.Errorf("'project_key', 'issue_type' e 'summary' são obrigatórios")
		}
		var projectID, issueTypeID string
		var metadata map[string]jira.FieldMetadata
		if client.Deployment() != jira.DeploymentServer {
			resolution, err := client.ResolveCreateMetadata(args.ProjectKey, args.IssueType)
			if err != nil {
				return "", friendlyError(err)
			}
			projectID = resolution.ProjectID
			issueTypeID = resolution.IssueTypeID
			metadata = resolution.Fields
		}
		createFields := make(map[string]interface{}, len(args.ExtraFields)+3)
		createFields["project"] = map[string]string{"key": args.ProjectKey}
		createFields["summary"] = args.Summary
		createFields["issuetype"] = map[string]string{"name": args.IssueType}
		if projectID != "" {
			createFields["project"] = map[string]string{"id": projectID}
		}
		if issueTypeID != "" {
			createFields["issuetype"] = map[string]string{"id": issueTypeID}
		}
		for key, value := range args.ExtraFields {
			createFields[key] = value
		}
		if metadata == nil {
			var err error
			metadata, err = client.GetCreateMetadata(args.ProjectKey, args.IssueType)
			if err != nil {
				return "", friendlyError(fmt.Errorf("get create metadata: %w", err))
			}
		}
		if err := client.ValidateCreateFieldsAgainstMetadata(args.ProjectKey, args.IssueType, metadata, createFields); err != nil {
			return "", friendlyError(err)
		}
		issue, err := client.CreateIssue(jira.CreateIssueInput{
			ProjectKey:  args.ProjectKey,
			ProjectID:   projectID,
			IssueType:   args.IssueType,
			IssueTypeID: issueTypeID,
			Summary:     args.Summary,
			Description: args.Description,
			ExtraFields: args.ExtraFields,
		})
		if err != nil {
			return "", friendlyError(err)
		}
		return fmt.Sprintf("Issue criada com sucesso: %s (%s)", issue.Key, client.BrowseURL(issue.Key)), nil
	}
}

func handleUpdateIssue(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args updateIssueArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if args.IssueKey == "" || (len(args.Fields) == 0 && len(args.CustomFields) == 0) {
			return "", fmt.Errorf("'issue_key' e 'fields' ou 'custom_fields' são obrigatórios")
		}
		fields := make(map[string]interface{}, len(args.Fields)+len(args.CustomFields))
		for key, value := range args.Fields {
			fields[key] = value
		}
		for key, value := range args.CustomFields {
			if !strings.HasPrefix(key, "customfield_") {
				return "", fmt.Errorf("custom field inválido %q; use o nome API customfield_*", key)
			}
			fields[key] = value
		}
		if err := client.ValidateIssueFields(args.IssueKey, fields); err != nil {
			return "", friendlyError(err)
		}
		if err := client.UpdateIssue(args.IssueKey, fields); err != nil {
			return "", friendlyError(err)
		}
		return fmt.Sprintf("Issue %s atualizada com sucesso.", args.IssueKey), nil
	}
}

func handleAddComment(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args addCommentArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if strings.TrimSpace(args.IssueKey) == "" || args.Comment == nil {
			return "", fmt.Errorf("'issue_key' e 'comment' são obrigatórios")
		}
		if err := client.AddComment(args.IssueKey, args.Comment); err != nil {
			return "", friendlyError(err)
		}
		return fmt.Sprintf("Comentário adicionado à issue %s.", args.IssueKey), nil
	}
}

func handleGetComment(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args commentArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if strings.TrimSpace(args.IssueKey) == "" || strings.TrimSpace(args.CommentID) == "" {
			return "", fmt.Errorf("'issue_key' e 'comment_id' são obrigatórios")
		}
		comment, err := client.GetComment(args.IssueKey, args.CommentID)
		if err != nil {
			return "", friendlyError(err)
		}
		return formatComment(comment), nil
	}
}

func handleListComments(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args listCommentsArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if strings.TrimSpace(args.IssueKey) == "" {
			return "", fmt.Errorf("o parâmetro 'issue_key' é obrigatório")
		}
		page, err := client.ListComments(args.IssueKey, args.MaxResults, args.StartAt, args.OrderBy)
		if err != nil {
			return "", friendlyError(err)
		}
		if len(page.Comments) == 0 {
			return fmt.Sprintf("Nenhum comentário encontrado na issue %s.", args.IssueKey), nil
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Comentários de %s (%d-%d de %d):\n", args.IssueKey, page.StartAt+1, page.StartAt+len(page.Comments), page.Total)
		for _, comment := range page.Comments {
			sb.WriteString(formatComment(&comment))
			sb.WriteString("\n")
		}
		if page.StartAt+len(page.Comments) < page.Total {
			fmt.Fprintf(&sb, "Use start_at=%d para a próxima página.\n", page.StartAt+len(page.Comments))
		}
		return strings.TrimSpace(sb.String()), nil
	}
}

func handleUpdateComment(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args commentArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if strings.TrimSpace(args.IssueKey) == "" || strings.TrimSpace(args.CommentID) == "" || args.Comment == nil {
			return "", fmt.Errorf("'issue_key', 'comment_id' e 'comment' são obrigatórios")
		}
		comment, err := client.UpdateComment(args.IssueKey, args.CommentID, args.Comment)
		if err != nil {
			return "", friendlyError(err)
		}
		return fmt.Sprintf("Comentário %s atualizado na issue %s.\n%s", comment.ID, args.IssueKey, formatComment(comment)), nil
	}
}

func handleListTransitions(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args listTransitionsArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if args.IssueKey == "" {
			return "", fmt.Errorf("o parâmetro 'issue_key' é obrigatório")
		}
		transitions, err := client.ListTransitions(args.IssueKey)
		if err != nil {
			return "", friendlyError(err)
		}
		if len(transitions) == 0 {
			return fmt.Sprintf("Nenhuma transição disponível para %s.", args.IssueKey), nil
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Transições disponíveis para %s:\n", args.IssueKey)
		for _, t := range transitions {
			fmt.Fprintf(&sb, "- id=%s  nome=%q  ->  status=%q\n", t.ID, t.Name, t.To.Name)
		}
		return sb.String(), nil
	}
}

func handleTransitionIssue(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args transitionIssueArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if args.IssueKey == "" {
			return "", fmt.Errorf("o parâmetro 'issue_key' é obrigatório")
		}
		if args.TransitionID == "" && args.TransitionName == "" {
			return "", fmt.Errorf("informe 'transition_id' ou 'transition_name'")
		}

		transitionID := args.TransitionID
		if transitionID == "" {
			transitions, err := client.ListTransitions(args.IssueKey)
			if err != nil {
				return "", friendlyError(err)
			}
			match := findTransitionByName(transitions, args.TransitionName)
			if match == nil {
				return "", fmt.Errorf(
					"nenhuma transição chamada %q encontrada para %s; use jira_list_transitions para ver as opções válidas",
					args.TransitionName, args.IssueKey,
				)
			}
			transitionID = match.ID
		}

		if err := client.TransitionIssue(args.IssueKey, transitionID, args.Comment); err != nil {
			return "", friendlyError(err)
		}
		return fmt.Sprintf("Issue %s transicionada com sucesso.", args.IssueKey), nil
	}
}

func handleListIssueLinkTypes(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		types, err := client.ListIssueLinkTypes()
		if err != nil {
			return "", friendlyError(err)
		}
		if len(types) == 0 {
			return "Nenhum tipo de issue link disponível.", nil
		}
		var sb strings.Builder
		sb.WriteString("Tipos de issue link disponíveis:\n")
		for _, linkType := range types {
			fmt.Fprintf(&sb, "- %s (inward=%q, outward=%q, id=%s)\n", linkType.Name, linkType.Inward, linkType.Outward, linkType.ID)
		}
		return sb.String(), nil
	}
}

func handleListIssueLinks(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args listIssueLinksArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if strings.TrimSpace(args.IssueKey) == "" {
			return "", fmt.Errorf("o parâmetro 'issue_key' é obrigatório")
		}
		links, err := client.ListIssueLinks(args.IssueKey)
		if err != nil {
			return "", friendlyError(err)
		}
		if len(links) == 0 {
			return fmt.Sprintf("A issue %s não possui links.", args.IssueKey), nil
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Links de %s:\n", args.IssueKey)
		for _, link := range links {
			label, other := link.Type.Outward, link.OutwardIssue.Key
			if other == "" {
				label, other = link.Type.Inward, link.InwardIssue.Key
			}
			fmt.Fprintf(&sb, "- id=%s  tipo=%q  %s %s %s\n", link.ID, link.Type.Name, args.IssueKey, label, other)
		}
		return sb.String(), nil
	}
}

func handleCreateIssueLink(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args issueLinkArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if args.LinkType == "" || args.InwardIssue == "" || args.OutwardIssue == "" {
			return "", fmt.Errorf("'link_type', 'inward_issue' e 'outward_issue' são obrigatórios")
		}
		args.LinkType = normalizeLinkType(args.LinkType)
		resolvedType, err := client.ResolveIssueLinkType(args.LinkType)
		if err != nil {
			return "", friendlyError(err)
		}
		args.LinkType = resolvedType
		if err := client.CreateIssueLink(jira.CreateIssueLinkInput{
			LinkType: args.LinkType, InwardIssue: args.InwardIssue, OutwardIssue: args.OutwardIssue, Comment: args.Comment,
		}); err != nil {
			return "", friendlyError(err)
		}
		return fmt.Sprintf("Link %s criado: %s %s %s.", args.LinkType, args.InwardIssue, args.LinkType, args.OutwardIssue), nil
	}
}

func handleUpdateIssueLink(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args issueLinkArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if args.LinkID == "" {
			return "", fmt.Errorf("o parâmetro 'link_id' é obrigatório")
		}
		if args.LinkType == "" && args.InwardIssue == "" && args.OutwardIssue == "" && args.Comment == "" {
			return "", fmt.Errorf("informe ao menos um campo para atualizar")
		}
		if args.LinkType != "" {
			args.LinkType = normalizeLinkType(args.LinkType)
			resolvedType, err := client.ResolveIssueLinkType(args.LinkType)
			if err != nil {
				return "", friendlyError(err)
			}
			args.LinkType = resolvedType
		}
		if err := client.UpdateIssueLink(args.LinkID, jira.CreateIssueLinkInput{
			LinkType: args.LinkType, InwardIssue: args.InwardIssue, OutwardIssue: args.OutwardIssue, Comment: args.Comment,
		}); err != nil {
			return "", friendlyError(err)
		}
		return fmt.Sprintf("Link %s atualizado; o Jira recriou o link com um novo ID.", args.LinkID), nil
	}
}

func handleDeleteIssueLink(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args issueLinkArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if args.LinkID == "" {
			return "", fmt.Errorf("o parâmetro 'link_id' é obrigatório")
		}
		if err := client.DeleteIssueLink(args.LinkID); err != nil {
			return "", friendlyError(err)
		}
		return fmt.Sprintf("Link %s removido com sucesso.", args.LinkID), nil
	}
}

func normalizeLinkType(value string) string {
	compact := strings.ToLower(strings.TrimSpace(value))
	aliases := map[string]string{
		"relates":       "Relates",
		"relates to":    "Relates",
		"blocks":        "Blocks",
		"blocked by":    "Blocks",
		"duplicates":    "Duplicate",
		"duplicated by": "Duplicate",
		"clones":        "Cloners",
		"cloned by":     "Cloners",
		"causes":        "Causes",
		"caused by":     "Causes",
	}
	if normalized, ok := aliases[compact]; ok {
		return normalized
	}
	return strings.TrimSpace(value)
}

func handleListProjects(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		projects, err := client.ListProjects()
		if err != nil {
			return "", friendlyError(err)
		}
		if len(projects) == 0 {
			return "Nenhum projeto visível para o usuário autenticado.", nil
		}
		var sb strings.Builder
		sb.WriteString("Projetos:\n")
		for _, p := range projects {
			fmt.Fprintf(&sb, "- %s: %s (id=%s)\n", p.Key, p.Name, p.ID)
		}
		return sb.String(), nil
	}
}

func handleAssignIssue(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args assignIssueArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		assignee := strings.TrimSpace(args.Assignee)
		if args.IssueKey == "" || assignee == "" {
			return "", fmt.Errorf("'issue_key' e 'assignee' são obrigatórios")
		}
		if strings.EqualFold(assignee, "unassign") {
			if err := client.AssignIssue(args.IssueKey, ""); err != nil {
				return "", friendlyError(err)
			}
			return fmt.Sprintf("Issue %s teve sua atribuição removida.", args.IssueKey), nil
		}
		id, label, matched, err := resolveAssignee(client, args.IssueKey, assignee)
		if err != nil {
			return "", err
		}
		if err := client.AssignIssue(args.IssueKey, id); err != nil {
			if !matched {
				return "", fmt.Errorf("nenhum usuário atribuível a %s corresponde a %q, e o Jira não aceitou o valor como identificador; use jira_search_users com issue_key para ver quem pode ser responsável (%w)", args.IssueKey, assignee, friendlyError(err))
			}
			return "", friendlyError(err)
		}
		return fmt.Sprintf("Issue %s atribuída a %s.", args.IssueKey, label), nil
	}
}

// resolveAssignee turns what the caller typed (display name, email, id or
// "me") into the identifier Jira assigns by, plus a label for the reply.
// matched is false when no user was found and the text is passed through.
func resolveAssignee(client *jira.Client, issueKey, assignee string) (id, label string, matched bool, err error) {
	if strings.EqualFold(assignee, "me") {
		me, err := client.Myself()
		if err != nil {
			return "", "", false, friendlyError(err)
		}
		return client.AssignID(*me), formatUser(client, *me), true, nil
	}
	users, err := client.FindAssignableUsers(issueKey, assignee, 50)
	if err != nil {
		return "", "", false, friendlyError(err)
	}
	if len(users) == 0 {
		// The search matches names and emails only, so a value it does not
		// find may already be an accountId/username: let Jira validate it.
		return assignee, assignee, false, nil
	}
	if exact := exactUserMatches(client, users, assignee); len(exact) > 0 {
		users = exact
	}
	if len(users) > 1 {
		var sb strings.Builder
		fmt.Fprintf(&sb, "%q corresponde a %d usuários atribuíveis a %s; informe o identificador de um deles:\n", assignee, len(users), issueKey)
		for _, u := range users {
			fmt.Fprintf(&sb, "- %s\n", formatUser(client, u))
		}
		return "", "", false, errors.New(strings.TrimRight(sb.String(), "\n"))
	}
	return client.AssignID(users[0]), formatUser(client, users[0]), true, nil
}

func exactUserMatches(client *jira.Client, users []jira.User, text string) []jira.User {
	var exact []jira.User
	for _, u := range users {
		if strings.EqualFold(u.DisplayName, text) || strings.EqualFold(u.EmailAddress, text) || client.AssignID(u) == text {
			exact = append(exact, u)
		}
	}
	return exact
}

func formatUser(client *jira.Client, u jira.User) string {
	name := u.DisplayName
	if name == "" {
		name = "(sem nome)"
	}
	idLabel := "accountId"
	if u.AccountID == "" {
		idLabel = "username"
	}
	out := fmt.Sprintf("%s (%s=%s)", name, idLabel, client.AssignID(u))
	if u.EmailAddress != "" {
		out += " <" + u.EmailAddress + ">"
	}
	return out
}

func handleSearchUsers(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args searchUsersArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		query := strings.TrimSpace(args.Query)
		if query == "" && args.IssueKey == "" {
			return "", fmt.Errorf("informe 'query' ou 'issue_key'")
		}
		maxResults := args.MaxResults
		if maxResults <= 0 {
			maxResults = 20
		}
		if maxResults > 100 {
			maxResults = 100
		}
		var users []jira.User
		var err error
		if args.IssueKey != "" {
			users, err = client.FindAssignableUsers(args.IssueKey, query, maxResults)
		} else {
			users, err = client.SearchUsers(query, maxResults)
		}
		if err != nil {
			return "", friendlyError(err)
		}
		if len(users) == 0 {
			return "Nenhum usuário encontrado.", nil
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "%d usuário(s) encontrado(s):\n", len(users))
		for _, u := range users {
			sb.WriteString("- " + formatUser(client, u))
			if !u.Active {
				sb.WriteString(" [inativo]")
			}
			sb.WriteString("\n")
		}
		return sb.String(), nil
	}
}

// --- board / sprint argument structs & handlers ---

type listBoardsArgs struct {
	ProjectKey string `json:"project_key"`
	MaxResults int    `json:"max_results"`
}

type getBoardArgs struct {
	BoardID int `json:"board_id"`
}

type listSprintsArgs struct {
	BoardID int    `json:"board_id"`
	State   string `json:"state"`
}

type boardIssuesArgs struct {
	StartAt    int    `json:"start_at"`
	BoardID    int    `json:"board_id"`
	JQL        string `json:"jql"`
	MaxResults int    `json:"max_results"`
}

type sprintIssuesArgs struct {
	StartAt    int    `json:"start_at"`
	SprintID   int    `json:"sprint_id"`
	JQL        string `json:"jql"`
	MaxResults int    `json:"max_results"`
}

func handleListBoards(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args listBoardsArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		boards, err := client.ListBoards(args.ProjectKey, args.MaxResults)
		if err != nil {
			return "", friendlyError(err)
		}
		if len(boards) == 0 {
			return "Nenhum board encontrado (verifique se o Jira Software está habilitado e se o projeto tem um board).", nil
		}
		var sb strings.Builder
		sb.WriteString("Boards:\n")
		for _, b := range boards {
			fmt.Fprintf(&sb, "- id=%d  nome=%q  tipo=%s  projeto=%s\n", b.ID, b.Name, b.Type, b.Location.ProjectKey)
		}
		return sb.String(), nil
	}
}

func handleGetBoard(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args getBoardArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if args.BoardID == 0 {
			return "", fmt.Errorf("o parâmetro 'board_id' é obrigatório")
		}
		board, err := client.GetBoard(args.BoardID)
		if err != nil {
			return "", friendlyError(err)
		}
		return fmt.Sprintf("Board %d: %q (tipo=%s, projeto=%s)", board.ID, board.Name, board.Type, board.Location.ProjectKey), nil
	}
}

func handleGetIssueRank(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args issueRankArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if args.BoardID == 0 || strings.TrimSpace(args.IssueKey) == "" {
			return "", fmt.Errorf("'board_id' e 'issue_key' são obrigatórios")
		}
		rank, err := client.GetIssueRank(args.BoardID, args.IssueKey)
		if err != nil {
			return "", friendlyError(err)
		}
		previous := rank.PreviousIssue
		if previous == "" {
			previous = "(primeiro)"
		}
		next := rank.NextIssue
		if next == "" {
			next = "(último)"
		}
		return fmt.Sprintf("Ranking da issue %s no board %d: posição %d de %d.\n- anterior: %s\n- próximo: %s", rank.IssueKey, rank.BoardID, rank.Position, rank.Total, previous, next), nil
	}
}

func handleUpdateIssueRank(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args issueRankArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if strings.TrimSpace(args.IssueKey) == "" {
			return "", fmt.Errorf("o parâmetro 'issue_key' é obrigatório")
		}
		if (strings.TrimSpace(args.BeforeIssue) == "") == (strings.TrimSpace(args.AfterIssue) == "") {
			return "", fmt.Errorf("informe exatamente um entre 'before_issue' e 'after_issue'")
		}
		if err := client.UpdateIssueRank(args.IssueKey, args.BeforeIssue, args.AfterIssue); err != nil {
			return "", friendlyError(err)
		}
		if args.BeforeIssue != "" {
			return fmt.Sprintf("Issue %s movida antes de %s.", args.IssueKey, args.BeforeIssue), nil
		}
		return fmt.Sprintf("Issue %s movida depois de %s.", args.IssueKey, args.AfterIssue), nil
	}
}

func handleListSprints(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args listSprintsArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if args.BoardID == 0 {
			return "", fmt.Errorf("o parâmetro 'board_id' é obrigatório")
		}
		sprints, err := client.ListSprints(args.BoardID, args.State, 0)
		if err != nil {
			return "", friendlyError(err)
		}
		if len(sprints) == 0 {
			return fmt.Sprintf("Nenhuma sprint encontrada para o board %d (é um board Scrum?).", args.BoardID), nil
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Sprints do board %d:\n", args.BoardID)
		for _, sp := range sprints {
			fmt.Fprintf(&sb, "- id=%d  nome=%q  estado=%s  início=%s  fim=%s\n", sp.ID, sp.Name, sp.State, sp.StartDate, sp.EndDate)
		}
		return sb.String(), nil
	}
}

func handleBoardIssues(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args boardIssuesArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if args.BoardID == 0 {
			return "", fmt.Errorf("o parâmetro 'board_id' é obrigatório")
		}
		result, err := client.BoardIssues(args.BoardID, args.JQL, args.MaxResults, defaultIssueFields, args.StartAt)
		if err != nil {
			return "", friendlyError(err)
		}
		return formatSearchResult(result), nil
	}
}

func handleSprintIssues(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args sprintIssuesArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if args.SprintID == 0 {
			return "", fmt.Errorf("o parâmetro 'sprint_id' é obrigatório")
		}
		result, err := client.SprintIssues(args.SprintID, args.JQL, args.MaxResults, defaultIssueFields, args.StartAt)
		if err != nil {
			return "", friendlyError(err)
		}
		return formatSearchResult(result), nil
	}
}

// --- attachment argument structs & handlers ---

type listAttachmentsArgs struct {
	IssueKey string `json:"issue_key"`
}

type getAttachmentArgs struct {
	IssueKey     string `json:"issue_key"`
	Filename     string `json:"filename"`
	AttachmentID string `json:"attachment_id"`
}

func handleListAttachments(client *jira.Client) func(json.RawMessage) (string, error) {
	return func(raw json.RawMessage) (string, error) {
		var args listAttachmentsArgs
		if err := unmarshal(raw, &args); err != nil {
			return "", err
		}
		if args.IssueKey == "" {
			return "", fmt.Errorf("o parâmetro 'issue_key' é obrigatório")
		}
		attachments, err := client.ListAttachments(args.IssueKey)
		if err != nil {
			return "", friendlyError(err)
		}
		if len(attachments) == 0 {
			return fmt.Sprintf("A issue %s não tem anexos.", args.IssueKey), nil
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Anexos de %s:\n", args.IssueKey)
		for _, a := range attachments {
			fmt.Fprintf(&sb, "- id=%s  nome=%q  tipo=%s  tamanho=%s  enviado por=%s\n",
				a.ID, a.Filename, a.MimeType, humanSize(a.Size), a.Author.DisplayName)
		}
		sb.WriteString("\nUse jira_download_attachment com 'filename' ou 'attachment_id' para baixar o arquivo, ou jira_get_attachment para prévia de imagem.")
		return sb.String(), nil
	}
}

// handleGetAttachment is registered directly as an mcp.ToolHandler (rather
// than wrapped with mcp.TextHandler) because it needs to return an image
// content block, not just text.
func handleGetAttachment(client *jira.Client) mcp.ToolHandler {
	return func(raw json.RawMessage) ([]mcp.ContentBlock, error) {
		var args getAttachmentArgs
		if err := unmarshal(raw, &args); err != nil {
			return nil, err
		}
		if args.IssueKey == "" {
			return nil, fmt.Errorf("o parâmetro 'issue_key' é obrigatório")
		}
		if args.Filename == "" && args.AttachmentID == "" {
			return nil, fmt.Errorf("informe 'filename' ou 'attachment_id'")
		}

		attachments, err := client.ListAttachments(args.IssueKey)
		if err != nil {
			return nil, friendlyError(err)
		}
		var match *jira.Attachment
		for i := range attachments {
			if args.AttachmentID != "" && attachments[i].ID == args.AttachmentID {
				match = &attachments[i]
				break
			}
			if args.Filename != "" && attachments[i].Filename == args.Filename {
				match = &attachments[i]
				break
			}
		}
		if match == nil {
			return nil, fmt.Errorf("nenhum anexo correspondente encontrado em %s; use jira_list_attachments para ver os disponíveis", args.IssueKey)
		}

		if match.Size > maxInlineAttachmentBytes {
			return []mcp.ContentBlock{{
				Type: "text",
				Text: fmt.Sprintf(
					"O anexo %q (%s, %s) é grande demais para ser embutido inline. Link de download: %s",
					match.Filename, match.MimeType, humanSize(match.Size), match.Content,
				),
			}}, nil
		}

		data, contentType, err := client.DownloadAttachmentURL(match.Content)
		if err != nil {
			return nil, friendlyError(err)
		}
		mimeType := contentType
		if mimeType == "" {
			mimeType = match.MimeType
		}

		if strings.HasPrefix(mimeType, "image/") {
			return []mcp.ContentBlock{
				{Type: "text", Text: fmt.Sprintf("Anexo %q (%s, %s):", match.Filename, mimeType, humanSize(match.Size))},
				{Type: "image", Data: base64.StdEncoding.EncodeToString(data), MimeType: mimeType},
			}, nil
		}

		return []mcp.ContentBlock{{
			Type: "text",
			Text: fmt.Sprintf(
				"O anexo %q é do tipo %s (%s) e não tem prévia de imagem. Use jira_download_attachment para baixar os bytes "+
					"ou abra no Jira: %s",
				match.Filename, mimeType, humanSize(match.Size), match.Content,
			),
		}}, nil
	}
}

func handleDownloadAttachment(client *jira.Client) mcp.ToolHandler {
	return func(raw json.RawMessage) ([]mcp.ContentBlock, error) {
		var args getAttachmentArgs
		if err := unmarshal(raw, &args); err != nil {
			return nil, err
		}
		if strings.TrimSpace(args.IssueKey) == "" {
			return nil, fmt.Errorf("o parâmetro 'issue_key' é obrigatório")
		}
		if (args.AttachmentID == "") == (args.Filename == "") {
			return nil, fmt.Errorf("informe exatamente um entre 'attachment_id' e 'filename'")
		}

		attachments, err := client.ListAttachments(args.IssueKey)
		if err != nil {
			return nil, friendlyError(err)
		}
		var match *jira.Attachment
		for i := range attachments {
			attachment := &attachments[i]
			if args.AttachmentID != "" && attachment.ID == args.AttachmentID {
				match = attachment
				break
			}
			if args.Filename == "" || attachment.Filename != args.Filename {
				continue
			}
			if match != nil {
				return nil, fmt.Errorf("há mais de um anexo com nome %q; use 'attachment_id'", args.Filename)
			}
			match = attachment
		}
		if match == nil {
			return nil, fmt.Errorf("anexo não encontrado na issue %s; use jira_list_attachments", args.IssueKey)
		}

		tooLarge := func() error {
			return fmt.Errorf("o anexo %q excede o limite de 15 MiB por chamada; abra a issue %s no Jira para baixar", match.Filename, args.IssueKey)
		}
		if match.Size > maxInlineAttachmentBytes {
			return nil, tooLarge()
		}
		data, mimeType, err := client.DownloadAttachment(*match, maxInlineAttachmentBytes)
		if errors.Is(err, jira.ErrAttachmentTooLarge) {
			return nil, tooLarge()
		}
		if err != nil {
			return nil, err
		}
		if mimeType == "" {
			mimeType = match.MimeType
		}
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		return []mcp.ContentBlock{
			{Type: "text", Text: fmt.Sprintf("Anexo %q (%s, %d bytes). Arquivo original no campo resource.blob.", match.Filename, mimeType, len(data))},
			{Type: "resource", URI: "jira-attachment://file/" + url.PathEscape(args.IssueKey) + "/" + url.PathEscape(match.ID) + "/" + url.PathEscape(match.Filename),
				Blob: data, MimeType: mimeType},
		}, nil
	}
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	units := "KMGTPE"
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), units[exp])
}

// --- formatting & small helpers ---

func unmarshal(raw json.RawMessage, v interface{}) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("argumentos inválidos: %w", err)
	}
	return nil
}

func friendlyError(err error) error {
	if apiErr, ok := err.(*jira.APIError); ok {
		return &jira.APIError{StatusCode: apiErr.StatusCode, Body: compact(apiErr.Body), RetryAfter: apiErr.RetryAfter}
	}
	return err
}

// compact trims long/noisy JSON error bodies down to something readable.
func compact(body string) string {
	body = strings.TrimSpace(body)
	if len(body) > 500 {
		return body[:500] + "…"
	}
	return body
}

func findTransitionByName(transitions []jira.Transition, name string) *jira.Transition {
	name = strings.ToLower(strings.TrimSpace(name))
	for i := range transitions {
		if strings.ToLower(transitions[i].Name) == name || strings.ToLower(transitions[i].To.Name) == name {
			return &transitions[i]
		}
	}
	return nil
}

func fieldString(fields map[string]interface{}, key string) string {
	v, ok := fields[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	if m, ok := v.(map[string]interface{}); ok {
		if name, ok := m["displayName"].(string); ok {
			return name
		}
		if name, ok := m["name"].(string); ok {
			return name
		}
	}
	return ""
}

// userIDSuffix renders the identifier of a user field so it can be reused
// in jira_assign_issue: accountId on Cloud, username on Server/DC.
func userIDSuffix(v interface{}) string {
	m, ok := v.(map[string]interface{})
	if !ok {
		return ""
	}
	if id, ok := m["accountId"].(string); ok && id != "" {
		return " (accountId=" + id + ")"
	}
	if name, ok := m["name"].(string); ok && name != "" {
		return " (username=" + name + ")"
	}
	return ""
}

func formatComment(comment *jira.Comment) string {
	author := comment.Author.DisplayName
	if author == "" {
		author = comment.Author.Name
	}
	if author == "" {
		author = comment.Author.AccountID
	}
	if author == "" {
		author = "(desconhecido)"
	}
	return fmt.Sprintf("- id=%s autor=%s criado=%s atualizado=%s\n  %s\n", comment.ID, author, comment.Created, comment.Updated, extractPlainText(comment.Body))
}

func formatIssue(issue *jira.Issue) string {
	f := issue.Fields
	var sb strings.Builder
	fmt.Fprintf(&sb, "Issue: %s\n", issue.Key)
	if summary := fieldString(f, "summary"); summary != "" {
		fmt.Fprintf(&sb, "Resumo: %s\n", summary)
	}
	if status := fieldString(f, "status"); status != "" {
		fmt.Fprintf(&sb, "Status: %s\n", status)
	}
	if issueType := fieldString(f, "issuetype"); issueType != "" {
		fmt.Fprintf(&sb, "Tipo: %s\n", issueType)
	}
	if priority := fieldString(f, "priority"); priority != "" {
		fmt.Fprintf(&sb, "Prioridade: %s\n", priority)
	}
	if assignee := fieldString(f, "assignee"); assignee != "" {
		fmt.Fprintf(&sb, "Responsável: %s%s\n", assignee, userIDSuffix(f["assignee"]))
	} else {
		sb.WriteString("Responsável: (não atribuído)\n")
	}
	if reporter := fieldString(f, "reporter"); reporter != "" {
		fmt.Fprintf(&sb, "Relator: %s\n", reporter)
	}
	if updated := fieldString(f, "updated"); updated != "" {
		fmt.Fprintf(&sb, "Atualizado em: %s\n", updated)
	}
	var customFields []string
	for key := range f {
		if strings.HasPrefix(key, "customfield_") {
			customFields = append(customFields, key)
		}
	}
	sort.Strings(customFields)
	for _, key := range customFields {
		value, err := json.Marshal(f[key])
		if err == nil {
			fmt.Fprintf(&sb, "%s: %s\n", key, string(value))
		}
	}
	if desc, ok := f["description"]; ok && desc != nil {
		fmt.Fprintf(&sb, "Descrição: %s\n", extractPlainText(desc))
	}
	return sb.String()
}

func formatFieldMetadata(issueKey string, metadata *jira.EditMetadata, customOnly bool) string {
	var keys []string
	for key := range metadata.Fields {
		if !customOnly || strings.HasPrefix(key, "customfield_") {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		if customOnly {
			return fmt.Sprintf("Nenhum campo customizado editável encontrado para %s.", issueKey)
		}
		return fmt.Sprintf("Nenhum campo editável encontrado para %s.", issueKey)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Metadata dos campos editáveis de %s:\n", issueKey)
	for _, key := range keys {
		field := metadata.Fields[key]
		name := field.Name
		if name == "" {
			name = key
		}
		fmt.Fprintf(&sb, "- %s: %s\n", key, name)
		fmt.Fprintf(&sb, "  obrigatório: %t\n", field.Required)
		if fieldType, ok := field.Schema["type"].(string); ok && fieldType != "" {
			fmt.Fprintf(&sb, "  tipo: %s\n", fieldType)
		}
		if len(field.Operations) > 0 {
			fmt.Fprintf(&sb, "  operações: %s\n", strings.Join(field.Operations, ", "))
		}
		if len(field.AllowedValues) > 0 {
			if encoded, err := json.Marshal(field.AllowedValues); err == nil {
				fmt.Fprintf(&sb, "  valores permitidos: %s\n", encoded)
			}
		}
	}
	return sb.String()
}

// extractPlainText handles both plain-string descriptions (Server/DC, api/2)
// and Atlassian Document Format objects (Cloud, api/3), pulling out just the
// text runs so the model gets readable content either way.
func extractPlainText(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case map[string]interface{}:
		var sb strings.Builder
		var walk func(node interface{})
		walk = func(node interface{}) {
			m, ok := node.(map[string]interface{})
			if !ok {
				return
			}
			if text, ok := m["text"].(string); ok {
				sb.WriteString(text)
			}
			if content, ok := m["content"].([]interface{}); ok {
				for _, child := range content {
					walk(child)
				}
				sb.WriteString(" ")
			}
		}
		walk(t)
		return strings.TrimSpace(sb.String())
	default:
		return ""
	}
}

func offsetSchema() map[string]any {
	return map[string]any{"type": "integer", "minimum": 0, "description": "Índice inicial da página (padrão 0)."}
}
func formatSearchResult(result *jira.SearchResult, requested ...string) string {
	var sb strings.Builder
	if len(result.Issues) == 0 && result.NextPageToken == "" {
		return "Nenhuma issue encontrada para essa consulta JQL."
	}
	fmt.Fprintf(&sb, "%d issue(s) encontrada(s):\n", len(result.Issues))
	for _, issue := range result.Issues {
		if len(requested) > 0 {
			fields, _ := json.Marshal(issue.Fields)
			fmt.Fprintf(&sb, "- %s %s\n", issue.Key, fields)
			continue
		}
		summary := fieldString(issue.Fields, "summary")
		status := fieldString(issue.Fields, "status")
		assignee := fieldString(issue.Fields, "assignee")
		if assignee == "" {
			assignee = "não atribuído"
		}
		fmt.Fprintf(&sb, "- %s [%s] %s (responsável: %s)\n", issue.Key, status, summary, assignee)
	}
	if result.NextPageToken != "" {
		fmt.Fprintf(&sb, "\nHá mais resultados. Use page_token=%q para buscar a próxima página.\n", result.NextPageToken)
	} else if result.StartAt+len(result.Issues) < result.Total {
		fmt.Fprintf(&sb, "\nUse start_at=%d para a próxima página (%d resultados totais).\n", result.StartAt+len(result.Issues), result.Total)
	}
	return sb.String()
}
