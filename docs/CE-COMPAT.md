# Plane CE 能力边界与实测记录

本文件记录在真实 Plane Community Edition 实例上验证过的行为，用来解释“为什么这个工具集是这样设计的”。
所有结论都来自实际请求，不是推测；端点前带 `[v1]` 表示走 `/api/v1/...` 的 Personal Access Token，
`[app]` 表示走 `/api/...` 的登录会话。

## 1. 只做 CE 真实可用的能力

参考实现暴露了一些在 CE 上不存在的东西。逐个探测的结果：

| 能力 | 端点 | 结果 | 本项目 |
| --- | --- | --- | --- |
| Initiatives | `[v1] projects/{id}/initiatives/` | 404 | 不注册 |
| Milestones | `[v1] .../milestones/` | 404 | 不注册 |
| Roles / 项目角色 | `[v1] .../roles/` | 404 | 不注册 |
| Worklogs / 工时 | `[v1] .../worklogs/` | 404 | 不注册 |
| Features / 特性开关 | `[v1] .../features/` | 404 | 不注册 |
| Estimates / 估算 | `[v1] .../estimates/` | 404 | 不注册 |
| Work item types | `[v1] .../work-item-types/` | 404 | 不注册 |
| Work item properties | `[v1] .../work-item-properties/` | 404 | 不注册 |
| Property values | `[v1] .../property-values/` | 404 | 不注册 |
| 工作项计数 | `[v1] .../issues/count/` | 404 | 不注册 |
| 删除工作项关系 | `[v1] issues/{id}/relations/`（DELETE） | 404，只有 GET/POST | 只实现列表与创建 |
| 工作区级页面 | `[app] /api/workspaces/{ws}/pages/` | 404，页面只在项目下 | 页面工具全部带 `project_id` |
| 页面↔工作项关联 | — | CE 无此关系 | 不实现 |
| PQL / 结构化过滤 | `[v1] issues/?pql=...` | 400 | 改为客户端筛选 |
| 删除未归档页面 | `[app] DELETE .../pages/{id}/` | 400 `The page should be archived before deleting` | `delete_page` 自动先归档 |

`work-items/search` 是唯一“端点存在但没用”的例子：`[v1] workspaces/{ws}/work-items/search/?query=...`
恒返回 `{"issues": []}`，所以 `search_work_items` 改成客户端扫描。

## 2. 过滤与检索

`[v1] projects/{pid}/issues/?pql=...` 返回 400：

```
PQL and structured filters are not supported on this Plane edition...
```

换成结构化参数（`priority`、`state`、`state_id`、`assignees`、`labels`、`cycle`、`module`、`parent`、`type`、
`created_by`、`search` …）不会报错，但**结果条数完全不变**——参数被静默忽略。因此：

- `list_work_items` 不接受 `pql` 参数，改为在客户端按 `state_id` / `priority` / `assignee_id` /
  `label_id` / `name_contains` 过滤；
- 响应里带 `filtered_by: "client"`、`scanned`（扫描了多少条）、`has_more`（是否还有未扫描的页），
  让模型知道结果不是服务端精确筛选；
- `get_pql_reference` 只解释 CE 不支持 PQL 以及替代方案，不假装能执行。

## 3. 三个会让客户端“静默出错”的 CE 陷阱

### 3.1 尾斜杠：写请求被降级成 GET

Django 的 `APPEND_SLASH` 对缺少结尾斜杠的**非安全方法**回 301。Go 的 `http.Client` 跟随 301 时会
把 POST 改写成 GET，于是：

```
POST /api/v1/workspaces/{ws}/projects/{pid}/states        → 301 → GET → 200
```

响应是 200，什么都没创建。所有 Plane 路由都以 `/` 结尾，因此客户端的 `NormalizeAPIPath` 强制
“恰好一个前导斜杠、恰好一个结尾斜杠”，并且对任何 3xx 直接报错而不是跟随。

### 3.2 限流伪装成 200

站点前面的网关在限流时返回：

```
HTTP/1.1 200 OK
{"error_code": 5900, "error_message": "RATE_LIMIT_EXCEEDED"}
```

