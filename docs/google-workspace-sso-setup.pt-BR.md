# Guia de Configuração — SSO com Google Workspace e OpenFGA no Agentic Job Scheduler

Este documento descreve o passo a passo para o time de operações (**Ops Dylan**) configurar o Single Sign-On (SSO) via **Google Workspace (OIDC)** e a autorização via **OpenFGA (`dylan-openfga`)** no **Agentic Job Scheduler (`ajs`)**.

## Visão geral

O `agentic-job-scheduler` (`cmd/api` + interface web `ui/`) adota exatamente o mesmo padrão BFF (*Backend-for-Frontend*) de OIDC usado no `dylan-openfga` e no `ai_gateway`:

- **Usuários humanos (navegador, exclusivo `@dylan.capital`):** autenticam via Google Workspace (Authorization Code + PKCE `S256` + `nonce` + validação estrita do claim `hd`, do domínio do e-mail e de `email_verified=true`). O navegador recebe apenas um cookie `HttpOnly` (`ajs_session`, ou `__Host-ajs_session` em HTTPS) vinculado a um hash SHA-256 na tabela `user_sessions` do PostgreSQL. Segredos OAuth e ID tokens nunca chegam ao JavaScript do navegador.
- **Autorização centralizada no `dylan-openfga`:** toda chamada RPC autenticada por sessão SSO é autorizada em tempo real via OpenFGA `Check` contra `fga/model.fga` (com `HIGHER_CONSISTENCY`, *fail-closed*). No **primeiro** login verificado de um colaborador de domínio permitido, a API concede automaticamente `viewer` no namespace padrão (`AJS_SSO_DEFAULT_NAMESPACE`, padrão `default`) e `admin` caso o e-mail esteja em `AJS_SSO_ADMIN_EMAILS`. A coluna `users.provisioned_at` garante que revogações ou alterações de papel feitas por administradores nunca sejam desfeitas em logins futuros.
- **Coexistência com tokens de API (`ajs_...`):** a CLI (`ajs`), o servidor MCP, os workers Python e automações continuam autenticando via `Authorization: Bearer ajs_...` com escopos no PostgreSQL, sem impacto nas integrações existentes. Em produção é possível ocultar o formulário de login por token na interface web definindo `AJS_TOKEN_LOGIN_ENABLED=false` (os tokens continuam válidos via API/CLI/MCP).

> **Por que configurar no Google Cloud Console se usamos Google Workspace?**
> O Google Workspace Admin Console só possui criação nativa para aplicativos **SAML 2.0**. Para aplicativos **OIDC / OAuth 2.0**, o Google exige que o `Client ID` e o `Client Secret` sejam criados no **Google Cloud Console** (*Google Auth Platform*), mesmo para uso exclusivo da organização. Isso **não tem custo** e **não exige faturamento/recursos GCP** — ao marcar o app como **Interno**, o Google vincula o cliente automaticamente à organização Google Workspace da `dylan.capital`.
> Reutilize o mesmo projeto GCP interno já usado para o SSO do `dylan-openfga` e do `ai_gateway`.

---

## Pré-requisitos

- Acesso ao **Google Cloud Console** com permissão para criar/gerenciar clientes OAuth na organização `dylan.capital`.
- *(Opcional)* Acesso ao **Google Workspace Admin Console**, caso a organização bloqueie aplicativos OAuth não aprovados por padrão.
- URL HTTPS com **TLD público** onde a interface web será acessada (ex.: `https://ajs.dylan.capital`).
  > **Importante:** o Google OAuth 2.0 para *Web Applications* **rejeita domínios `.internal` e IPs privados** como URI de redirecionamento. Use um subdomínio real da `dylan.capital` (ex.: `https://ajs.dylan.capital`) apontando para a UI/proxy reverso interno (via Tailscale Split DNS, Ingress ou ALB).
- Instância externa do **`dylan-openfga`** acessível pelo `cmd/api`, configurada com `OPENFGA_AUTHN_METHOD=preshared` (que coexiste com o Google SSO do próprio OpenFGA) e uma chave Bearer dedicada para o `agentic-job-scheduler`.
- PostgreSQL com a migration `00110_sso_users_sessions.sql` aplicada.

---

## Passo 1 — Criar o cliente OAuth 2.0 no Google Cloud Console

