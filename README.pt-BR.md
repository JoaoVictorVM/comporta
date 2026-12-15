<h1 align="center">Comporta</h1>

<p align="center">
  <strong>Um gateway de LLM self-hosted que mantém sob controle o gasto com IA, os agentes e os dados pessoais.</strong>
</p>

<p align="center">
  <a href="https://github.com/JoaoVictorVM/comporta/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/JoaoVictorVM/comporta/actions/workflows/ci.yml/badge.svg"></a>
  <a href="https://github.com/JoaoVictorVM/comporta/actions/workflows/security.yml"><img alt="Security" src="https://github.com/JoaoVictorVM/comporta/actions/workflows/security.yml/badge.svg"></a>
  <a href="https://scorecard.dev/viewer/?uri=github.com/JoaoVictorVM/comporta"><img alt="OpenSSF Scorecard" src="https://api.scorecard.dev/projects/github.com/JoaoVictorVM/comporta/badge"></a>
  <a href="docs/release-verification.md"><img alt="Releases assinadas com Sigstore" src="https://img.shields.io/badge/releases-signed%20with%20Sigstore-2e7d32"></a>
  <a href="go.mod"><img alt="Versão do Go" src="https://img.shields.io/github/go-mod/go-version/JoaoVictorVM/comporta"></a>
  <a href="LICENSE"><img alt="Licença: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-blue"></a>
</p>

<p align="center">
  <a href="README.md">English</a> | <strong>Português</strong>
</p>

O Comporta fica entre as suas aplicações e os provedores de LLM que elas chamam. As apps continuam usando o SDK oficial da Anthropic ou da OpenAI e mudam só a URL base e a chave. Em troca, toda chamada passa por orçamentos que se mantêm sob concorrência, por um loop guard contra agentes descontrolados, por detecção e mascaramento de dados pessoais, por fallback entre provedores e por uma trilha de auditoria que nunca guarda prompts.

![demo do comporta: dois minutos de tráfego simulado, cada proteção impressa quando acontece](docs/assets/demo.gif)

A gravação é gerada a partir de [`docs/recordings/demo.tape`](docs/recordings/demo.tape) por `task demo-recordings`, nunca editada à mão. O CI a renderiza de novo a cada mudança.

## Por que o Comporta

Colocar um LLM em produção levanta as mesmas perguntas em todo time:

- **Gasto:** um bug ou um usuário pesado pode consumir o orçamento do mês em uma tarde, e muitas verificações de orçamento estouram quando as chamadas rodam em paralelo.
- **Agentes:** um agente preso repetindo a mesma chamada de ferramenta queima dinheiro até alguém perceber.
- **Dados pessoais:** prompts carregam CPFs, cartões, e-mails e chaves de API que nunca deveriam chegar a terceiros, muito menos a um log.
- **Disponibilidade:** um provedor que responde 429 ou 529 derruba a sua funcionalidade junto.

O Comporta responde a essas perguntas com um único binário Go estático, SQLite por padrão e nenhum serviço externo obrigatório.

## Funcionalidades

**Controle de gasto**
- Limites por app e por usuário: requisições e tokens por minuto, concorrência, orçamentos diários e mensais em USD ou tokens, no fuso horário de cada app.
- Reserva do pior caso antes de cada chamada, para que requisições concorrentes não ultrapassem um orçamento em mais de uma reserva. Testado com 500 chamadas simultâneas, 100 vezes.
- Políticas para quando o orçamento acaba: bloquear, trocar por um modelo mais barato ou avisar, sempre limitadas por um teto rígido (hard cap).
- Modelos permitidos e limite de saída por app, e um cache de respostas por correspondência exata que atende requisições determinísticas repetidas sem custo.

**Proteção**
- Loop guard que corta um usuário final cujo tráfego parece um loop de agente, antes que qualquer coisa chegue ao provedor.
- Detecção de dados sensíveis para CPF, CNPJ, cartões, e-mails, telefones brasileiros, chaves PIX e segredos, com contagem, mascaramento (e restauração na resposta) ou bloqueio por categoria.
- Usuários finais identificados apenas por um pseudônimo HMAC restrito ao app. Prompts e respostas nunca são guardados nem registrados em log, e um teste de privacidade quebra o build se forem.