状态码是 200，如果不检查响应体，一次限流会被当成“成功的空列表”。客户端因此检查 2xx 响应体里的
`error_code` + `error_message` 组合，把它转成 `APIError`（限流映射为 429）。
列表里的普通对象即使带 `error_code` 字段但没有 message，也不会被误判。

限流重试：网关的额度按时间窗口计算，所以重试不看次数而看**单次调用的等待预算**。v1 与 app 两个
客户端共用同一策略：从 1s 起指数退避（单步上限 20s，优先遵守 `Retry-After`），最多 10 次尝试，
累计等待达到 75s 才放弃并返回 `APIError`（429）。预算耗尽前只要窗口重开就会成功；调用方取消
context 会立刻中断等待。

这一条是实测逼出来的：突发请求（集成测试连打 40 多个调用）会被网关连续拒绝，早期“最多 4 次、
约 7 秒”的策略在真实回归里仍然报 429。重试只针对被拒绝的请求，不会重复执行已生效的写操作。

### 3.3 页面 description 端点只写不读

`[app] GET .../pages/{id}/description/` 返回 **200 + 空响应体**，而
`PATCH .../pages/{id}/description/` 返回 `{"message":"Updated successfully"}` 并且确实写入了。
内容只能从页面详情的 `description_html` 读到。

所以 `append_page_content` 的顺序是：读详情拿现有 HTML → 拼接 → PATCH description → **再读详情校验**，
结果里的 `verified` 才是真的。早期版本读 description 端点，表现为 `verified:false` 且可能覆盖原内容。

校验不能直接比字符串：CE 保存时会重写富文本（`<hr/>` 存成 `<hr>`，块级标签之间的空白被压缩），
逐字比较会把成功的追加判成 `verified:false`。现在的判定是归一化后“内容确实变了、仍以追加前的内容开头、
并以本次片段结尾”，既容忍重写，也不会把别人并发追加的内容误算成本次写入成功。

### 3.4 app API 的写请求也不能跟随重定向

`/api/...` 这一侧同样有 `APPEND_SLASH`：一次 301/302 会被 Go 改写成 GET，工具随后看到 200 并报告成功。
两个客户端现在都禁用自动重定向，遇到 3xx 直接失败，提示“路由必须以斜杠结尾”。

登录是唯一的例外：Django 对成功登录回的是 **302（Location 指向本站）**，且会话 cookie 就挂在这个 302 上。
所以 `/auth/sign-in/` 不跟随重定向，只接受“目标仍在同一 origin”的 3xx；指向其他 origin 的 3xx 直接报错，
不把邮箱密码再发一次。CSRF 获取是 GET，允许跟随同源重定向，跨源则停住。

### 3.5 对象存储上传遇到重定向同样失败

附件上传的第二步是 multipart POST 到对象存储。跟随重定向会把上传变成一次 GET，文件其实没有落库，
但函数会返回成功。现在上传请求不跟随重定向，3xx 会被明确报成“文件没有存储，附件不完整”。

### 3.6 预签名 URL 不进入错误文本

下载用的是带 `X-Amz-Signature` 的预签名地址，而 `net/http` 的错误会内嵌完整 URL。所有传输层错误在
返回前把查询串替换成 `?redacted`，避免签名进入工具输出或日志。

## 4. 页面（Pages）

页面只在项目作用域、只在 app API：

```
[app] GET    /api/workspaces/{ws}/projects/{pid}/pages/                  → 200 数组
[app] GET    /api/workspaces/{ws}/projects/{pid}/pages-summary/
[app] GET    /api/workspaces/{ws}/projects/{pid}/pages/{page}/           → 200 含 description_html
[app] POST   /api/workspaces/{ws}/projects/{pid}/pages/                  → 201
[app] PATCH  /api/workspaces/{ws}/projects/{pid}/pages/{page}/
[app] PATCH  /api/workspaces/{ws}/projects/{pid}/pages/{page}/description/
[app] POST   .../pages/{page}/archive/                                   （DELETE 恢复）
[app] POST   .../pages/{page}/duplicate/
[app] DELETE .../pages/{page}/                                           （必须先归档）
```

