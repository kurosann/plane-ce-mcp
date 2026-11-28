# plane-ce-mcp

Plane 社区版（Community Edition）的 MCP 服务器，纯 Go 实现、零第三方依赖，覆盖参考实现
[`tancou/plane-mcp-server-ce`](https://github.com/tancou/plane-mcp-server-ce) 在 CE 上真实可用的全部能力，
并提供额外的页面（Pages）工具。

- **84 个工具**：项目、状态、标签、周期、模块、收件箱、工作项、评论、链接、活动、附件、关系、页面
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

**页面**：`list_pages`、`get_page`、`edit_page`、`create_page`、`update_page`、`delete_page`、
`move_page`、`append_page_content`、`manage_page_archive`、`duplicate_page`、`get_project_pages_summary`

**参考**：`get_pql_reference`

## 页面工具

CE 的页面只存在于内部 app API（`/api/...`），Personal Access Token 会被 401 拒绝，必须用会话凭据。
配置 `PLANE_SESSION_EMAIL` / `PLANE_SESSION_PASSWORD`（或 `PLANE_SESSION_COOKIE`）后自动登录并复用 cookie。

```
list_pages        → 列出项目根级页面，支持 name_contains 过滤
get_page          → 读取单个页面，含 description_html
edit_page         → 按块号改正文，未改动的块逐字节保留，写后校验并失败即回滚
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

## 读取与编辑正文

Plane 的正文只有一份真相：`description_html`。官方 MCP 服务器与官方 REST API 都只暴露这一个字段
（工作项多一个 `description_stripped` 纯文本，页面没有），没有 Markdown，也没有 JSON 结构。所以：

- `get_page` 的 `format`（`markdown` / `text` / `json`）是**派生只读视图**，不改变 Plane 里存的东西；
- Markdown 在**读侧**只读、不进文件：它只是读出来的视图，Plane 里始终只存 HTML；
- 写侧保持原有三种输入：`append_page_content` 的 `format` 仍是 `text` / `markdown` / `html`，
  传 `markdown` 时由本服务器转成简单 HTML（认标题、无序列表、加粗、行内代码、链接，
  **不认表格、有序列表、围栏代码块**）；
- 要整篇保真就用 `description_html`；想省钱又不想毁格式，用 `format=json` + `edit_page`：
  只发改动的那一块，其余块原样保留。`edit_page` 的 `c` 只是块内的行内格式
  （`**粗**`、`*斜*`、`` `代码` ``、`[文字](url)`），没有标题、列表、表格。

```
get_page  {page_id, format:"json"}
  → {rev:"8f3c…", blocks:[{i:0, t:"h2", c:"设计"}, {i:2, t:"table", rows:[[…]]}, …]}

edit_page {page_id, rev:"8f3c…", edits:[{i:0, c:"新标题"}, {i:2, cell:[1,0], c:"新单元格"}]}
```

块里的 `c` 是块内的**行内格式**（`**粗体**`、`*斜体*`、`` `代码` ``、`[文字](url)`），不是 Markdown 文档：
标题块不带 `#` 号——块类型已经写在 `t` 里。

`edit_page` 的三条保护：

1. `rev` 是读取时正文的哈希；正文变了就拒绝写入，避免覆盖别人（或自己上一轮）的修改。
2. 只重新序列化被点名的块，其余块直接从原文拷贝，所以 `style`、`colspan`、编辑器 class 不会丢。
3. 写后重新读回逐块比对，任何未编辑的块变了就**还原原文**并报错，而不是留下一个被洗平页面。

不要在 `update_page` / `create_page` 里用 Markdown 整篇回写：那等于把所有块重新生成一遍，
表格会变成 `<p>|---|</p>`。

## 许可证

MIT，见 [LICENSE](LICENSE)。
