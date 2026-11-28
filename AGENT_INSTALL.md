# Agent install guide

Machine-oriented install steps for `plane-ce-mcp`, a Plane Community Edition MCP server.
Fetch this file raw and follow it in order:

```bash
curl -fsSL https://raw.githubusercontent.com/kurosann/plane-ce-mcp/main/AGENT_INSTALL.md
```

**Done means:** the binary runs, `-list-tools` returns 83 tools, one `mcpServers.plane`
entry is merged into the client config with the user's credentials, the client is reloaded,
and `get_me` returns the user's account. Nothing below requires writing to Plane.

## Rules

- Never invent `PLANE_BASE_URL`, `PLANE_WORKSPACE_SLUG`, a project UUID or a token. Ask.
- Never print a token, password or cookie. Never write one into the repository, a commit,
  a log file or the chat.
- Merge into the client config; do not replace other `mcpServers` entries.
- Do not verify the install with write tools (create/delete/archive). Use `get_me`.
- If a gate below fails, stop and report it. Do not "fix" it by guessing, and do not skip a
  gate to reach the config step.

## 1. Detect the platform

```bash
uname -s     # Darwin | Linux | MINGW64_NT-* / MSYS_NT-* (= Windows)
uname -m     # x86_64 | arm64
```

```powershell
$env:PROCESSOR_ARCHITECTURE   # AMD64 | ARM64   (Windows)
```

Only these combinations have release assets: `darwin/amd64`, `darwin/arm64`,
`linux/amd64`, `linux/arm64`, `windows/amd64`, `windows/arm64`. Anything else must be built
from source (step 2d).

## 2. Install

### 2a. macOS / Linux (no Go needed)

Download the script first, then run it. Piping straight into `sh` executes a truncated script
when the connection drops mid-stream:

```bash
tmp="${TMPDIR:-/tmp}/plane-mcp-install.sh"
curl -fsSL --retry 5 --retry-delay 2 --retry-all-errors \
  -o "$tmp" https://raw.githubusercontent.com/kurosann/plane-ce-mcp/main/scripts/install.sh
sh "$tmp"                        # installs $HOME/.local/bin/plane-mcp
```

The script resolves the latest tag, downloads the archive, verifies `checksums.txt`, and
prints `installed <path> (<version>)`. Options:

```bash
sh "$tmp" --version v1.0.2           # pin a tag for reproducible installs
sh "$tmp" --prefix /usr/local/bin    # system-wide (may need sudo)
```

Pin a version whenever the caller needs a known-good build; otherwise the newest release is
used.

### 2b. Windows (PowerShell)

`scripts/install.sh` is POSIX shell only and exits with `unsupported OS` on Windows, including
Git Bash. Install the zip explicitly:

```powershell
$ProgressPreference = "SilentlyContinue"   # the progress bar makes Invoke-WebRequest crawl
$repo = "kurosann/plane-ce-mcp"
$rel  = Invoke-RestMethod "https://api.github.com/repos/$repo/releases/latest"
$tag  = $rel.tag_name                      # e.g. v1.0.2
$ver  = $tag.TrimStart("v")
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
$zip  = "plane-mcp_${ver}_windows_$arch.zip"
$base = "https://github.com/$repo/releases/download/$tag"

$dir = "$env:LOCALAPPDATA\Programs\plane-mcp"
New-Item -ItemType Directory -Force -Path $dir | Out-Null

Invoke-WebRequest "$base/$zip" -OutFile "$env:TEMP\$zip"
Invoke-WebRequest "$base/checksums.txt" -OutFile "$env:TEMP\checksums.txt"

$want = (Select-String -Path "$env:TEMP\checksums.txt" -Pattern ([regex]::Escape($zip))).Line.Split(" ")[0]
$have = (Get-FileHash "$env:TEMP\$zip" -Algorithm SHA256).Hash.ToLower()
if (-not $want -or $have -ne $want) { throw "checksum mismatch for $zip" }

Expand-Archive "$env:TEMP\$zip" -DestinationPath $dir -Force
& "$dir\plane-mcp.exe" -version            # must print the version
```

The binary is a native `PE32+` console executable, statically linked (`CGO_ENABLED=0`), so it
needs no runtime or Go install. `$dir` above is the install path to use in the config.

### 2c. Go available (any OS)

```bash
GOWORK=off go install github.com/kurosann/plane-ce-mcp/cmd/plane-mcp@v1.0.2
"$(go env GOPATH)/bin/plane-mcp" -version
```

Set `GOWORK=off` whenever the current directory or a parent has a `go.work` that does not
include this module, otherwise the build fails with a workspace error. `go install` cannot
pass linker flags, so the binary reports the module version it was installed from.

### 2d. From a clone (last resort)

```bash
git clone https://github.com/kurosann/plane-ce-mcp.git
cd plane-ce-mcp
./scripts/install.sh --from-source        # GOWORK=off is applied internally
```

### If the download fails

Try in this order and stop at the first success:

1. Retry the same command; transient `curl: (28)` timeouts are common on thin networks.
2. Resolve the tag through the API instead of the HTML redirect:
   `curl -fsSL https://api.github.com/repos/kurosann/plane-ce-mcp/releases/latest`
   then pass `--version v<tag>` explicitly.
3. If `github.com` is unreachable but `api.github.com` works, fetch the asset by API id with
   `-H "Accept: application/octet-stream"`:
   `curl -fsSL -H "Accept: application/octet-stream" -o <file> https://api.github.com/repos/kurosann/plane-ce-mcp/releases/assets/<id>`
   Get `<id>` from the `assets[].url` field of the release JSON, then verify the checksum.
4. Use step 2c or 2d if a toolchain is present.

Do not install a binary whose checksum you could not verify.

## 3. Verify the binary (no credentials)

```bash
BIN="$HOME/.local/bin/plane-mcp"          # or the path from step 2
"$BIN" -version                            # prints a version such as 1.0.2
"$BIN" -list-tools | jq 'length'           # must print 83
"$BIN" -list-tools | python3 -c 'import json,sys;print(len(json.load(sys.stdin)))'   # 83
```

On Windows:

```powershell
(& "$dir\plane-mcp.exe" -list-tools | ConvertFrom-Json).Count   # must print 83
```

`-list-tools` emits a JSON **array** and needs no credentials. Do not count with
`grep -c '"name"'`: `name` also appears inside every `input_schema`, so that command prints a
larger number and a correct install looks broken.

Both commands must succeed before touching any config.

## 4. Collect connection values

Read what already exists in the environment or in an existing MCP config first; ask the user
only for what is still missing.

| Variable | Required | Where it comes from |
| --- | --- | --- |
| `PLANE_BASE_URL` | yes | Plane origin, e.g. `https://plane.example.com` |
| `PLANE_API_KEY` | yes | Plane → Settings → Personal Access Tokens |
| `PLANE_WORKSPACE_SLUG` | yes | the slug in the Plane URL |
| `PLANE_PROJECT_ID` | no | default project for tools that omit `project_id` |
| `PLANE_SESSION_EMAIL` / `PLANE_SESSION_PASSWORD` | no | needed only by page/archive tools |
| `PLANE_MCP_READ_ONLY` | no | `true` blocks every write tool |

Prefer putting the token in the client's `env` block or in a secret store over exporting it in
a shell that gets logged.

## 5. Write the client config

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

On Windows the `command` needs an absolute path with escaped backslashes, or forward slashes:

```json
"command": "C:\\Users\\you\\AppData\\Local\\Programs\\plane-mcp\\plane-mcp.exe"
```

Keep the existing JSON intact, add or update only the `plane` key, and make sure the file still
parses (`jq . <file>` or `Get-Content <file> | ConvertFrom-Json`). Common locations:

| Client | File |
| --- | --- |
| Claude Desktop (macOS) | `~/Library/Application Support/Claude/claude_desktop_config.json` |
| Claude Desktop (Windows) | `%APPDATA%\Claude\claude_desktop_config.json` |
| Claude Code | `~/.claude.json` (`%USERPROFILE%\.claude.json`), or `claude mcp add plane -e PLANE_BASE_URL=... -- <path>/plane-mcp` |
| Cursor | `~/.cursor/mcp.json` (`%USERPROFILE%\.cursor\mcp.json`) |
| MiniMax Code | `~/.minimax/mcp.json` (`%USERPROFILE%\.minimax\mcp.json`) |
| Cline / other VS Code forks | the extension's `mcpServers` setting |

HTTP mode (one process, several clients):

```bash
"$BIN" -transport http -addr 127.0.0.1:8080 -token "$TOKEN"
```

```json
{ "mcpServers": { "plane": { "type": "http", "url": "http://127.0.0.1:8080/mcp",
  "headers": { "Authorization": "Bearer <token>" } } } }
```

Binding to anything other than `127.0.0.1` without `-token` leaves the server unauthenticated.

## 6. Reload and verify

Restart or reload the MCP client, then call `get_me`. A correct install returns the user's
email and workspace. `list_projects` should return the workspace's projects. If `get_me`
returns a configuration error, one required variable is missing from the `env` block; if it
returns 401/403, the token or workspace slug is wrong. Report which one it is.

## 7. Report

State: platform, install path, `-version` output, tool count, config file edited, and whether
`get_me` succeeded. For credentials, say "configured" only — never echo values.

## Uninstall

```bash
rm "$HOME/.local/bin/plane-mcp"
```

```powershell
Remove-Item -Recurse "$env:LOCALAPPDATA\Programs\plane-mcp"
```

Then remove the `plane` entry from `mcpServers`. The program stores no state of its own.

## Full documentation

- Client-by-client setup, HTTP deployment, troubleshooting: [docs/INSTALL.md](docs/INSTALL.md)
- CE capability boundaries and measured behaviour: [docs/CE-COMPAT.md](docs/CE-COMPAT.md)