**Roteamento**
- Cadeias de fallback de até cinco modelos em 429, 5xx, timeouts e erros de conexão.
- Tradução entre Anthropic Messages, OpenAI Chat Completions e a OpenAI Responses API, para que uma mesma cadeia misture modelos da Anthropic, da OpenAI e do Ollama.

**Operação**
- Hot reload da configuração YAML, com edições inválidas rejeitadas por inteiro.
- Chaves de app guardadas apenas como hash, com rotação e revogação sem reiniciar.
- Painel administrativo somente leitura com atualização ao vivo, uma API administrativa e comandos de CLI para pausar apps, apagar os registros de um usuário e consultar uso.
- Alertas para webhooks assinados, Discord, Slack e ntfy; métricas Prometheus e traces OpenTelemetry.
- Múltiplas réplicas compartilhando orçamentos e limites via Postgres e Redis, com um Helm chart oficial.

**Cadeia de suprimentos**
- Releases assinadas com Cosign keyless, com SBOMs SPDX e proveniência SLSA.
- Um threat model em que cada ameaça aponta para os testes que a cobrem, verificado pelo CI.

## Como funciona

```mermaid
flowchart LR
    apps["Suas apps<br/>(SDK Anthropic ou OpenAI)"] -->|chave do app| proxy
    subgraph comporta["Comporta"]
        proxy["Proxy :8080"] --> checks["Autenticação, pausa, ID do usuário<br/>dados sensíveis, loop guard"]
        checks --> limits["Limites, políticas<br/>e reserva"]
        limits --> cache{"Cache de respostas"}
        cache -->|miss| router["Fallback e<br/>tradução"]
        router --> meter["Medição<br/>(sem conteúdo)"]
        admin["Admin :8081<br/>painel, API, métricas"]
    end
    router -->|chave do provedor| providers["Anthropic, OpenAI,<br/>Ollama"]
    meter --> store[("SQLite, ou<br/>Postgres + Redis")]
    admin --> store
```

O proxy e o listener administrativo são separados: nenhuma rota administrativa existe na porta do proxy e nenhuma rota de conversa na porta administrativa. Toda recusa decidida pelo gateway acontece antes de chamar o provedor, e toda chamada é contabilizada de forma durável antes de ser enviada.

## Início rápido

### Experimente a demo

A demo não precisa de configuração, de chave de provedor nem de rede:

```sh
go install github.com/JoaoVictorVM/comporta/cmd/comporta@latest
comporta demo
```

Ela sobe o gateway, o painel administrativo em `http://localhost:8081` e um provedor falso embutido, e então envia dois minutos de tráfego simulado que disparam cada proteção. Veja [Demo and fake provider](docs/demo.md).

### Rode com o seu provedor