用 PAT 访问同一批路径是 401，所以页面工具在缺少会话凭据时返回
“配置 PLANE_SESSION_EMAIL / PLANE_SESSION_PASSWORD”的可操作提示，而不是把 401 抛给用户。

列表和详情的 queryset 都带 `parent__isnull=True`：

- 页面一旦有 `parent`：`list_pages` 不再返回、`get_page` 返回 404；
- 但 `PATCH .../pages/{page}/ {"parent": null}` 仍然有效，能把页面移回根、恢复可见。

这就是 `move_page` 的设计依据：`parent_id=null` 回根；嵌套必须显式 `confirm_nesting=true`，并在结果里
附带 `ce_warning`；跨项目移动没有端点，直接说明不支持。`PatchRaw` 的存在是因为通用 `cleanBody`
会剔除 `nil`，而这里必须真的发出 `"parent": null`。

## 5. 附件：三步上传 + 一步下载

```
1) [v1] POST  .../work-items/{wid}/attachments/   {"name","type","size"}
     → {"asset_id", "attachment", "upload_data": {"url", "fields"}}
2) 直接 POST 到对象存储（multipart，逐个 field + file），返回 204
3) [v1] PATCH .../work-items/{wid}/attachments/{asset}/ {"attributes":{"name","type","size"}}   → 204
4) [v1] GET   .../work-items/{wid}/attachments/{asset}/   → 302，Location 是预签名下载 URL
```

第 1 步在某些情况下会返回 200 但**不带 `asset_id` 和 `attachment.id`**（只有 `upload_data`）。
这时文件根本没挂到工作项上，所以工具直接报错，而不是回一个看起来成功的 `uploaded: true`；
上传成功与否还要以第 4 步的列表里能否读回该 id 为准，`upload_work_item_attachment` 会把
`verified` 放在响应顶层。

第 3 步最容易漏：不做它，附件既不出现在列表里，下载还会返回 400 `The asset is not uploaded.`。
`[app] PATCH /api/assets/v2/workspaces/{ws}/{asset}/` 是等价端点，但同样只是“标记已上传”。

下载必须手动处理 302（不跟随），从 `Location` 取预签名地址，再用它去对象存储取内容——
这也是 `read_work_item_attachment` 能返回文本块或图片块、而 `get_work_item_attachment_download_url`
直接返回该地址的原因。

## 6. 归档的前置条件

| 对象 | 端点 | 前置条件 | 违反时的响应 |
| --- | --- | --- | --- |
| 项目 | `[v1] projects/{id}/archive/` POST/DELETE | 无 | — |
| 周期 | `[v1] cycles/{id}/archive/` | `end_date` 早于今天 | 400 `Only completed cycles can be archived` |
| 模块 | `[v1] modules/{id}/archive/` | `status` 为 `completed`/`cancelled` | 400 `Only completed or cancelled modules can be archived` |
| 工作项 | `[app] projects/{pid}/issues/{id}/archive/` POST/DELETE | 状态组为 `completed`/`cancelled` | 400 |
| 页面 | `[app] pages/{id}/archive/` POST/DELETE | 无 | — |

工作项的归档只存在于 app API（`[v1] .../issues/{id}/archive/` 不存在），归档列表是
`[app] projects/{pid}/issues/archived/`。`complete_cycle` 默认把 `end_date` 设为今天，但今天的周期
**不能**立刻归档，需要立即归档时应显式传一个过去的日期——工具描述里写明了这一点。

## 7. 收件箱（Intake）、项目视图与周期转移

这三块是最后补测时暴露问题最多的区域，共同点是**请求形状错了也不报错**，或者**成功响应对应的是另一个对象**。

### 7.1 收件箱写入必须嵌套 `issue`

`[v1] workspaces/{ws}/projects/{pid}/inbox-issues/`：

- 创建只认 `{"issue": {...}}`。把 `name`/`priority` 放顶层会得到 400 `Name is required`。
- 更新时顶层扁平字段被**静默忽略**——返回 200，字段却一个都没变。
- `status` 和 `issue` 放在同一个 PATCH 里时，CE 会丢弃 `issue` 部分，只应用 `status`。

