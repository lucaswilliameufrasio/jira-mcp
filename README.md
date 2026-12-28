# jira-mcp

Servidor **MCP (Model Context Protocol)** para o Atlassian Jira, escrito em Go.
Expõe operações comuns do
Jira como *tools* que qualquer cliente MCP (Claude Desktop, Claude Code, etc.)
pode chamar.

[![Test](https://github.com/lucaswilliameufrasio/jira-mcp/actions/workflows/test.yml/badge.svg)](https://github.com/lucaswilliameufrasio/jira-mcp/actions/workflows/test.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Landing page e documentação: [docs-site](docs-site/README.md).

## Ferramentas (tools) disponíveis

| Tool | Descrição |
|---|---|
| `jira_search` | Busca issues via JQL |
| `jira_get_issue` | Detalhes completos de uma issue |
| `jira_get_field_metadata` | Metadata dos campos editáveis, incluindo custom fields |
| `jira_set_issue_epic` | Associa uma issue a um Epic usando a hierarquia disponível |
| `jira_get_issue_hierarchy` | Retorna parent e Epic atuais de uma issue |
| `jira_list_issue_children` | Lista issues filhas diretas por JQL `parent` |
| `jira_link_issue_parent` | Vincula uma issue a um pai, incluindo épico ou iniciativa |
| `jira_unlink_issue_parent` | Desvincula uma issue do pai sem apagá-la |
| `jira_delete_issue` | Exclui definitivamente uma issue após confirmação explícita |
| `jira_create_issue` | Cria uma nova issue |
| `jira_update_issue` | Atualiza campos de uma issue existente |
| `jira_add_comment` | Adiciona comentário a uma issue |
| `jira_get_comment` | Busca comentário por ID dentro de uma issue |
| `jira_list_comments` | Lista comentários de uma issue |
| `jira_update_comment` | Atualiza comentário existente |
| `jira_list_transitions` | Lista transições de workflow disponíveis |
| `jira_transition_issue` | Move a issue no workflow (por ID ou nome) |
| `jira_list_issue_link_types` | Tipos de vínculo configurados, com descrições nas duas direções |
| `jira_list_issue_links` | Lista relações da issue |
| `jira_create_issue_link`, `jira_update_issue_link`, `jira_delete_issue_link` | Gerenciam vínculos direcionais |
| `jira_upload_attachment` | Anexa por caminho local (`path`, padrão de 100 MiB) ou Base64 (`data` com `filename`, até 15 MiB) |
| `jira_move_issue` | Move para `destination: sprint` com `sprint_id` ou `destination: backlog` |
| `jira_get_issue_changelog` | Histórico paginado com filtro opcional `field` por nome ou ID |
| `jira_list_projects` | Lista projetos visíveis |
| `jira_assign_issue` | Atribui, troca ou remove o responsável — aceita nome, e-mail, accountId/username, `me` ou `unassign` |
| `jira_search_users` | Busca usuários por nome/e-mail e retorna o accountId (ou username); com `issue_key`, só os atribuíveis |
| `jira_list_boards` | Lista boards Scrum/Kanban (Jira Software) |
| `jira_get_board` | Detalhes de um board |
| `jira_get_issue_rank` | Verifica a posição de uma issue no board |
| `jira_update_issue_rank` | Move uma issue antes ou depois de outra |
| `jira_list_sprints` | Lista sprints de um board |
| `jira_board_issues` | Issues de um board |
| `jira_sprint_issues` | Issues de uma sprint |
| `jira_list_attachments` | Lista anexos (imagens, vídeos, docs) de uma issue |
| `jira_get_attachment` | Mostra imagens anexadas inline para a IA analisar |
| `jira_download_attachment` | Entrega o arquivo original de qualquer tipo (até 15 MiB) |

`jira_search` retorna texto e `structuredContent` com as issues e os campos selecionados. No Cloud, passe `nextPageToken` como `page_token`; no Data Center, passe `next_start_at` como `start_at`. Boards e sprints também aceitam `start_at`.

No MCP remoto, os escopos Agile são opcionais. Para habilitá-los, configure no aplicativo Atlassian `write:sprint:jira-software`, `write:board-scope:jira-software`, `read:issue:jira-software`, `read:board-scope:jira-software`, `read:sprint:jira-software`, `read:issue-details:jira` e `read:jql:jira`. Defina `JIRA_MCP_AGILE_OAUTH_SCOPES=true` no servidor, reinicie e reconecte o cliente MCP. Sem essa opção, o consentimento permanece o anterior. O login do console web sempre usa os escopos anteriores.

`jira_get_issue` solicita todos os campos por padrão, incluindo `customfield_*`.
Para atualizar campos customizados, use `fields` com o nome API do campo ou o mapa
explícito `custom_fields`, por exemplo:

```json
{"issue_key":"PROJ-123","custom_fields":{"customfield_10001":"valor"}}
```

`jira_update_issue` consulta `editmeta` antes de alterar a issue e valida se os
campos existem, aceitam a operação `set` e recebem o tipo JSON esperado. A
tool retorna o nome legível do campo e o formato esperado quando a validação
falha. `jira_set_issue_epic` detecta automaticamente `parent` ou o campo legado
Epic Link; não é necessário informar o ID de um custom field.

Para issues dentro de épicos ou iniciativas, use `jira_list_issue_children`,
as tools de criação/consulta/atualização existentes, e as tools separadas de
vinculação, desvinculação e exclusão. A exclusão exige `confirm: true` e não
apaga subtarefas automaticamente. O Jira determina quais relações e operações
são permitidas. A listagem usa JQL `parent`, cujo suporte depende da versão e
configuração do Jira; no Cloud a próxima página usa `page_token`.

As tools de adicionar e atualizar comentários aceitam `comment` como texto ou,
no Jira Cloud, como documento ADF para formatação e menções. Por exemplo:

```json
{"issue_key":"PROJ-123","comment":{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"mention","attrs":{"id":"ATLASSIAN_ACCOUNT_ID","text":"@Pessoa"}}]}]}}
```

No Jira Server/Data Center, comentários continuam sendo texto simples; um ADF
é recusado para evitar perda silenciosa de formatação ou menções.

### Auditoria das tools

Chamadas de tools registram apenas nome da tool, horário, duração e sucesso ou
falha (com categoria quando disponível); argumentos, conteúdo de issues, respostas e erros não são armazenados.
A retenção padrão é de 30 dias e pode ser alterada com
`JIRA_MCP_AUDIT_RETENTION`, em duração Go, por exemplo `720h` (mínimo `1s`,
máximo `8760h`).

No modo stdio os arquivos ficam em `$XDG_STATE_HOME/jira-mcp/audit` ou,
quando não definido, em `~/.local/state/jira-mcp/audit`, com permissões
privadas. Arquivos vencidos são removidos na próxima leitura ou gravação;
enquanto não houver atividade, permanecem no disco. No modo remoto os eventos
são isolados por conta Atlassian e site, com expiração no Valkey e índice
limitado aos 10.000 eventos mais recentes por identidade. A persistência remota
depende da configuração de durabilidade do Valkey. Falhas posteriores de
gravação são indicadas em stderr, sem alterar o resultado de uma operação já
executada. Isto é auditoria operacional, não um registro imutável de compliance.

### Autenticação web remota

O acesso do navegador começa em `/web/login` e usa o OAuth da Atlassian e a
seleção do site Jira. A sessão web é separada do token MCP e dura oito horas;
seus cookies são HttpOnly e SameSite=Lax, com Secure em HTTPS. URLs públicas
não locais precisam usar HTTPS; HTTP é aceito apenas para localhost ou IP de
loopback. `/web/session` retorna a identidade autenticada e o token CSRF de
sessão; `POST /web/logout` exige esse token e o cabeçalho Origin da própria
origem. Logout da sessão web não revoga tokens MCP nem o consentimento da
Atlassian. O proxy não deve registrar parâmetros das URLs de callback OAuth.

Após o login, as páginas `/web/overview`, `/web/monitoring` e `/web/audit`
mostram os eventos da conta e do site selecionados. Os indicadores resumem no
máximo os 200 eventos armazenados mais recentes: não são métricas completas de
todos os usuários, nem uma verificação da disponibilidade atual do Jira. Se o
armazenamento estiver indisponível, as páginas informam a falha em vez de
mostrar zero.

### Console web local

As mesmas páginas de visão geral, monitoramento e auditoria abrem em outro
terminal, sem variável no processo MCP:

```bash
jira-mcp console
```

O comando sobe um processo separado, só em `127.0.0.1`, e imprime
`http://127.0.0.1:<porta>/web/overview`. A porta muda a cada execução. Ele lê
a auditoria que os processos stdio já gravaram no mesmo diretório de estado e
não usa as credenciais do Jira. Ctrl+C encerra só o painel. O processo MCP não
abre o painel; se `JIRA_MCP_WEB` ainda estiver definido, ele é ignorado.

O console é somente leitura, restrito ao loopback, e rejeita hosts e origens
inesperados. **Ele não autentica usuários locais:** qualquer processo ou usuário
com acesso ao loopback da máquina pode consultar os metadados. Em máquinas
compartilhadas, mantenha-o desativado ou use isolamento apropriado. A auditoria
local reúne os perfis stdio que compartilham o mesmo diretório de estado; não é
um filtro por conta ou site Jira.

### Sobre boards e anexos

- **Boards/sprints** usam uma API separada do Jira (`/rest/agile/1.0`), diferente
  da API núcleo usada pelas demais tools. Precisa do Jira Software habilitado
  no projeto para existir um board.
- **Ranking**: `jira_get_issue_rank` retorna a posição do card na ordem paginada
  do board e seus vizinhos. `jira_update_issue_rank` move o card antes ou depois
  de outro card; o Jira não expõe um valor LexoRank portátil para leitura.
- **Anexos**: primeiro use `jira_list_attachments`. Para prévia de imagem,
  use `jira_get_attachment`. Para baixar o original (PDF, ZIP, vídeo, imagem
  etc.), chame `jira_download_attachment` com a issue e o ID do anexo, por
  exemplo `{"issue_key":"ABC-123","attachment_id":"10001"}`. Também é possível
  informar `filename` em vez do ID, desde que o nome não esteja repetido.
  - A ferramenta retorna os bytes em Base64 no campo `resource.blob` de
    um recurso MCP embutido. O cliente precisa suportar esse tipo de
    resultado para salvar o arquivo; o servidor não escreve no disco.
  - Para anexos acima de 15 MiB, baixe diretamente pela issue no Jira.
  - Se a conexão usa uma lista de ferramentas permitidas, inclua
    `jira_download_attachment` nela e reconecte o cliente.
- **Envio de anexos**: `jira_upload_attachment` recebe exatamente um entre
  `path` e `data`. Com `path`, o próprio servidor lê o arquivo, por exemplo
  `{"issue_key":"ABC-123","path":"/home/voce/anexos-jira/tela.mp4"}`, e
  `filename` é opcional. Veja como [liberar uma pasta](#pastas-para-envio-de-anexos).

Suporta tanto **Jira Cloud** (API v3, ADF para descrições/comentários, paginação
via `nextPageToken` — a Atlassian removeu o endpoint de busca clássico em 2025)
quanto **Jira Server/Data Center** (API v2, texto simples, autenticação via
Personal Access Token).

## Install

On Linux or macOS, install the latest verified release into `~/.local/bin`:

```bash
curl -fsSL https://github.com/lucaswilliameufrasio/jira-mcp/releases/latest/download/jira-mcp-installer.sh | sh
```

On Windows PowerShell, install the latest release into
`%LOCALAPPDATA%\jira-mcp\bin`:

```powershell
irm https://github.com/lucaswilliameufrasio/jira-mcp/releases/latest/download/jira-mcp-installer.ps1 | iex
```

To install a specific version on Unix, download the installer and run
`sh jira-mcp-installer.sh --tag v0.1.1`. In PowerShell, run
`./jira-mcp-installer.ps1 -Tag v0.1.1`. The installers verify the archive
SHA-256 checksum before installing. This protects against accidental
corruption, not a compromised GitHub release; the project does not currently
publish cryptographic signatures.

Alternatively, download a binary manually (Linux/macOS/Windows, amd64/arm64)
from [Releases](https://github.com/lucaswilliameufrasio/jira-mcp/releases).

## Build

```bash
go build -o jira-mcp ./cmd/jira-mcp
```

Isso gera um binário único `jira-mcp` (ou `jira-mcp.exe` no Windows). O
entrypoint fica em `cmd/jira-mcp/main.go`.

## Deploy

Não existe instância oficial hospedada — o modo remoto é **self-hosted**: você
sobe e administra a própria instância, e as credenciais são suas.

- **Servidor remoto self-hosted (ex.: Railway):** modo `remote` via Streamable
  HTTP + OAuth Atlassian + Valkey. Guia:
  [`docs/deployment/railway.md`](docs/deployment/railway.md).
- **Documentação (Cloudflare Pages):** site estático em `docs-site/`.
  Guia: [`docs/deployment/cloudflare-pages.md`](docs/deployment/cloudflare-pages.md).

## Testes

As suítes são independentes do host MCP (OpenCode, Claude ou outro): elas falam
diretamente o protocolo MCP.

```bash
make test-unit          # testes unitários
make test-integration   # fake OAuth/MCP + Valkey 9.1.x real via Docker
make test-e2e            # binário real via stdio
make test                # todas as camadas
jira-mcp doctor          # diagnóstico de config, clientes, tools e MCP stdio
jira-mcp console         # painel local de visão geral, monitoramento e auditoria
```

O E2E stdio usa `JIRA_MCP_BINARY` quando executado diretamente. O teste de
integração OAuth usa endpoints Atlassian configuráveis para executar contra
fakes determinísticos, sem exigir credenciais reais.

## Configuração

O servidor aceita variáveis de ambiente ou um perfil local salvo pelo assistente:

Para configurar pela primeira vez, execute `jira-mcp setup`. O assistente explica
os dados necessários e onde obter cada credencial:

- **Jira Cloud:** URL do site, email da conta Atlassian e API token. Gere o token
  em <https://id.atlassian.com/manage-profile/security/api-tokens>.
- **Jira Server/Data Center:** URL da instância e Personal Access Token; se a
  opção não aparecer no seu perfil, peça ao administrador do Jira.

O token é digitado sem aparecer no terminal. Depois de salvo, o prompt informa
que há um segredo salvo: pressione Enter para mantê-lo ou digite um novo para
substituí-lo. O arquivo local fica em `XDG_CONFIG_HOME/jira-mcp/config.json`
(ou `~/.config/jira-mcp/config.json`) com permissão restrita ao usuário.
As configurações dos clientes guardam apenas o nome do perfil, não copiam o
token para cada arquivo de configuração.

O setup detecta clientes compatíveis (OpenCode, Claude Code/Desktop, Codex CLI,
VS Code e Zed) e mostra os caminhos de configuração encontrados. Clientes já
configurados começam selecionados ao reabrir o setup; na primeira execução,
nenhum cliente vem pré-selecionado, então escolha explicitamente onde instalar.
No seletor interativo, use setas para mover, `Space` para marcar/desmarcar, `a`
para selecionar todos, `n` para limpar e `Enter` para confirmar; `Esc` cancela. Para
configurar depois um cliente novo sem repetir as credenciais, execute
`jira-mcp install-mcp`.

Depois do setup, reinicie ou recarregue os servidores MCP no cliente escolhido,
confirme que `jira-mcp` aparece conectado e teste com um pedido simples, como
“busque a issue PROJ-123 no Jira”. Para diagnosticar a instalação, execute
`jira-mcp doctor`.

Para instalar ou atualizar instruções de uso do Jira MCP nos arquivos
`AGENTS.md` e `CLAUDE.md` do projeto atual, execute
`jira-mcp install-instructions`. O comando atualiza somente seu bloco marcado e
preserva o restante dos arquivos.

Ao executar o setup novamente, pressione Enter para manter os valores atuais
ou selecione uma nova lista. Use `none` para remover o `jira-mcp` de todos os
clientes detectados. Em um terminal interativo, a TUI permite escolher uma
conexão salva ou criar outra, selecionar tools e selecionar clientes. Ao criar
uma conexão, informe a URL Jira; ao editar uma conexão, Enter mantém os valores
atuais e os segredos não são exibidos.

Uma conta pode ter várias conexões para URLs Jira diferentes. Cada URL é salva
como um perfil separado, mesmo quando usa o mesmo email/token. Use
`JIRA_MCP_PROFILE` para escolher outro perfil salvo. Em ambientes sem TTY, o
fluxo textual continua disponível e aceita `all` para habilitar todas as tools.

As credenciais ficam em perfis locais do `jira-mcp`, em
`XDG_CONFIG_HOME/jira-mcp/config.json`. Os boards visíveis são descobertos pela
API Agile e a listagem é paginada, sem necessidade de cadastrar IDs de board
manualmente.

Se nenhum cliente compatível for detectado, o arquivo local ainda é salvo e o
cliente MCP pode ser configurado manualmente depois.

### Jira Cloud (padrão)

```bash
export JIRA_BASE_URL="https://suaempresa.atlassian.net"
export JIRA_EMAIL="voce@suaempresa.com"
export JIRA_API_TOKEN="seu-token-de-api"
```

Gere o token em: https://id.atlassian.com/manage-profile/security/api-tokens

### Jira Server / Data Center

```bash
export JIRA_BASE_URL="https://jira.suaempresa.com"
export JIRA_DEPLOYMENT="server"
export JIRA_PERSONAL_ACCESS_TOKEN="seu-pat"
```

### Pastas para envio de anexos

Por padrão, `jira_upload_attachment` recusa `path`. Para liberar, informe no
servidor local as pastas que ele pode ler, em caminhos absolutos separados por
`:` (`;` no Windows):

```bash
export JIRA_MCP_UPLOAD_DIRS="$HOME/anexos-jira"
```

Em um arquivo de configuração de cliente MCP, escreva o caminho completo: `~` e
`$HOME` podem não ser expandidos. Reinicie o cliente depois de alterar.

- A descrição da tool informa ao agente as pastas liberadas e pede que ele copie
  o arquivo para uma delas antes de enviar. Não é preciso instalar uma skill.
- O servidor não apaga o arquivo depois do envio.
- O caminho real é conferido, então `..` e links simbólicos não saem da pasta.
- Arquivos e pastas ocultos, diretórios e arquivos especiais são recusados.
- O modo remoto sempre recusa `path`, mesmo com a variável definida.

O texto de uma issue pode tentar induzir o agente a anexar uma credencial. Use
uma pasta dedicada a anexos, nunca a home ou a raiz de um projeto. A verificação
do formato não detecta credenciais.

#### Tipos e tamanho dos anexos

Desde a versão 1.5.0, a mesma lista vale para `path` e `data` (antes, `data`
aceitava qualquer extensão). Se você mudar o nome com `filename`, tanto o nome
real quanto o de destino precisam ser permitidos e ter o mesmo tipo MIME.

| Categoria | Extensões padrão |
|---|---|
| Imagens | png, jpg, jpeg, gif, webp, heic, svg |
| Vídeos | mp4, mov, webm, m4v |
| Documentos | pdf, docx, xlsx, pptx, odt, ods |
| Texto e dados | txt, log, md, csv, tsv, json, xml, yaml, yml, har |
| Compactados | zip, gz, tar |

Para acrescentar áudio e permitir gravações maiores, configure o ambiente do servidor:

```bash
export JIRA_MCP_UPLOAD_ADD_EXTENSIONS="wav:mp3"
export JIRA_MCP_UPLOAD_MAX_MIB=200
```

Para aceitar **somente** PDF e PNG, use esta variável **no lugar** de `JIRA_MCP_UPLOAD_ADD_EXTENSIONS`:

```bash
export JIRA_MCP_UPLOAD_ALLOWED_EXTENSIONS="pdf:png"
```

Use `:` (`;` no Windows). `.PNG` e `png` são equivalentes. Definir as duas
listas, deixar um item vazio ou usar uma extensão fora do catálogo impede a
inicialização. Além dos padrões, o catálogo permite bmp, avif, heif, tif, tiff,
mp3, wav, ogg, m4a, flac, avi, mkv, mpeg, 7z, rar, tgz, bz2, xz, zst, jsonl,
ndjson, rtf, diff, patch, trace, text, pcap e pcapng. Extensões de scripts e
executáveis não podem ser habilitadas. Revise dados sensíveis em arquivos HAR
e logs antes de anexar.

Antes do envio, o servidor compara a extensão com a assinatura do arquivo
(`http.DetectContentType` e verificações por formato). Recusa assinaturas de
executáveis, scripts com `#!` e formatos incompatíveis. Textos devem ser UTF-8.
SVG aceita formas e texto estáticos, sem scripts, eventos, CSS ou referências;
exporte como PNG se o desenho usar recursos não aceitos.

Esses testes não substituem um antivírus. Scripts sem assinatura podem parecer
texto comum. A inspeção não verifica cada arquivo de um ZIP nem garante que um
documento ou vídeo esteja íntegro ou livre de conteúdo malicioso.

`JIRA_MCP_UPLOAD_MAX_MIB` aceita inteiros de 1 a 512 (padrão: 100) por arquivo.
`data` usa o menor valor entre esse limite e 15 MiB, medidos antes da codificação
Base64. Prefira `path` para vídeos: os bytes ficam fora do contexto do modelo.
O Jira pode aplicar um limite menor no envio (HTTP 413). Reinicie o servidor
para atualizar os tipos e limites exibidos pelo cliente MCP.

### Servidor remoto multiusuário

O modo remoto usa apenas OAuth Atlassian e Valkey. Não configure API token Jira
nesse modo:

```bash
export JIRA_MCP_PUBLIC_URL="https://mcp.exemplo.com"
export JIRA_MCP_ATLASSIAN_CLIENT_ID="..."
export JIRA_MCP_ATLASSIAN_CLIENT_SECRET="..."
export VALKEY_URL="rediss://:senha@host:6379"
export JIRA_MCP_ENCRYPTION_KEY="$(openssl rand -base64 32 | tr -d '=\n')"
./jira-mcp remote
```

O servidor expõe MCP em `/mcp`, descoberta OAuth em `/.well-known/` e o fluxo
OAuth em `/oauth/*`. Tokens Atlassian são criptografados antes de serem salvos
no Valkey; cada usuário recebe sua própria seleção de tools e credenciais.

## Integração com clientes MCP

Todos os clientes abaixo usam o mesmo binário `jira-mcp` — a única diferença é
onde/como cada um lê a configuração (comando + variáveis de ambiente). Ajuste
`/caminho/absoluto/para/jira-mcp` para o caminho real do binário compilado.

### Claude Desktop

Edite (ou crie) o arquivo de config:
- macOS: `~/Library/Application Support/Claude/claude_desktop_config.json`
- Windows: `%APPDATA%\Claude\claude_desktop_config.json`

```json
{
  "mcpServers": {
    "jira": {
      "command": "/caminho/absoluto/para/jira-mcp",
      "env": {
        "JIRA_BASE_URL": "https://suaempresa.atlassian.net",
        "JIRA_EMAIL": "voce@suaempresa.com",
        "JIRA_API_TOKEN": "seu-token-de-api"
      }
    }
  }
}
```

Reinicie o app.

### Claude Code (CLI)

Mais simples via linha de comando (escopo `user` deixa disponível em todos os
projetos; use `project` para restringir ao repositório atual):

```bash
claude mcp add jira \
  --scope user \
  --env JIRA_BASE_URL=https://suaempresa.atlassian.net \
  --env JIRA_EMAIL=voce@suaempresa.com \
  --env JIRA_API_TOKEN=seu-token-de-api \
  -- /caminho/absoluto/para/jira-mcp
```

Confira com `claude mcp list`. Alternativamente, edite `.mcp.json` na raiz do
projeto (mesmo formato JSON do Claude Desktop, chave `mcpServers`).

### VSCode (GitHub Copilot Chat / modo agente)

No VSCode 1.99+, crie `.vscode/mcp.json` na raiz do workspace (note que aqui a
chave é `servers`, não `mcpServers`, e variáveis usam `type: "stdio"`):

```json
{
  "servers": {
    "jira": {
      "type": "stdio",
      "command": "/caminho/absoluto/para/jira-mcp",
      "env": {
        "JIRA_BASE_URL": "https://suaempresa.atlassian.net",
        "JIRA_EMAIL": "voce@suaempresa.com",
        "JIRA_API_TOKEN": "seu-token-de-api"
      }
    }
  }
}
```

Depois abra o Command Palette → "MCP: List Servers" para confirmar que
conectou, ou clique em "Start" no CodeLens que aparece acima do bloco no
próprio `mcp.json`.

### Zed

No `settings.json` do Zed (Command Palette → "zed: open settings"):

```json
{
  "context_servers": {
    "jira": {
      "command": {
        "path": "/caminho/absoluto/para/jira-mcp",
        "args": [],
        "env": {
          "JIRA_BASE_URL": "https://suaempresa.atlassian.net",
          "JIRA_EMAIL": "voce@suaempresa.com",
          "JIRA_API_TOKEN": "seu-token-de-api"
        }
      }
    }
  }
}
```

(Zed vem mudando o nome dessa chave entre versões — se `context_servers` não
funcionar, procure por `experimental.context_servers` nas configurações da
sua versão.)

### OpenAI Codex CLI

No `~/.codex/config.toml`:

```toml
[mcp_servers.jira]
command = "/caminho/absoluto/para/jira-mcp"
args = []

[mcp_servers.jira.env]
JIRA_BASE_URL = "https://suaempresa.atlassian.net"
JIRA_EMAIL = "voce@suaempresa.com"
JIRA_API_TOKEN = "seu-token-de-api"
```

### opencode

No `opencode.json` (raiz do projeto ou `~/.config/opencode/opencode.json`
para global):

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "jira": {
      "type": "local",
      "command": ["/caminho/absoluto/para/jira-mcp"],
      "environment": {
        "JIRA_BASE_URL": "https://suaempresa.atlassian.net",
        "JIRA_EMAIL": "voce@suaempresa.com",
        "JIRA_API_TOKEN": "seu-token-de-api"
      },
      "enabled": true
    }
  }
}
```

> Esses formatos (nome de chave, `stdio` vs `local`, `env` vs `environment`)
> mudam com alguma frequência entre versões dessas ferramentas. Se algo não
> conectar, vale checar a doc oficial mais recente de cada uma — a mecânica
> de fundo (rodar `/caminho/absoluto/para/jira-mcp` como subprocesso e falar
> JSON-RPC por stdio) é sempre a mesma.

## Como funciona por baixo dos panos

- Transporte: JSON-RPC 2.0 delimitado por linha sobre stdin/stdout (o
  transporte "stdio" padrão do MCP). Todo log de diagnóstico vai para stderr,
  nunca para stdout, para não corromper o protocolo.
- `internal/mcp`: implementação mínima do protocolo (handshake `initialize`,
  `tools/list`, `tools/call`) sem depender de nenhum SDK externo.
- `internal/jira`: cliente REST do Jira (autenticação, busca, CRUD de issues,
  transições, comentários, projetos).
- `internal/tools`: liga cada tool MCP a uma chamada do cliente Jira e formata
  a resposta em texto legível para o modelo.

## Estrutura do projeto

```
jira-mcp/
├── cmd/jira-mcp/main.go            # entrypoint: modos stdio, remote e setup
├── internal/
│   ├── config/                     # config via env + assistente interativo
│   ├── mcp/                        # protocolo MCP mínimo (JSON-RPC por stdio)
│   ├── jira/                       # cliente REST do Jira (Cloud v3 / DC v2)
│   ├── remote/                     # servidor HTTP: OAuth Atlassian, Valkey, /mcp
│   └── tools/                      # definição e handlers das tools MCP
├── tests/e2e/                      # testes de contrato (stdio, cloud + data center)
├── docs/                           # guias de deploy e release
├── docs-site/                      # landing page (Astro)
├── Dockerfile                      # imagem usada no deploy remoto
├── Makefile                        # workflow de dev, testes e release
└── README.md
```

## Extensão

Para adicionar uma nova operação do Jira:

1. Adicione o método correspondente em `internal/jira/client.go`.
2. Registre uma nova tool (schema + handler) em `internal/tools/tools.go`,
   dentro da função `Register`.

Nenhuma outra mudança é necessária — o servidor MCP genérico em
`internal/mcp` não precisa saber nada sobre Jira.

## Limitações conhecidas

- **Vídeo não é analisável pela IA via MCP.** O protocolo só embute imagens
  como conteúdo binário; vídeos anexados ao Jira só podem ser referenciados
  por link de download, não "vistos" pelo modelo na conversa.
- **Boards/sprints exigem Jira Software** habilitado no projeto — projetos só
  de "Business"/Service Management não têm boards Agile.
- Não há suporte a Webhooks (push de eventos do Jira) — todas as tools são
  *pull*, chamadas sob demanda pelo modelo.
- Paginação: `jira_search` (Cloud) usa `page_token`; as tools de board/sprint
  retornam só a primeira página (até `max_results`), sem paginação encadeada.

## Licença

Distribuído sob a [licença MIT](LICENSE).