Compilar a partir do código exige o Go na versão de [`go.mod`](go.mod). Binários assinados para Linux, macOS e Windows e uma imagem de container são publicados na [página de releases](https://github.com/JoaoVictorVM/comporta/releases).

```sh
go build -o comporta ./cmd/comporta
cp examples/comporta.yaml comporta.yaml
echo 'ANTHROPIC_API_KEY=sua-chave' > .env
./comporta keys create my-app      # imprime a chave do app uma única vez
./comporta serve                   # imprime o token administrativo na primeira execução
```

Aponte um SDK existente para o gateway. Nada mais muda na aplicação:

```python
client = anthropic.Anthropic(base_url="http://localhost:8080", api_key="cmp_...")
client = openai.OpenAI(base_url="http://localhost:8080/v1", api_key="cmp_...")
```

Para atribuir as chamadas às pessoas que usam a sua app, e ativar limites por usuário, adicione um header com um ID opaco:

```python
client = openai.OpenAI(base_url="http://localhost:8080/v1", api_key="cmp_...", default_headers={"X-Comporta-User": user.id})
```

### Outras formas de rodar

- **Docker Compose:** [`compose.yaml`](compose.yaml) roda a imagem distroless com sistema de arquivos somente leitura e as duas portas ligadas a `127.0.0.1`. Veja [Deployment](docs/deployment.md#container).
- **Kubernetes:** o Helm chart em [`deploy/helm`](deploy/helm) roda duas ou mais réplicas com Postgres e Redis. Veja [Multiple replicas](docs/multi-instance.md).
- **Stack de observabilidade:** `docker compose --profile observability up` adiciona Prometheus, Grafana com o dashboard do Comporta e Jaeger. Veja [Observability](docs/observability.md).

## Configuração

Um arquivo YAML descreve provedores, modelos, preços e apps. Segredos nunca são escritos nele: vêm do ambiente, de um arquivo `.env` ou de arquivos de segredo.

```yaml
timezone: America/Sao_Paulo

providers:
  anthropic:
    api_format: anthropic
    base_url: https://api.anthropic.com
    api_key: ${ANTHROPIC_API_KEY}
    models: [claude-sonnet-4-6, claude-haiku-4-5]

apps:
  support-bot:
    allowed_models: [claude-sonnet-4-6, claude-haiku-4-5]
    budget: {usd_per_day: 5.00, usd_per_month: 100.00}
    on_limit: downgrade
    downgrade_to: claude-haiku-4-5
    per_user:
      limits: {requests_per_minute: 10}
      budget: {usd_per_day: 0.50}
    detection:
      cpf: redact
      card: redact
      secret: block
```

[`examples/comporta.yaml`](examples/comporta.yaml) é o arquivo mínimo e [`examples/comporta-full.yaml`](examples/comporta-full.yaml) mostra todos os campos. O JSON Schema em [`schema/comporta.schema.json`](schema/comporta.schema.json) dá autocomplete e validação nos editores. `comporta config validate` verifica um arquivo no CI sem precisar de nenhum segredo.

## Comandos

```sh
comporta config validate [path]                    # estrutura e referências, sem precisar de segredos
comporta config validate [path] --resolve-secrets  # também lê o ambiente, o .env e os arquivos de segredo
comporta keys create <app> [--config path]         # cria uma chave e a imprime uma única vez
comporta keys rotate <app> [--config path]         # adiciona uma chave, mantendo as outras válidas
comporta keys list [--config path]                 # lista as chaves sem revelá-las
comporta keys revoke <key-id> [--config path]      # revoga uma chave
comporta serve [--config path]                     # roda o proxy e o listener administrativo até ser interrompido
comporta demo                                      # demo autocontida: gateway, painel e tráfego simulado
comporta fake-provider [--scenario name]           # imitação local das APIs dos dois provedores
comporta pause <app> | --all                       # bloqueia novas requisições até retomar
comporta resume <app> | --all                      # restaura o tráfego
comporta users forget <user-id>                    # apaga todos os registros de um usuário final
comporta usage [--app a] [--user id] [--since 7d] [--json]
comporta pricing check                             # avisa quando o catálogo de preços está antigo
comporta admin reset-token                         # novo token administrativo, com o gateway parado
comporta storage migrate                           # prepara o Postgres para múltiplas réplicas
```

`pause`, `resume`, `users forget` e `usage` falam com o gateway em execução pela API administrativa e precisam do token administrativo em `COMPORTA_ADMIN_TOKEN` ou `--token`. Veja [Operations](docs/operations.md).

## Documentação

A documentação detalhada está em inglês.

| Tema | Página |
|---|---|
| Formato do arquivo, segredos, hot reload e chaves de app | [Configuration](docs/configuration.md) |
| Endpoints, códigos de erro, medição, preços e retenção | [Proxy and usage metering](docs/proxy.md) |
| Rate limits, orçamentos, hard caps e políticas `on_limit` | [Limits, budgets and policies](docs/limits.md) |
| Cadeias de fallback | [Fallback routing](docs/fallback.md) |
| Tradução entre Anthropic, Chat Completions e Responses | [Cross-provider translation](docs/cross-provider-translation.md) |
| Cache por correspondência exata | [Response cache](docs/response-cache.md) |
| Corte de agentes descontrolados | [Loop guard](docs/loop-guard.md) |
| Dados pessoais e segredos em prompts | [Sensitive data detection](docs/sensitive-data.md) |
| IDs de usuário, pseudônimos e a chave de identidade | [End users](docs/end-users.md) |
| Token administrativo, pausa, exclusão de usuário, uso e API administrativa | [Operations](docs/operations.md) |
| Telas e o significado dos números | [Admin panel](docs/admin-panel.md) |
| Gatilhos, canais e webhooks assinados | [Alerts](docs/alerts.md) |
| Métricas, traces e o dashboard do Grafana | [Observability](docs/observability.md) |
| Container e réplicas | [Deployment](docs/deployment.md) |
| Postgres, Redis e Kubernetes | [Multiple replicas](docs/multi-instance.md) |
| Demo e provedor falso para testes | [Demo and fake provider](docs/demo.md) |
| Metas de latência e metodologia | [Benchmarks](docs/benchmarks.md) |
| Checksums, assinaturas, SBOM e proveniência | [Verifying a release](docs/release-verification.md) |
| Ameaças e os testes por trás de cada controle | [Threat model](docs/security/threat-model.md) |
| Por que os principais designs são como são | [Architecture decisions](docs/adr/) |

## Verificando uma release

Cada arquivo e o digest da imagem são assinados com Cosign em modo keyless pelo workflow de release. Verifique a assinatura contra a identidade do workflow e o emissor, nunca apenas a assinatura:

```sh
VERSION=0.6.0
cosign verify-blob \
  --bundle "comporta_${VERSION}_linux_amd64.tar.gz.sigstore.json" \
  --certificate-identity "https://github.com/JoaoVictorVM/comporta/.github/workflows/release.yml@refs/tags/v${VERSION}" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
  "comporta_${VERSION}_linux_amd64.tar.gz"
```

Use a imagem pelo digest listado em `comporta_<version>_manifest.json`, não pela tag. [docs/release-verification.md](docs/release-verification.md) cobre checksums, a imagem, os SBOMs e a proveniência.

## Comparação com o LiteLLM

O [LiteLLM](https://github.com/BerriAI/litellm) é o gateway de LLM open source mais completo: fala com bem mais de cem provedores e tem um grande ecossistema de integrações. Se você precisa de muitos provedores, ou de uma funcionalidade que o Comporta não tem, use-o. O Comporta faz um conjunto mais estreito de escolhas:

| | Comporta | LiteLLM |
|---|---|---|
| Escopo | Formatos Anthropic e OpenAI, com tradução entre eles | Interface unificada para muitos provedores |
| Implantação | Um binário Go estático, SQLite por padrão; Postgres e Redis só para várias réplicas | Serviço Python; o proxy guarda chaves e gastos em um banco |
| Orçamentos sob concorrência | Reservas do pior caso antes de enviar; estouro limitado à maior reserva em andamento | Veja a documentação dele sobre a semântica de orçamento |
| Conteúdo dos prompts | Nunca guardado nem registrado, sem opção para ativar; verificado por um teste de privacidade | Logging e callbacks configuráveis |
| Identidade do usuário final | Guardada apenas como pseudônimo HMAC restrito ao app | Rastreada por usuário final; veja a documentação dele |
| Dados sensíveis | Detecção embutida de documentos brasileiros, cartões, chaves PIX e segredos, em memória | Via integrações de guardrails |
| Cadeia de suprimentos | Releases assinadas com SBOM e proveniência, threat model ligado a testes | Veja o processo de release dele |

As linhas descrevem o comportamento documentado e testado do Comporta. Para as funcionalidades atuais do LiteLLM, leia a documentação dele, que muda com frequência.

## Contribuindo

Contribuições são bem-vindas. O [CONTRIBUTING.md](CONTRIBUTING.md) explica o setup com [Task](https://taskfile.dev), as verificações que todo pull request passa e como as releases são feitas. Siga o [Código de Conduta](CODE_OF_CONDUCT.md).

## Segurança

Não abra issues públicas para vulnerabilidades. O [SECURITY.md](SECURITY.md) explica como reportar uma de forma privada e o que esperar.

## Licença

O Comporta é licenciado sob a [Apache License 2.0](LICENSE).