所以 `create_intake_work_item` 发嵌套 `issue`，`update_intake_work_item` 拆成两次 PATCH（先 `issue`，再 `status`）。

### 7.2 收件箱的 id 有两套，详情路由只认 issue id

列表行里的 `id` 是**收件箱行 id**，`issue_detail.id` 才是**工作项 id**；而
`inbox-issues/{id}/` 的 GET/PATCH/DELETE 全部按**工作项 id** 定位。用行 id 去请求必然 404。

工具层的处理：返回结果里统一补 `work_item_id`（= 工作项 id），入参则先按工作项 id 请求，
404 时用行 id 反查一次再重试——两种 id 都能用，语义以工作项 id 为准。

### 7.3 删除“已接收”条目只删收件箱行

`status=1`（已接收）的条目 DELETE 收件箱行返回 204，但工作项仍留在项目里；
而 `status=0`（待处理）的条目会连工作项一起删掉。同一个接口两种行为。

`delete_intake_work_item` 因此删完收件箱行后复查 `issues/{id}`，仍在则一并删除，并在结果里标
`work_item_deleted: true`，避免“报成功但留下垃圾”。

### 7.4 新项目的视图开关只有 `page_view` 默认开

`[v1] projects/` 创建时不传视图标志，实测默认值是：

| 字段 | 默认值 |
| --- | --- |
| `page_view` | `true` |
| `cycle_view` / `module_view` / `intake_view` / `issue_views_view` | `false` |

于是新项目里周期、模块、收件箱和视图相关工具不可用，但项目本身“创建成功”。

`create_project` 现在默认把这五个开关都发成 `true`（与 Web UI 建项目的默认值一致），显式传 `false` 才关闭；
`update_project` 也开放了这些字段，因为 `intake_view` 是项目级开关，开收件箱只能改这里。

这条默认值有测试锚点：`TestLiveProjectIntakeAndCycleLinks` 直接用客户端建一个不带视图标志的项目，
逐个断言上表的值（`integration_projects_test.go`），再把它删掉。

### 7.5 项目名不接受特殊字符

`it-proj-xxx` 这类带连字符的名字被拒：`Project name cannot contain special characters.`
测试里改用纯字母数字（`itprojHHMMSS` / identifier `MCPITHHMMSS`），并保留一次“带连字符必须被拒”的
失败路径断言（`TestLiveProjectIntakeAndCycleLinks`）。

### 7.6 转移工作项要求源周期已完成

`cycles/{id}/transfer-issues/` 在源周期未完成时 400 `The old cycle is not completed yet`。
`transfer_cycle_work_items` 的描述里写明了要先 `complete_cycle`；CE 以 `end_date` 已过判断周期是否完成，
所以只把 `end_date` 设为今天仍然会被拒（归档同理）。

失败路径有测试锚点：测试先在**未完成**的源周期上尝试转移并断言报错，再补做 `complete_cycle` 走成功路径，
最后确认失败的转移没有把工作项挪走。

## 8. 其它实测细节

- 评论创建只认 `comment_html`；只传 `comment_stripped` 会落库成 `<p></p>`。
- 工作项 PATCH 用 `state`（不是 `state_id`）和 `parent` 字段名。
- 链接创建用 `{title, url}`。
- `[v1] .../work-items/{id}/relations/` GET 返回按 8 类关系分组的对象，POST 用
  `{relation_type, issues: [...]}` → 201。
- 区块/属性类端点（`work-item-types`、`work-item-properties`、`property-values`）在这个 CE 构建里全 404，
  所以没有“设置工作项类型/自定义属性”的工具。
- `[v1] projects/{pid}/archived-issues/`、`[v1] issues/{id}/relations/`、`[v1] issues/{id}/attachments/`
  都是 404：归档列表和关系/附件都必须走 `work-items/{id}/...` 或 app API。

## 9. 端到端验证覆盖

`internal/tools/integration_test.go` 与 `integration_projects_test.go`（`-tags integration`）对真实实例跑三条链路：

