# plane-ce-mcp

Plane 社区版（Community Edition）的 MCP 服务器，纯 Go 实现、零第三方依赖，覆盖参考实现
[`tancou/plane-mcp-server-ce`](https://github.com/tancou/plane-mcp-server-ce) 在 CE 上真实可用的全部能力，
并提供额外的页面（Pages）工具。

- **83 个工具**：项目、状态、标签、周期、模块、收件箱、工作项、评论、链接、活动、附件、关系、页面
- **两种传输**：本地 `stdio`，或 `Streamable HTTP`（`/mcp`，支持按请求传凭据）
- **只读模式**：一个开关拦掉所有写工具
- **失败可见**：路径缺尾斜杠、被网关限流、写请求被重定向成 GET 等 CE 陷阱都不会静默成功，限流自动退避重试
- **输入不信任**：所有标识符先校验再拼路径（拒绝 `..`、`/`、`?`），预签名 URL 的查询串不会进入错误文本与日志
- **只用标准库**：`go build` 不需要拉取任何外部依赖

> 只实现 CE 上验证过可用的能力。参考实现里那些在 CE 返回 404 的工具（initiatives、milestones、
> roles、worklogs、features、estimates、work item types/properties、PQL 结构化过滤）没有注册，理由和
> 证据见 [docs/CE-COMPAT.md](docs/CE-COMPAT.md)。

## 安装

macOS / Linux 一行安装（下载 release、校验 SHA-256、装到 `$HOME/.local/bin`）。先把脚本落盘
再执行，弱网下 `curl | sh` 会跑到半截：

```bash
tmp="${TMPDIR:-/tmp}/plane-mcp-install.sh"
curl -fsSL --retry 5 --retry-delay 2 --retry-all-errors \
  -o "$tmp" https://raw.githubusercontent.com/kurosann/plane-ce-mcp/main/scripts/install.sh
sh "$tmp"                        # 加 --version v1.0.2 可固定版本
```

或者用 Go 工具链（在有 `go.work` 的目录里要加 `GOWORK=off`）：

```bash
go install github.com/kurosann/plane-ce-mcp/cmd/plane-mcp@v1.0.2
```

Windows 不能用这个脚本（POSIX shell only）：到 Releases 下载 `windows_amd64.zip` 或
`windows_arm64.zip`，PowerShell 完整步骤见 [AGENT_INSTALL.md](AGENT_INSTALL.md) 第 2b 节。
指定版本、接入各客户端、给 agent 的安装指令、HTTP 部署与排错，见
[docs/INSTALL.md](docs/INSTALL.md)。远程 agent 可以直接抓取
[AGENT_INSTALL.md](AGENT_INSTALL.md)（`curl -fsSL https://raw.githubusercontent.com/kurosann/plane-ce-mcp/main/AGENT_INSTALL.md`）。

## 从源码运行

```bash
cd plane-ce-mcp
GOWORK=off go build -o plane-mcp ./cmd/plane-mcp
./plane-mcp -list-tools          # 免凭据打印工具目录
```

配置（至少前三个）：

```bash
export PLANE_BASE_URL=https://plane.example.com
export PLANE_API_KEY=plane_pat_xxxxxxxx      # Plane → 设置 → Personal Access Token
export PLANE_WORKSPACE_SLUG=my-workspace     # Plane URL 里的 workspace slug
export PLANE_PROJECT_ID=00000000-0000-0000-0000-000000000000   # 可选，工具的默认项目
```

启动：

```bash
./plane-mcp                      # stdio（默认）
./plane-mcp -transport http -addr 127.0.0.1:8080 -token s3cret
```

## 接入 MCP 客户端

Claude Code：

```bash
claude mcp add plane -- /absolute/path/plane-mcp
```

或直接写配置文件。通用 `mcpServers` 形式（Claude Desktop / Cursor / Cline 等）：

```json
{
  "mcpServers": {
    "plane": {
      "command": "/absolute/path/to/plane-mcp",
      "env": {
        "PLANE_BASE_URL": "https://plane.example.com",
        "PLANE_API_KEY": "plane_pat_xxxxxxxx",
        "PLANE_WORKSPACE_SLUG": "my-workspace",
        "PLANE_PROJECT_ID": "00000000-0000-0000-0000-000000000000",
        "PLANE_SESSION_EMAIL": "you@example.com",
        "PLANE_SESSION_PASSWORD": "your-password"
      }
    }
  }
}
```

会话凭据（`PLANE_SESSION_EMAIL` / `PLANE_SESSION_PASSWORD`）只有页面和归档类工具需要；不配也能用
其余工具，需要时工具会返回明确提示而不是 401/404。

完整示例见 [`examples/`](examples)：
[`mcp-stdio.json`](examples/mcp-stdio.json)、[`mcp-http.json`](examples/mcp-http.json)、
[`.env.example`](examples/.env.example)。

HTTP 传输：

```json
{
  "mcpServers": {
    "plane": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp",
      "headers": { "Authorization": "Bearer s3cret" }
    }
  }
}
```

`/mcp` 支持两种按请求覆盖凭据的头部，适合一个进程服务多个 Plane 账号：

| 头部 | 含义 |
| --- | --- |
| `X-API-Key` | 替换 `PLANE_API_KEY` |
| `X-Workspace-Slug` | 替换 `PLANE_WORKSPACE_SLUG` |

`Authorization: Bearer <token>` 是进程级保护，`-token` 为空则关闭。健康检查：`GET /healthz`。

**按请求覆盖只对 PAT 工具生效。** 浏览器会话（登录态）在进程启动时绑定到一个账号和一个工作区，
无法按请求切换，所以页面与归档类工具遇到 `X-API-Key` 或与启动工作区不一致的 `X-Workspace-Slug` 时
会直接报错说明原因，而不是悄悄用启动账号去操作别人要求的工作区。需要在多账号下用这些工具时，
为每个账号各起一个进程（各自的 `PLANE_SESSION_EMAIL`/`PLANE_SESSION_PASSWORD`）。

## 环境变量

| 变量 | 必填 | 默认 | 说明 |
| --- | --- | --- | --- |
| `PLANE_BASE_URL` | ✅ | — | Plane 站点地址，粘贴带 `/api/v1` 的 URL 也能自动归一化 |
| `PLANE_API_KEY` | ✅ | — | Personal Access Token，走 `X-API-Key` |
| `PLANE_WORKSPACE_SLUG` | ✅ | — | workspace slug |
| `PLANE_PROJECT_ID` | — | 空 | 默认项目；缺省时项目级工具必须显式传 `project_id` |
| `PLANE_SESSION_EMAIL` | — | 空 | 页面/归档工具所需会话的登录邮箱 |
| `PLANE_SESSION_PASSWORD` | — | 空 | 登录密码 |
| `PLANE_SESSION_COOKIE` | — | 空 | 直接复用浏览器里的 `session-id`，可代替账号密码 |
| `PLANE_MCP_READ_ONLY` | — | `false` | 只读模式，写工具直接拒绝 |
| `PLANE_MCP_TIMEOUT` | — | `45s` | 单请求超时，支持 `30s` 或纯秒数 |
| `PLANE_MCP_DEBUG` | — | `false` | 打印请求日志（不含查询串与凭据） |
| `PLANE_MCP_TRANSPORT` / `PLANE_MCP_ADDR` / `PLANE_MCP_HTTP_TOKEN` | — | `stdio` / `127.0.0.1:8080` / 空 | 等价于对应命令行参数 |

## 工具清单

**项目与成员**：`get_me`、`list_projects`、`retrieve_project`、`create_project`、`update_project`、
`delete_project`、`manage_project_archive`、`get_workspace_members`、`get_project_members`

**状态与标签**：`list_states`、`retrieve_state`、`create_state`、`update_state`、`delete_state`；
`list_labels`、`retrieve_label`、`create_label`、`update_label`、`delete_label`

**周期**：`list_cycles`、`retrieve_cycle`、`create_cycle`、`update_cycle`、`delete_cycle`、`complete_cycle`、
`manage_cycle_archive`、`list_cycle_work_items`、`manage_cycle_work_items`、`transfer_cycle_work_items`

**模块**：`list_modules`、`retrieve_module`、`create_module`、`update_module`、`delete_module`、
`manage_module_archive`、`list_module_work_items`、`manage_module_work_items`

**工作项**：`list_work_items`、`retrieve_work_item`、`retrieve_work_item_by_identifier`、`search_work_items`、
`create_work_item`、`update_work_item`、`delete_work_item`、`manage_work_item_assignee`、
`manage_work_item_label`、`manage_work_item_archive`、`list_archived_work_items`

**评论 / 链接 / 活动 / 关系**：`list_work_item_comments`、`retrieve_work_item_comment`、
`create_work_item_comment`、`update_work_item_comment`、`delete_work_item_comment`；
`list_work_item_links`、`retrieve_work_item_link`、`create_work_item_link`、`update_work_item_link`、
`delete_work_item_link`；`list_work_item_activities`、`retrieve_work_item_activity`；
`list_work_item_relations`、`create_work_item_relation`

**附件**：`list_work_item_attachments`、`get_work_item_attachment_download_url`、`upload_work_item_attachment`
（支持 `file_path` / `url` / `text`）、`delete_work_item_attachment`、`read_work_item_attachment`
（文本返回文本块，图片返回图片块）

**收件箱**：`list_intake_work_items`、`retrieve_intake_work_item`、`create_intake_work_item`、
`update_intake_work_item`、`delete_intake_work_item`

**页面**：`list_pages`、`get_page`、`create_page`、`update_page`、`delete_page`、`move_page`、
`append_page_content`、`manage_page_archive`、`duplicate_page`、`get_project_pages_summary`

**参考**：`get_pql_reference`

## 页面工具

CE 的页面只存在于内部 app API（`/api/...`），Personal Access Token 会被 401 拒绝，必须用会话凭据。
配置 `PLANE_SESSION_EMAIL` / `PLANE_SESSION_PASSWORD`（或 `PLANE_SESSION_COOKIE`）后自动登录并复用 cookie。

```
list_pages        → 列出项目根级页面，支持 name_contains 过滤
get_page          → 读取单个页面，含 description_html
create_page       → 新建页面，可直接写入 description_html 或纯文本 description
update_page       → 只改传入的字段
delete_page       → 自动“先归档再删除”（CE 拒绝直接删除未归档页面）
move_page         → parent_id=null 移回根；嵌套需 confirm_nesting=true
append_page_content → 读取现有内容 → 追加 → 写回 → 读回校验 verified
```

CE 的两个硬约束会直接影响使用方式：

1. **有父页面的页面会消失**。CE 的列表和详情 queryset 都过滤 `parent__isnull=True`，所以页面一旦被
   嵌套，`list_pages` 不再返回它、`get_page` 直接 404。`move_page` 因此要求显式
   `confirm_nesting=true` 并在结果里给出 `ce_warning`；`parent_id=null` 能把它移回根恢复可见。
2. **`GET .../pages/{id}/description/` 返回空响应体**。写入可以用这个端点，读取必须走页面详情的
   `description_html`，所以 `append_page_content` 读的是详情、写的是 description 端点，再读详情校验。

## 测试

```bash
GOWORK=off go test ./...                     # 单元测试，含假 Plane 服务器
GOWORK=off go vet ./...
```

真实实例集成测试（读面默认开启，写面需要显式授权）：

```bash
export PLANE_BASE_URL=... PLANE_API_KEY=... PLANE_WORKSPACE_SLUG=... PLANE_PROJECT_ID=...
PLANE_SESSION_EMAIL=... PLANE_SESSION_PASSWORD=...
GOWORK=off go test -tags integration -run TestLiveReadSurface ./internal/tools/ -v

PLANE_TEST_ALLOW_WRITES=1 GOWORK=off go test -tags integration -run TestLiveWriteLifecycle ./internal/tools/ -v

# 会新建并删除一个临时项目，覆盖项目 CRUD/归档、intake 三连、cycle/module 工作项关联
PLANE_TEST_ALLOW_WRITES=1 GOWORK=off go test -tags integration -run TestLiveProjectIntakeAndCycleLinks ./internal/tools/ -v
```

覆盖率（实测）：**83 个工具在数据齐备的实例上全部实际调用并通过**。`TestLiveReadSurface` 调用 26 个
只读工具；`TestLiveWriteLifecycle` 调用 56 个（含写面）；`TestLiveProjectIntakeAndCycleLinks` 调用其余
10 个（项目增删改与归档、intake 三连、`manage_cycle_work_items`、`manage_module_work_items`、
`transfer_cycle_work_items`），它在一个临时项目里完成，结束后删除项目、把项目数校验回基线，并逐个确认
项目里的工作项、周期、模块已随项目消失。单元测试把工具总数锁在 83，增删工具会直接失败。

前两套测试在当前项目里创建状态、标签、周期、模块、工作项、评论、链接、附件、关系和页面，并在
`t.Cleanup` 里逐项删除：删除失败会让测试失败，只有 404（已经不存在）视为清理成功。缺前置数据时测试
显式跳过，不会静默算作通过。只在你有权写入的环境里加 `PLANE_TEST_ALLOW_WRITES=1`。

写完之后想确认没有留下对象，用只读脚本复跑残留探测：

```bash
PLANE_BASE_URL=... PLANE_API_KEY=... PLANE_WORKSPACE_SLUG=test PLANE_PROJECT_ID=... \
  python3 scripts/residue.py
```

## 发布

推送 `v*` tag 即触发 `.github/workflows/release.yml`，由 goreleaser 产出 6 个平台的
`tar.gz`/`zip`、`checksums.txt` 与 changelog：

```bash
git tag v1.0.3
git push origin v1.0.3
```

版本号通过 `-ldflags "-X main.version=..."` 注入，`plane-mcp -version` 可核对。用
`go install ...@vX.Y.Z` 装时无法传 ldflags，此时二进制回退到 Go 构建信息里记录的模块版本，
不会停留在默认值。发布前可本地演练：

```bash
goreleaser release --snapshot --clean
```

## 目录结构

```
cmd/plane-mcp/          入口：参数、传输选择、信号退出
internal/mcp/           JSON-RPC 2.0 / MCP：stdio、Streamable HTTP、工具注册与结果封包
internal/plane/         Plane 客户端：v1（PAT）、app API（会话）、对象存储上传、错误归一化
internal/tools/         83 个工具的实现与测试
scripts/install.sh      一键安装：下载 release、校验 checksums、可选从源码构建
scripts/residue.py      只读残留探测：对象计数 + 测试前缀扫描
AGENT_INSTALL.md        给远程 agent 的安装清单（可 curl 抓取）
docs/INSTALL.md         安装、客户端接入、agent 安装指令、HTTP 部署
docs/CE-COMPAT.md       CE 能力边界、实测证据、CE 陷阱
examples/               MCP 客户端配置示例
LICENSE                 MIT
.goreleaser.yaml        跨平台发布配置（6 个平台 + checksums）
.github/workflows/      CI 与 tag 触发的 release
```

## 许可证

MIT，见 [LICENSE](LICENSE)。

## 已知边界

- 工作区级页面、页面↔工作项关联、`work-item-properties` 在 CE 上不存在，未实现。
- 删除工作项关系没有端点（只有创建和读取）。
- `search_work_items` 走客户端扫描：CE 的 `work-items/search` 恒返回空数组。
- `list_work_items` 的 `state_id/priority/assignee_id/label_id/name_contains` 是客户端筛选，
  响应里用 `filtered_by: "client"` 和 `scanned` 说明，`has_more` 表示是否还有未扫描的页。
- 归档有前置状态：周期需 `end_date` 早于今天，模块需 `completed`/`cancelled`，工作项需
  `completed`/`cancelled`。工具在结果里说明，不会假装成功。