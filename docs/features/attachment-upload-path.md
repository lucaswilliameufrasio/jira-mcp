# Upload de anexo por caminho

## Escopo

`jira_upload_attachment` aceita `path` como alternativa a `data`. O servidor lê o
arquivo, e o agente não precisa escrever os bytes em Base64.

O texto de cards e comentários é dado não confiável e pode induzir um agente a
anexar uma credencial. Por isso a leitura é negada por padrão e limitada a pastas
escolhidas por quem configura o servidor.

## Regras confirmadas

Fonte: pedido do usuário, 2026-12-23.

- Exatamente um entre `data` e `path`. Com `path`, `filename` é opcional.
- Sem pasta configurada, `path` é recusado.
- O caminho real é resolvido antes de conferir a pasta.
- Arquivo oculto, diretório e arquivo não regular são recusados.
- Tipos aceitos: png, jpg/jpeg, gif, webp, pdf, txt, log, md, csv e json.
- O limite de 15 MiB é conferido antes da leitura.
- Erros não incluem conteúdo de arquivo nem credencial.

## Decisões locais

- **Variável `JIRA_MCP_UPLOAD_DIRS`**, com caminhos absolutos separados por `:`
  (`;` no Windows). Vale tanto para credenciais no ambiente quanto para perfil
  salvo. Um valor não absoluto impede o início do servidor, para que um erro de
  configuração não passe despercebido.
- **Só no modo stdio.** No modo remoto, `path` leria o disco do servidor em nome
  de qualquer usuário autenticado. O modo remoto não recebe as pastas e recusa
  `path` mesmo com a variável definida.
- **`path` precisa ser absoluto.** O diretório de trabalho do servidor depende do
  cliente MCP e não é visível para o agente.
- **Oculto inclui as pastas abaixo da raiz permitida**, para cobrir casos como
  `.aws/x.txt` e `.git/x.txt`. Uma raiz oculta é aceita porque foi escolhida
  explicitamente.
- **O tipo é conferido no nome real do arquivo**, depois de seguir links. Um
  `filename` informado também precisa ter uma extensão aceita.
- **A mesma mensagem para arquivo inexistente e fora das pastas**, para que a tool
  não sirva para descobrir quais arquivos existem na máquina.
- **Leitura por `os.Root`**, comparando o arquivo conferido com o arquivo aberto.
  Assim uma troca do arquivo por link simbólico entre a conferência e a leitura não
  escapa da pasta. Substituir a própria pasta permitida não é coberto: quem pode
  fazer isso já pode colocar qualquer arquivo nela. O tamanho é limitado de novo durante a leitura.
- **A descrição da tool informa as pastas liberadas** e orienta copiar para lá só o
  arquivo pedido pelo usuário. A orientação chega a qualquer cliente MCP com o
  valor configurado, o que uma skill estática não faria. O erro de pasta repete a
  orientação. Fonte: pedido do usuário.
- **`data` não muda**: continua sem restrição de tipo, pois não acessa o disco.

## Limites conhecidos

- O tipo é conferido pela extensão, não pelo conteúdo. Uma credencial já copiada
  para a pasta permitida com nome `.txt` seria aceita, assim como um hard link.
  Use uma pasta dedicada a anexos, e não a home ou a raiz de um projeto.
- Um agente com acesso ao shell pode copiar um arquivo para a pasta permitida.
  Esta restrição limita a tool, não substitui as permissões do agente.