- `TestLiveReadSurface`：直接调用 26 个只读工具——`get_me`、项目、成员、状态/标签（列表与详情）、周期、
  模块、收件箱（列表与详情）、工作项列表与详情、评论/链接/活动/附件/关系列表、按 identifier 检索、搜索、
  客户端筛选、`list_pages`、`get_project_pages_summary`、归档工作项列表、归档周期/模块。**这些调用依赖
  实例里已有数据**：项目里没有状态时整条只读链路会 `t.Skip`，详情类工具只在列表非空时才调用；跳过会
  出现在测试输出里，不会被当成通过。
- `TestLiveWriteLifecycle`：创建状态/标签/周期/模块/工作项 → 更新 → 指派/标签 → 评论增改删 → 链接增改删
  → 活动读取 → 附件上传/下载/读取（三步 + 302 预签名）→ 关系创建 → 工作项归档/取消归档 → 页面创建/
  读取/更新/追加校验/嵌套与回根/复制/归档与恢复，全部在 `t.Cleanup` 中清理。
- `TestLiveProjectIntakeAndCycleLinks`：新建临时项目 → 改名 → 归档/恢复 → 建收件箱条目（含“已接收”后删除）
  → 两个周期之间加/移/转移工作项 → 模块加/移工作项 → 删除项目 → 校验项目数回到基线。

后两条是写链路，需要 `PLANE_TEST_ALLOW_WRITES=1`，否则自动跳过，避免误改真实数据。

合计 **83 个工具在数据齐备的实例上全部实际调用并通过**（26 + 56 + 10）。这个口径是“本轮真的跑到并
断言了”，不是“测试结构上永远覆盖”：单元测试把工具总数锁在 83（`TestRegisterAllProducesValidToolCatalog`），
集成测试在缺前置数据时显式跳过。

第三套测试自带项目，不与前两套争用对象；它结束后删除项目，校验 `list_projects` 数量回基线，并逐个确认
项目里的工作项、周期、模块都已随项目消失（只比项目数会漏掉孤儿对象）。

三套测试共用同一套夹具约定：工具返回纯文本以外的 JSON 必须能解析，解析失败直接失败；清理失败会让测试
失败，只有“已经不存在”（404）才算清理成功，所以残留不会只留在日志里。

对象级残留用只读脚本复跑（不写入，逐页跟随 `next_cursor`）：

```bash
PLANE_BASE_URL=... PLANE_API_KEY=... PLANE_WORKSPACE_SLUG=test PLANE_PROJECT_ID=... \
  PLANE_SESSION_EMAIL=... PLANE_SESSION_PASSWORD=... python3 scripts/residue.py
```

`test` 工作区跑完三套测试后的输出：

```
states      5
labels      2
cycles      2
modules     3
work items  7
pages       1
residue: none
```

脚本按名字前缀（`it-`/`itproj`/`itdefault`/`probe-`/`mcp-test-`/`live-`）扫描，`residue: none`
表示没有留下测试对象；没有会话凭据时 pages 一行会显式标成 skipped。

## 10. 客户端加固清单

这些行为不是 CE 特有的，但都是实测中被真实响应或故障触发过、已修好的点：

| 问题 | 处理 |
| --- | --- |
| 写请求被 3xx 降级成 GET（v1、app API、上传） | 禁用自动重定向，3xx 直接报错 |
| 限流返回 200 + `error_code` | 识别信封错误，映射 429，在 75s 预算内指数退避重试 |
| 最后一页仍有 `next_cursor` | 以显式 `next_page_results` 判定 `has_more` |
| 标识符含 `..`/`/`/`?` 可逃出预期路径 | 逐段校验后才拼 URL，HTTP 头里的 workspace 也校验 |
| 预签名签名随传输错误泄漏 | 错误文本中的查询串统一替换成 `?redacted` |
| 追加内容“已存在同片段”时误报 verified | 要求归一化后内容确实变化，且以原内容开头、以本次片段结尾 |
| JSON-RPC 非法请求被当成通知丢弃 | 严格校验 `jsonrpc`/`method`/id 类型与尾随数据，`id:null` 正常应答 |