1. Acesse [console.cloud.google.com](https://console.cloud.google.com/) autenticado com sua conta `@dylan.capital`.
2. Selecione o projeto GCP interno usado para SSO da Dylan Capital (o mesmo do `dylan-openfga` e do `ai_gateway`) ou crie um novo projeto dentro da organização `dylan.capital`.
3. Em **Google Auth Platform** (ou **APIs e serviços → Tela de permissão OAuth**):
   - Confirme que o **Público-alvo (Audience / User Type)** está definido como **Interno** (*Internal*). Isso restringe o login no lado do Google exclusivamente a contas Google Workspace da `dylan.capital` e dispensa o processo de verificação pública do Google.
   - Em **Branding**, confira o nome do aplicativo (ex.: `Agentic Job Scheduler — Dylan Capital`) e o e-mail de suporte/contato da equipe de Ops.
4. Acesse **Clients (Clientes)** → **Create Client (Criar cliente)**:
   - **Tipo de aplicativo:** `Aplicativo da Web` (*Web application*)
   - **Nome:** `Agentic Job Scheduler (Produção)` *(crie clientes separados por ambiente — dev/staging/prod — conforme política interna)*
   - **URIs de redirecionamento autorizados:** adicione exatamente o endpoint de callback de cada ambiente:
     - Produção: `https://ajs.dylan.capital/auth/callback/google`
     - Homologação/Staging (se houver): `https://ajs-staging.dylan.capital/auth/callback/google`
     - Desenvolvimento local (se necessário): `http://localhost:3000/auth/callback/google`
   - **Escopos utilizados:** `openid`, `email`, `profile` *(escopos OIDC padrão — não requerem permissões sensíveis)*.
5. Salve e armazene o **Client ID** e o **Client Secret** no gerenciador de segredos (Secrets Manager / Vault / 1Password).

---

## Passo 2 — (Opcional) Marcar o app como Confiável no Google Workspace Admin Console

Se a política do Google Workspace bloquear aplicativos OAuth por padrão:

1. Acesse [admin.google.com](https://admin.google.com/).
2. Vá em **Segurança → Controle de acesso e dados → Controles de API → Gerenciar acesso de apps de terceiros**.
3. Clique em **Configurar novo app** → pesquise pelo **Client ID** criado no Passo 1.
4. Defina o acesso como **Confiável** (*Trusted*) para a organização (ou para as Unidades Organizacionais autorizadas).

---

## Passo 3 — Integrar com o `dylan-openfga`

O `cmd/api` se comunica com o **`dylan-openfga`** externo via HTTP/JSON (`HIGHER_CONSISTENCY`), autenticando como serviço com `Authorization: Bearer <AJS_FGA_API_TOKEN>`.

1. **Provisionar a chave Bearer no `dylan-openfga`:**
   - Gere um token aleatório de alta entropia:
     ```bash
     openssl rand -hex 32
     ```
   - Adicione essa chave à lista `OPENFGA_AUTHN_PRESHARED_KEYS` do `dylan-openfga` (mantendo `OPENFGA_AUTHN_METHOD=preshared`, para que o SSO humano do OpenFGA e os serviços via Bearer continuem coexistindo).

2. **Modelo de autorização (`fga/model.fga`):**
   Os binários `cmd/api` e `cmd/ajs` carregam o modelo embutido (`fga/model.json`):

   ```fga
   model
     schema 1.1

   type user

   type group
     relations
       define member: [user, group#member]

   type namespace
     relations
       define admin: [user, group#member]
       define approver: [user, group#member]
       define runner: [user, group#member]
       define viewer: [user, group#member]

       define can_admin: admin
       define can_approve: approver or admin
       define can_run: runner or admin
       define can_read: viewer or runner or approver or admin

   type job
     relations
       define namespace: [namespace]
       define admin: [user, group#member] or admin from namespace
       define approver: [user, group#member] or approver from namespace
       define runner: [user, group#member] or runner from namespace
       define viewer: [user, group#member] or viewer from namespace

       define can_admin: admin
       define can_approve: approver or admin
       define can_run: runner or admin
       define can_read: viewer or runner or approver or admin
   ```

   | Papel (*role*) no OpenFGA | Objeto | Relações efetivas (`auth.Scope`) | O que permite no Agentic Job Scheduler |
   |---|---|---|---|
   | `viewer` | `namespace:<uuid>` | `can_read` (`read`) | Visualizar jobs, versões, runs, logs, calendários, agendamentos e Insights. |
   | `runner` | `namespace:<uuid>` | `can_read`, `can_run` (`read`, `run`) | Tudo acima **+** iniciar/cancelar/reexecutar runs, pausar/retomar schedules e enviar eventos. |
   | `approver` | `namespace:<uuid>` | `can_read`, `can_approve` (`read`, `approve`) | Visualizar tudo **+** aprovar ou rejeitar etapas aguardando aprovação humana. |
   | `admin` | `namespace:<uuid>` | `can_read`, `can_run`, `can_approve`, `can_admin` | Tudo acima **+** deploy de jobs, gestão de tokens, webhooks, Slack, calendários e aba **Admin → Access**. |
   | `group:<grupo>#member` | `namespace:<uuid>` | Conforme papel atribuído ao grupo | Qualquer papel acima pode ser atribuído a um grupo (com suporte a grupos aninhados). |

3. **Store e sincronização do modelo:**
   - **Via CLI em pipeline de CD (recomendado em produção):** execute `ajs fga sync` uma vez por release para criar/localizar o store (padrão `ajs`) e publicar `fga/model.json` somente se o modelo tiver mudado:
     ```bash
     AJS_FGA_URL="https://openfga.dylan.capital" \
     AJS_FGA_API_TOKEN="<token-bearer-ajs>" \
     AJS_FGA_STORE_NAME="ajs" \
     ajs fga sync
     ```
     O comando imprime `store_id=... model_id=...`; fixe esses IDs em `AJS_FGA_STORE_ID` e `AJS_FGA_MODEL_ID` mantendo `AJS_FGA_AUTO_SYNC=false`.
   - **Automática na inicialização (dev local / primeira subida):** defina `AJS_FGA_AUTO_SYNC=true` e `AJS_FGA_STORE_NAME=ajs` (deixando `AJS_FGA_STORE_ID` e `AJS_FGA_MODEL_ID` vazios). Na subida, o `cmd/api` garante o store/modelo e registra `store_id` e `model_id` nos logs JSON (`openfga ready`).

---

## Passo 4 — Gerar a chave secreta e configurar variáveis de ambiente no `cmd/api`

### Chave secreta (`AJS_SECRET_KEY`)

Se o ambiente ainda não tiver `AJS_SECRET_KEY` configurada (ela também é usada para criptografar URLs de webhook do Slack), gere uma chave aleatória de 32 bytes em base64:

```bash
openssl rand -base64 32
```

- **Atenção:** se `AJS_SECRET_KEY` já estiver em uso para alertas do Slack, **reutilize a chave existente** (trocá-la impede a abertura dos webhooks do Slack já salvos no banco).
- **Clusters com múltiplas réplicas:** todas as instâncias de `cmd/api` no mesmo ambiente devem receber **exatamente a mesma chave**, caso contrário o cookie de estado OIDC emitido por uma réplica não poderá ser aberto por outra no callback.

### Tabela de configuração (`cmd/api`)

| Variável de ambiente | Obrigatória para SSO | Padrão | Descrição |
|---|---|---|---|
| `DATABASE_URL` | Sim | *(vazio)* | DSN PostgreSQL do `agentic-job-scheduler` (com migration `00110_sso_users_sessions.sql` aplicada). |
| `AJS_FGA_URL` | Sim | *(desligado)* | URL HTTP/HTTPS do servidor externo `dylan-openfga` (ex.: `https://openfga.dylan.capital`). |
| `AJS_FGA_API_TOKEN` | Prod | *(vazio)* | Chave Bearer pré-compartilhada cadastrada em `OPENFGA_AUTHN_PRESHARED_KEYS` no `dylan-openfga`. A API emite aviso no startup se `AJS_FGA_URL` não for loopback e o token estiver vazio. |
| `AJS_FGA_STORE_ID` | Se `AUTO_SYNC=false` | *(vazio)* | ID do store no OpenFGA (impresso por `ajs fga sync`). |
| `AJS_FGA_MODEL_ID` | Recomendado em prod | *(vazio)* | ID fixado do modelo de autorização no OpenFGA. |
| `AJS_FGA_STORE_NAME` | Não | `ajs` | Nome do store criado/localizado quando `AJS_FGA_AUTO_SYNC=true` ou em `ajs fga sync`. |
| `AJS_FGA_AUTO_SYNC` | Não | `false` | Quando `true`, cria o store (se `STORE_ID` vazio) e sincroniza `fga/model.json` na inicialização da API. |
| `AJS_SECRET_KEY` | Sim | *(vazio)* | Chave base64 de 32 bytes (AES-256-GCM) para selar o cookie de estado OIDC (e webhooks do Slack). Nunca aparece nos logs. |
| `AJS_UI_URL` | Sim | *(vazio)* | Origem pública da interface web, sem barra final (ex.: `https://ajs.dylan.capital`). Define o `redirect_uri` (`<AJS_UI_URL>/auth/callback/google`) e ativa automaticamente cookies `Secure` + prefixo `__Host-` quando inicia com `https://`. |
| `AJS_OIDC_GOOGLE_CLIENT_ID` | Sim | *(desligado)* | Client ID gerado no Google Cloud Console (Passo 1). |
| `AJS_OIDC_GOOGLE_CLIENT_SECRET` | Sim | *(desligado)* | Client Secret gerado no Google Cloud Console (Passo 1). Nunca aparece nos logs. |
| `AJS_OIDC_GOOGLE_ALLOWED_DOMAINS` | Sim | *(vazio)* | Lista separada por vírgula dos domínios Google Workspace permitidos (claim `hd` **e** domínio do e-mail), ex.: `dylan.capital`. Contas `@gmail.com` e domínios externos são rejeitados. |
| `AJS_OIDC_GOOGLE_ISSUER_URL` | Não | `https://accounts.google.com` | Issuer OIDC do Google. Só altere em testes locais com IdP simulado (`deploy/fake_oidc.py`). |
| `AJS_SSO_DEFAULT_NAMESPACE` | Não | `default` | Namespace onde novos colaboradores de domínios permitidos recebem `viewer` (e onde `AJS_SSO_ADMIN_EMAILS` recebem `admin`) no primeiro login. |
| `AJS_SSO_ADMIN_EMAILS` | Recomendado | *(vazio)* | Lista separada por vírgula de e-mails `@dylan.capital` que recebem `admin` no primeiro login para bootstrap. Pode ser removida após o bootstrap inicial. |
| `AJS_SESSION_TTL` | Não | `8h` | Expiração por inatividade da sessão no navegador (estendida em uso ativo até `AJS_SESSION_MAX_AGE`). |
| `AJS_SESSION_MAX_AGE` | Não | `24h` | Duração máxima absoluta da sessão antes de exigir novo login no Google (deve ser `>= AJS_SESSION_TTL`). |
| `AJS_TOKEN_LOGIN_ENABLED` | Não | `true` | Exibe ou oculta o campo de login por API token na tela de login da UI (não afeta chamadas Bearer da CLI, MCP ou workers). |

### Exemplo de configuração para Produção (`cmd/api`)

```bash
# Banco de dados e Temporal
DATABASE_URL="postgres://ajs:<senha>@<host-postgres>:5432/ajs?sslmode=verify-full"
TEMPORAL_ADDRESS="<host-temporal>:7233"
TEMPORAL_NAMESPACE="default"

# Origem pública e chave secreta compartilhada entre réplicas
AJS_UI_URL="https://ajs.dylan.capital"
AJS_SECRET_KEY="<saida-do-openssl-rand-base64-32>"

# OpenFGA externo (dylan-openfga)
AJS_FGA_URL="https://openfga.dylan.capital"
AJS_FGA_API_TOKEN="<token-bearer-dedicado-ajs>"
AJS_FGA_STORE_ID="<store-id-do-ajs-fga-sync>"
AJS_FGA_MODEL_ID="<model-id-do-ajs-fga-sync>"
AJS_FGA_AUTO_SYNC="false"

# Google Workspace OIDC SSO
AJS_OIDC_GOOGLE_CLIENT_ID="<google-client-id>"
AJS_OIDC_GOOGLE_CLIENT_SECRET="<google-client-secret>"
AJS_OIDC_GOOGLE_ALLOWED_DOMAINS="dylan.capital"
AJS_SSO_DEFAULT_NAMESPACE="default"
AJS_SSO_ADMIN_EMAILS="admin1@dylan.capital,admin2@dylan.capital"
AJS_SESSION_TTL="8h"
AJS_SESSION_MAX_AGE="24h"
AJS_TOKEN_LOGIN_ENABLED="false"
```

### Migrations do PostgreSQL

Antes de subir a nova versão de `cmd/api` com SSO, aplique a migration `00110_sso_users_sessions.sql` (que cria `users`, `user_identities`, `user_sessions` e adiciona `decided_by_user_id` / `sent_by_user_id` em `approvals` e `job_events`):

```bash
DATABASE_URL="$DATABASE_URL" make migrate-up
```

*(Ou inicie uma única réplica de `cmd/api` com `AJS_MIGRATE=up`.)*

---

## Passo 5 — Notas de rede, DNS e Proxy reverso

- **Mesma origem via `ui/nginx.conf`:** o container da interface web (`ui/Dockerfile`) já atua como proxy de mesma origem, encaminhando:
  - `/auth/*` (`providers`, `login/google`, `callback/google`, `me`, `logout`) → `http://api:8080`
  - `/ajs.v1.*` (serviços Connect-RPC, com `proxy_buffering off`) → `http://api:8080`
  - `/*` (SPA estática) → arquivos em `/usr/share/nginx/html`
  - Também aplica headers de segurança (`X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `Content-Security-Policy`).
- **Preservação de cookies e headers no proxy externo (ALB, Ingress, Caddy, Nginx):** não remova nem reescreva `Cookie`, `Set-Cookie`, `Authorization`, `Connect-Protocol-Version`, `X-AJS-CSRF` nem `Sec-Fetch-Site`.
- **HTTPS e prefixo `__Host-`:** em produção com TLS terminando no Load Balancer/Ingress, basta manter `AJS_UI_URL` começando com `https://` — o `cmd/api` aplica automaticamente `Secure`, `HttpOnly`, `SameSite=Lax`, `Path=/` e o prefixo `__Host-` nos cookies (`__Host-ajs_oidc_state` e `__Host-ajs_session`), sem confiar em `X-Forwarded-Proto` não autenticado.
- **Saída (egress) de rede do `cmd/api`:** precisa alcançar:
  - `https://accounts.google.com`, `https://oauth2.googleapis.com` e `https://www.googleapis.com` (porta 443, discovery, troca de código por token e JWKS do Google);
  - Endpoint externo do `dylan-openfga` (`AJS_FGA_URL`);
  - PostgreSQL (`5432`) e Temporal (`7233`).

---

## Passo 6 — Checklist de validação pós-deploy

Substitua `https://ajs.dylan.capital` pela URL do ambiente:

1. **Verificar provedor SSO habilitado:**
   ```bash
   curl -i https://ajs.dylan.capital/auth/providers
   ```
   Esperado: `200 OK` com `{"providers":[{"id":"google","name":"Google"}],"token_login":false}` (ou `true` conforme `AJS_TOKEN_LOGIN_ENABLED`).

2. **Confirmar bloqueio sem sessão:**
   ```bash
   curl -i https://ajs.dylan.capital/auth/me
   ```
   Esperado: `401 Unauthorized` (com `Cache-Control: no-store`).

   ```bash
   curl -i -X POST https://ajs.dylan.capital/ajs.v1.AuthService/WhoAmI \
     -H 'Content-Type: application/json' \
     -H 'Connect-Protocol-Version: 1' \
     -d '{}'
   ```
   Esperado: `401` (`unauthenticated`).

3. **Confirmar coexistência com Bearer token (CLI / MCP / workers):**
   ```bash
   curl -i -X POST https://ajs.dylan.capital/ajs.v1.AuthService/WhoAmI \
     -H "Authorization: Bearer ajs_<token>" \
     -H 'Content-Type: application/json' \
     -H 'Connect-Protocol-Version: 1' \
     -d '{}'
   ```
   Esperado: `200 OK` com `authMethod: "AUTH_METHOD_TOKEN"`.

4. **Testar login de bootstrap admin (`@dylan.capital` em `AJS_SSO_ADMIN_EMAILS`):**
   - Acesse `https://ajs.dylan.capital` no navegador e clique em **Sign in with Google**.
   - Após autenticar, confirme que a interface carrega normalmente e que **Admin → Access** lista seu usuário com os papéis `viewer` e `admin` no namespace padrão.
   - Na mesma aba, acesse `https://ajs.dylan.capital/auth/me`: deve retornar `200 OK` com `authenticated: true`, `provider: "google"`, `hosted_domain: "dylan.capital"`, `namespace: "default"` e `scopes: ["read","run","approve","admin"]`.

5. **Testar login de colaborador `@dylan.capital` comum (fora de `AJS_SSO_ADMIN_EMAILS`):**
   - Faça login com uma conta `@dylan.capital` comum.
   - Esperado: no primeiro login recebe automaticamente `viewer` no namespace padrão (`scopes: ["read"]`), visualizando jobs e runs em modo somente leitura.
   - Como admin, em **Admin → Access** (ou via `ajs access grant` / `ajs access revoke`), promova o colaborador para `runner`/`approver` e depois teste revogar `viewer`: a mudança tem efeito imediato (`HIGHER_CONSISTENCY`). Caso todos os papéis sejam revogados, um novo login **não** concede `viewer` novamente (`users.provisioned_at`) e a interface exibe a tela **"No namespace access"**.

6. **Confirmar bloqueio de conta externa / Gmail pessoal:**
   - Tentar autenticar com uma conta `@gmail.com` ou domínio externo deve ser bloqueado pelo Google (app *Interno*) e, em segunda camada pelo `cmd/api` (validação de `hd` e domínio do e-mail), redirecionando para `/?auth_error=domain_not_allowed`.

7. **Testar proteção CSRF e logout:**
   - `POST /auth/logout` sem `X-AJS-CSRF: 1` (ou com `Sec-Fetch-Site: cross-site`) deve retornar `403 Forbidden`.
   - Clicar em **Sign out** na interface envia `POST /auth/logout` com `X-AJS-CSRF: 1`, revoga a sessão no PostgreSQL (`revoked_at`), limpa o cookie e retorna `204 No Content`.

---

## Operação, rotação de segredos e troubleshooting

### Gestão de permissões do dia a dia

- **Via interface (recomendado):** qualquer `admin` do namespace pode conceder e revogar `viewer`, `runner`, `approver` ou `admin` para usuários ou grupos em **Admin → Access**. A API impede que o último `admin` do namespace revogue o próprio acesso (`failed_precondition`).
- **Via CLI (`ajs`):** com um token de API com escopo `admin` no namespace:
  ```bash
  ajs access list
  ajs access grant  --user <USER_UUID> --role approver
  ajs access revoke --user <USER_UUID> --role viewer
  ajs access grant  --group platform-ops --role runner
  ajs access disable <USER_UUID>
  ```
- **Multi-namespace:** colaboradores com permissão `can_read` em mais de um namespace podem alternar o namespace ativo pelo menu do usuário no topo/lateral da UI (`AuthService/SwitchNamespace`).
- **Offboarding:** desativar o colaborador no Google Workspace impede novos logins; para cortar imediatamente qualquer sessão ativa no `agentic-job-scheduler`, execute `ajs access disable <USER_UUID>` (marca `users.disabled_at` e revoga imediatamente todas as sessões em `user_sessions`) e/ou revogue os papéis em **Admin → Access** (efeito imediato graças ao `HIGHER_CONSISTENCY` no OpenFGA). Sessões expiradas ou revogadas há mais de 30 dias são limpas automaticamente em segundo plano pelo `cmd/api`.
- **Grupos OpenFGA:** para gerenciar equipes inteiras, adicione membros ao grupo no `dylan-openfga` (`(user:<uuid>, member, group:eng)`) e conceda o papel ao grupo `eng` em **Admin → Access** ou com `ajs access grant --group eng --role runner`.
- **Saúde da integração:** o status de conectividade do OpenFGA aparece em **Admin → About** (`InsightsService/GetSystemHealth`) e nas métricas Prometheus `ajs_fga_requests_total` / `ajs_fga_request_duration_seconds`.

### Rotação de segredos

- **`AJS_OIDC_GOOGLE_CLIENT_SECRET`:** gere um novo segredo no cliente OAuth do Google Cloud Console, atualize a variável de ambiente do `cmd/api`, conclua o rollout e só então remova o segredo antigo no Console.
- **`AJS_FGA_API_TOKEN`:** adicione o novo token em `OPENFGA_AUTHN_PRESHARED_KEYS` no `dylan-openfga` (mantendo o antigo temporariamente), atualize `AJS_FGA_API_TOKEN` no `cmd/api` + pipelines de `ajs fga sync`, faça o rollout e só então remova o token antigo do `dylan-openfga`.
- **`AJS_SECRET_KEY`:** afeta os fluxos OIDC em andamento nos 5 minutos da troca (sessões existentes no PostgreSQL continuam válidas), **porém também é a chave que cifra webhooks do Slack salvos no banco**. Se rotacionar `AJS_SECRET_KEY`, recadastre os webhooks do Slack de cada namespace via **Admin → Slack** ou `ajs notifications slack set`.

### Erros comuns

| Sintoma / Código | Causa provável | Como resolver |
|---|---|---|
| `redirect_uri_mismatch` na tela do Google | A URI cadastrada no Google Cloud Console não bate exatamente com `<AJS_UI_URL>/auth/callback/google`, ou `AJS_UI_URL` usa `.internal` / IP. | Usar subdomínio real HTTPS (ex.: `https://ajs.dylan.capital`) em `AJS_UI_URL` e cadastrar a URI idêntica no Google Cloud Console. |
| `/?auth_error=domain_not_allowed` | Usuário entrou com conta sem claim `hd` (ou e-mail) correspondente a `AJS_OIDC_GOOGLE_ALLOWED_DOMAINS` (ex.: `@gmail.com`). | Confirmar que o usuário selecionou sua conta `@dylan.capital` e que `dylan.capital` está em `AJS_OIDC_GOOGLE_ALLOWED_DOMAINS`. |
| `/?auth_error=invalid_state` | Cookie de estado OIDC expirou (> 5 min), foi removido pelo proxy ou réplicas de `cmd/api` possuem `AJS_SECRET_KEY` diferentes. | Garantir a mesma `AJS_SECRET_KEY` em todas as réplicas e que o proxy preserva `Cookie`/`Set-Cookie` sobre HTTPS. |
| `/?auth_error=account_disabled` | Conta do usuário foi desativada em `users.disabled_at`. | Reativar somente se autorizado pela equipe de segurança/admin. |
| `/?auth_error=account_conflict` | Novo par `(provider, sub)` tentou autenticar com um e-mail já vinculado a outro usuário (auto-link por e-mail é bloqueado por segurança). | Verificar `users` / `user_identities` com o time de Ops antes de qualquer ajuste manual. |
| Tela *"No namespace access"* após login | O usuário teve seus papéis revogados no OpenFGA após o primeiro login (como `provisioned_at` já está preenchido, `viewer` não é re-concedido). | Um `admin` deve conceder o papel adequado em **Admin → Access** ou via `ajs access grant`. |
| `unavailable` / `503 permission service unavailable` | `cmd/api` não alcança `AJS_FGA_URL` ou `AJS_FGA_API_TOKEN` foi rejeitado pelo `dylan-openfga` (*fail-closed*). | Verificar conectividade de rede, `AJS_FGA_URL`, validade de `AJS_FGA_API_TOKEN` e os logs JSON de `cmd/api`. |
| `403 Forbidden` em `POST /auth/logout` ou `permission_denied` em RPCs com cookie | Proteção anti-CSRF bloqueou a requisição (header `X-AJS-CSRF: 1` / `Connect-Protocol-Version` ausente ou `Sec-Fetch-Site: cross-site`). | Garantir chamadas `same-origin` e que o proxy preserva os headers `Connect-Protocol-Version`, `X-AJS-CSRF` e `Sec-Fetch-Site`. |
| `cmd/api` recusa iniciar | Configuração SSO incompleta (ex.: `CLIENT_ID` sem `CLIENT_SECRET`, `ALLOWED_DOMAINS`/`AJS_SECRET_KEY`/`AJS_UI_URL`/`AJS_FGA_URL` ausentes, `AJS_SECRET_KEY` != 32 bytes, `AJS_FGA_STORE_ID` vazio com `AUTO_SYNC=false`, ou `AJS_SESSION_MAX_AGE < AJS_SESSION_TTL`). | Consultar o erro de inicialização nos logs JSON de `cmd/api` e conferir todas as variáveis obrigatórias da tabela do Passo 4. |
