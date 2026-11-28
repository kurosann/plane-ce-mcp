# Agent install guide

Machine-oriented install steps for `plane-ce-mcp`, a Plane Community Edition MCP server.
Fetch this file raw and follow it in order:

```bash
curl -fsSL https://raw.githubusercontent.com/kurosann/plane-ce-mcp/main/AGENT_INSTALL.md
```

TL;DR: install the binary, verify it without credentials, ask the user for the three
connection values, merge one `mcpServers` entry, reload the client, call `get_me`.

## Rules

- Never invent `PLANE_BASE_URL`, `PLANE_WORKSPACE_SLUG`, a project UUID or a token. Ask.
- Never print a token, password or cookie. Never write one into the repository, a commit,
  a log file or the chat.
- Merge into the client config; do not replace other `mcpServers` entries.
- Do not verify the install with write tools (create/delete/archive). Use `get_me`.
- If a verification gate below fails, stop and report it. Do not "fix" it by guessing.

## 1. Install

macOS / Linux, no Go needed:

```bash
curl -fsSL https://raw.githubusercontent.com/kurosann/plane-ce-mcp/main/scripts/install.sh | sh
```

Installs to `$HOME/.local/bin/plane-mcp` and verifies the release checksum. Useful flags:

```bash
# pin a version (recommended for reproducibility)
curl -fsSL .../scripts/install.sh | sh -s -- --version v1.0.0

# system-wide
curl -fsSL .../scripts/install.sh | sh -s -- --prefix /usr/local/bin
```

If the machine already has Go 1.22+ and the repo is cloned:

```bash
./scripts/install.sh --from-source
```

Windows: download the `windows_amd64.zip` (or `windows_arm64.zip`) from
<https://github.com/kurosann/plane-ce-mcp/releases> and put `plane-mcp.exe` on `PATH`.

## 2. Verify the binary (no credentials)

```bash
"$HOME/.local/bin/plane-mcp" -version    # prints a version, e.g. 1.0.0
"$HOME/.local/bin/plane-mcp" -list-tools | grep -c '"name"'   # must print 83
```

Both must succeed before touching any config. `-list-tools` needs no credentials by design.

## 3. Collect connection values

Ask the user for what is missing; read what already exists in the environment or in an
existing MCP config first.

| Variable | Required | Where it comes from |
| --- | --- | --- |
| `PLANE_BASE_URL` | yes | Plane origin, e.g. `https://plane.example.com` |
| `PLANE_API_KEY` | yes | Plane → Settings → Personal Access Tokens |
| `PLANE_WORKSPACE_SLUG` | yes | the slug in the Plane URL |
| `PLANE_PROJECT_ID` | no | default project for tools that omit `project_id` |
| `PLANE_SESSION_EMAIL` / `PLANE_SESSION_PASSWORD` | no | needed only by page/archive tools |
| `PLANE_MCP_READ_ONLY` | no | `true` blocks every write tool |

## 4. Write the client config

stdio entry (recommended):

```json
{
  "mcpServers": {
    "plane": {
      "command": "/Users/you/.local/bin/plane-mcp",
      "args": [],
      "env": {
        "PLANE_BASE_URL": "https://plane.example.com",
        "PLANE_API_KEY": "<token>",
        "PLANE_WORKSPACE_SLUG": "my-workspace"
      }
    }
  }
}
```

Keep the existing JSON intact, add or update only the `plane` key, and validate the file
parses before saving. Common locations:

| Client | File |
| --- | --- |
| Claude Desktop (macOS) | `~/Library/Application Support/Claude/claude_desktop_config.json` |
| Claude Code | `~/.claude.json`, or `claude mcp add plane -e PLANE_BASE_URL=... -- /path/plane-mcp` |
| Cursor | `~/.cursor/mcp.json` |
| MiniMax Code | `~/.minimax/mcp.json` |
| Cline / other VS Code forks | the extension's `mcpServers` setting |

HTTP mode (one process, several clients):

```bash
"$HOME/.local/bin/plane-mcp" -transport http -addr 127.0.0.1:8080 -token "$TOKEN"
```

```json
{ "mcpServers": { "plane": { "type": "http", "url": "http://127.0.0.1:8080/mcp",
  "headers": { "Authorization": "Bearer <token>" } } } }
```

## 5. Reload and verify

Restart or reload the MCP client, then call `get_me`. A correct install returns the user's
email and workspace. `list_projects` should return the workspace's projects.

## 6. Report

State: install path, `-version` output, tool count, config file edited, and whether
`get_me` succeeded. For credentials, say "configured" only — never echo values.

## Uninstall

```bash
rm "$HOME/.local/bin/plane-mcp"
```

Then remove the `plane` entry from `mcpServers`. The program stores no state of its own.

## Full documentation

- Client-by-client setup, HTTP deployment, troubleshooting: [docs/INSTALL.md](docs/INSTALL.md)
- CE capability boundaries and measured behaviour: [docs/CE-COMPAT.md](docs/CE-COMPAT.md)