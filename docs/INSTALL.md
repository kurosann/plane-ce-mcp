# 安装与部署

`plane-mcp` 是一个单文件可执行程序，没有运行时依赖。装好之后把它写进 MCP 客户端的配置即可。

- [30 秒安装](#30-秒安装)
- [配置凭据](#配置凭据)
- [接入 MCP 客户端](#接入-mcp-客户端)
- [验证](#验证)
- [给 agent 的安装指令](#给-agent-的安装指令)
- [部署成 HTTP 服务](#部署成-http-服务)
- [排错](#排错)
- [卸载](#卸载)

## 30 秒安装

### 方式一：安装脚本（推荐，macOS / Linux）

```bash
tmp="${TMPDIR:-/tmp}/plane-mcp-install.sh"
curl -fsSL --retry 5 --retry-delay 2 --retry-all-errors \
  -o "$tmp" https://raw.githubusercontent.com/kurosann/plane-ce-mcp/main/scripts/install.sh
sh "$tmp"
```

先把脚本落盘再执行：`curl ... | sh` 在网络断流时会执行半截脚本，报错也看不出是传输问题。脚本会：
识别 OS/CPU → 下载对应 release 包 → 用 `checksums.txt` 校验 SHA-256 → 安装到
`$HOME/.local/bin/plane-mcp`。可用参数：

```bash
# 指定版本与安装目录
sh "$tmp" --version v1.0.2 --prefix /usr/local/bin

# 已经克隆了仓库，从源码构建（需要 Go 1.22+）
./scripts/install.sh --from-source
```

| 参数 / 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `--version` / `PLANE_MCP_VERSION` | `latest` | 要安装的 tag，带不带 `v` 都行 |
| `--prefix` / `PLANE_MCP_PREFIX` | `$HOME/.local/bin` | 安装目录 |
| `--from-source` | — | 不下载 release，直接构建当前克隆 |
| `PLANE_MCP_REPO` | `kurosann/plane-ce-mcp` | fork 之后改成自己的 `owner/repo` |
| `PLANE_MCP_SOURCE_DIR` | 当前目录 | `--from-source` 时的仓库根 |

脚本不会写任何配置文件，也不会读取或保存凭据。

### 方式二：go install

```bash
go install github.com/kurosann/plane-ce-mcp/cmd/plane-mcp@latest
```

装到 `$(go env GOPATH)/bin`。如果你在某个 Go workspace 里执行且它不包含本模块，前面加
`GOWORK=off`。`go install` 无法传 `-ldflags`，此时 `plane-mcp -version` 报的是这次安装的模块
版本（不是编译期默认值）。

### 方式三：手动下载

到 [Releases](https://github.com/kurosann/plane-ce-mcp/releases) 下载对应平台的包：

| 文件 | 平台 |
| --- | --- |
| `plane-mcp_<version>_darwin_arm64.tar.gz` | Apple Silicon Mac |
| `plane-mcp_<version>_darwin_amd64.tar.gz` | Intel Mac |
| `plane-mcp_<version>_linux_amd64.tar.gz` | Linux x86_64 |
| `plane-mcp_<version>_linux_arm64.tar.gz` | Linux arm64 |
| `plane-mcp_<version>_windows_amd64.zip` | Windows x86_64 |
| `plane-mcp_<version>_windows_arm64.zip` | Windows arm64 |

校验（可选但建议）：

```bash
shasum -a 256 -c checksums.txt --ignore-missing
```

Windows 没有 `shasum`，用 `Get-FileHash` 对比 `checksums.txt` 里对应行，完整命令见
[AGENT_INSTALL.md](../AGENT_INSTALL.md) 第 2b 节。

### 方式四：从源码构建

```bash
git clone https://github.com/kurosann/plane-ce-mcp.git
cd plane-ce-mcp
GOWORK=off go build -trimpath -o plane-mcp ./cmd/plane-mcp
```

`GOWORK=off` 不是可有可无的：本仓库常常被放在一个不含它的父级 `go.work` 里，不加这个环境
变量时构建会直接失败。

## 配置凭据

至少要三个环境变量：

```bash
export PLANE_BASE_URL=https://plane.example.com   # 粘带 /api/v1 的 URL 也行，会自动归一化
export PLANE_API_KEY=plane_pat_xxx                # Plane → Settings → Personal Access Tokens
export PLANE_WORKSPACE_SLUG=my-workspace          # Plane URL 里的 workspace slug
```

可选项：

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `PLANE_PROJECT_ID` | 空 | 默认项目；不配时项目级工具必须显式传 `project_id` |
| `PLANE_SESSION_EMAIL` / `PLANE_SESSION_PASSWORD` | 空 | 页面、归档类工具需要；不配时这些工具会返回配置提示而不是 401 |
| `PLANE_SESSION_COOKIE` | 空 | 直接复用浏览器的 `session-id`，可代替账号密码 |
| `PLANE_MCP_READ_ONLY` | `false` | `true` 时所有写工具直接拒绝 |
| `PLANE_MCP_TIMEOUT` | `45s` | 单请求超时 |
| `PLANE_MCP_DEBUG` | `false` | 打印请求日志（不含查询串与凭据） |

## 接入 MCP 客户端

### stdio（本地进程，最常用）

```json
{
  "mcpServers": {
    "plane": {
      "command": "/Users/you/.local/bin/plane-mcp",
      "args": [],
      "env": {
        "PLANE_BASE_URL": "https://plane.example.com",
        "PLANE_API_KEY": "plane_pat_xxx",
        "PLANE_WORKSPACE_SLUG": "my-workspace",
        "PLANE_PROJECT_ID": "00000000-0000-0000-0000-000000000000"
      }
    }
  }
}
```

配置文件位置因客户端而异：

| 客户端 | 文件 |
| --- | --- |
| Claude Desktop | `~/Library/Application Support/Claude/claude_desktop_config.json`（macOS） |
| Claude Code | `~/.claude.json`，或 `claude mcp add plane -e PLANE_BASE_URL=... -e PLANE_API_KEY=... -- /path/plane-mcp` |
| Cursor | `~/.cursor/mcp.json` |
| Cline / 其它 VS Code 扩展 | 各自的 `mcpServers` 设置 |
| MiniMax Code | `~/.minimax/mcp.json` 的 `mcpServers` |

示例文件也在仓库里：[examples/mcp-stdio.json](../examples/mcp-stdio.json)。

### HTTP（一个进程服务多个客户端）

```bash
plane-mcp -transport http -addr 127.0.0.1:8080 -token "$(openssl rand -hex 24)"
```

客户端：

```json
{
  "mcpServers": {
    "plane": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp",
      "headers": { "Authorization": "Bearer <token>" }
    }
  }
}
```

HTTP 模式支持按请求覆盖身份：`X-API-Key` 覆盖 `PLANE_API_KEY`，`X-Workspace-Slug` 覆盖
workspace。`-token` 为空时服务端不做鉴权，只建议在回环地址上这么用。

## 验证

```bash
plane-mcp -version                 # 版本号，例如 1.0.2
plane-mcp -list-tools | jq 'length'                              # 应为 83
plane-mcp -list-tools | python3 -c 'import json,sys;print(len(json.load(sys.stdin)))'   # 83
```

`-list-tools` 输出的是 JSON 数组，且 `name` 也出现在每个 `input_schema` 里，所以不要用
`grep -c '"name"'` 计数——那会得到大于 83 的数字，让正常安装看起来是坏的。

`-list-tools` 不需要凭据，适合在配置客户端之前确认二进制能跑。

真正连 Plane 的验证：在客户端里调用 `get_me`（只读），返回你的邮箱与 workspace 即可。再调
`list_projects` 应该看到项目列表。

## 给 agent 的安装指令

远程 agent 可以直接抓取仓库根目录的 [AGENT_INSTALL.md](../AGENT_INSTALL.md)：

```bash
curl -fsSL https://raw.githubusercontent.com/kurosann/plane-ce-mcp/main/AGENT_INSTALL.md
```

或者把下面这段直接交给 agent（Claude Code / Cursor / MCode 等），它包含边界，避免 agent 自己编造
地址或把 token 写进仓库：

```text
在这个机器上安装并配置 plane-ce-mcp（Plane CE 的 MCP 服务器）。

1. 识别 OS 与 CPU 架构。有发布资产的组合只有 darwin/linux/windows × amd64/arm64，
   其它平台只能从源码构建。
2. macOS/Linux 装到 $HOME/.local/bin：先把脚本落盘再执行，弱网下 `curl | sh` 会执行半截：
   curl -fsSL --retry 5 --retry-delay 2 --retry-all-errors \
     -o /tmp/plane-mcp-install.sh https://raw.githubusercontent.com/kurosann/plane-ce-mcp/main/scripts/install.sh
   sh /tmp/plane-mcp-install.sh
   需要可复现就加 --version v1.0.2；需要系统级安装加 --prefix /usr/local/bin。
3. Windows 不能用这个脚本（POSIX shell only，Git Bash 也不行）：按 AGENT_INSTALL.md 第 2b 节
   的 PowerShell 流程下载 windows_amd64.zip 或 windows_arm64.zip，用 Get-FileHash 校验后解压。
4. 脚本或网络都不可用时，用 go install github.com/kurosann/plane-ce-mcp/cmd/plane-mcp@v1.0.2；
   在有 go.work 的目录里必须加 GOWORK=off。不要跳过校验装来历不明的二进制。
5. 运行 plane-mcp -version 和 plane-mcp -list-tools，确认版本可执行、工具数为 83。
   计数用 `-list-tools | jq 'length'` 或等价的 JSON 解析；不要用 `grep -c '"name"'`，
   那个会得到更大的数字。这一步不需要凭据；如果失败，先解决安装问题，不要继续写配置。
6. 凭据只能来自用户已有的环境变量或已有 MCP 配置：
   PLANE_BASE_URL、PLANE_API_KEY、PLANE_WORKSPACE_SLUG，可选 PLANE_PROJECT_ID。
   缺哪个就问用户，不要猜测 URL、workspace slug 或 token；不要把 token 回显到聊天、
   写进仓库文件或提交记录。
7. 把服务器写进当前客户端的 mcpServers 配置，键名 plane，command 用绝对路径
   $HOME/.local/bin/plane-mcp（Windows 用解压出的 plane-mcp.exe 绝对路径），env 里放第 6 步的
   变量。合并已有配置，不要覆盖其它服务器；写完后校验 JSON 合法。
8. 重启/重载 MCP 客户端，调用 get_me（只读）确认能连上；不要用创建或删除类工具做安装验证。
9. 汇报：安装路径、版本、工具数、配置文件路径、get_me 的结果。凭据只说“已配置”，不打印值。
```

完整、可直接执行的版本（含 Windows PowerShell 流程与失败回退）在
[AGENT_INSTALL.md](../AGENT_INSTALL.md)。

最小可自动化版本（凭据由调用方注入，脚本本身不读取）：

```bash
tmp="${TMPDIR:-/tmp}/plane-mcp-install.sh"
curl -fsSL --retry 5 --retry-delay 2 --retry-all-errors \
  -o "$tmp" https://raw.githubusercontent.com/kurosann/plane-ce-mcp/main/scripts/install.sh
sh "$tmp" --prefix "$HOME/.local/bin"
"$HOME/.local/bin/plane-mcp" -version
"$HOME/.local/bin/plane-mcp" -list-tools | jq 'length'
```

## 部署成 HTTP 服务

单用户本机用 stdio 就够了。要让多个客户端或团队共用，跑 HTTP 并用 systemd 托管：

```ini
# /etc/systemd/system/plane-mcp.service
[Unit]
Description=Plane CE MCP server
After=network-online.target

[Service]
User=plane
Environment=PLANE_BASE_URL=https://plane.example.com
Environment=PLANE_WORKSPACE_SLUG=my-workspace
EnvironmentFile=/etc/plane-mcp.env        # 放 PLANE_API_KEY 与 PLANE_MCP_HTTP_TOKEN
ExecStart=/usr/local/bin/plane-mcp -transport http -addr 127.0.0.1:8080
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now plane-mcp
```

要点：

- 绑定 `127.0.0.1`，前面放 nginx/Caddy 做 TLS；需要对外时不要裸奔 `0.0.0.0`。
- 一定要设 `-token` 或 `PLANE_MCP_HTTP_TOKEN`，否则拿到端口的人就能读写你的 Plane。
- 一个进程只对应一个 workspace 身份；多账号请各起一个进程（不同端口/路径）。

## 排错

| 现象 | 原因与处理 |
| --- | --- |
| `plane-mcp: command not found` | `$HOME/.local/bin` 不在 PATH：`export PATH="$HOME/.local/bin:$PATH"` |
| `unsupported OS/architecture` | 脚本只覆盖 macOS/Linux；Windows 用手动下载的 zip |
| `checksum mismatch` | 下载被截断或代理改写了内容；重试，或手动下载后自行校验 |
| `no release asset ...` | 该 tag 还没发布对应平台，或仓库私有；检查 Releases |
| 构建报 workspace 相关错误 | 加 `GOWORK=off` |
| `configuration error: required: ...` | 三个必填环境变量没传进 MCP 配置的 `env` |
| 401 / 403 | PAT 失效、workspace slug 不对，或该账号不在这个 workspace |
| 页面/归档工具返回配置提示 | 需要 `PLANE_SESSION_EMAIL`/`PLANE_SESSION_PASSWORD` 或 `PLANE_SESSION_COOKIE` |
| 偶发 429 | CE 用 `200 + error_code:5900` 伪装限流，客户端已自动退避重试；持续失败说明确实被限 |

## 卸载

```bash
rm "$HOME/.local/bin/plane-mcp"
```

再从客户端的 `mcpServers` 里删掉 `plane` 条目即可。程序不写缓存、数据库或其它状态。