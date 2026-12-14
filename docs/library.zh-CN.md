# 资源库（Library）

[English](library.md)

资源库存放运行 Spool 服务的本机上的可复用 MCP 配置和 Skill 文件。项目按 ID
引用条目，不会把它们复制到项目的原生配置。它沿用 Spool 既有的 provider-neutral
适配器，不新增供应商 SDK，不提供市场或自动下载。

## 在 Desktop 管理资源

在本机 Desktop 打开 **设置 → 资源库**。**MCP** 与 **Skills** 分为两类。新增或选择
条目，编辑名称、说明和启用状态，再通过设置变更控件保存。编辑器列出引用此资源的
项目。删除前需从所有项目解绑；已归档项目的引用也会阻止删除。校验或导入失败时，
可继续修改当前草稿。

资源库编辑器仅在确切的本机 Desktop 设置 WebView 中提供，不设 HTTP 管理 fallback。
管理员还可以从 Desktop、Web/PWA 或 Android 的对话中通过内置 MCP 管理 MCP 条目，
见[在对话中管理 MCP 服务](#在对话中管理-mcp-服务)；Skill 管理仍使用本机编辑器或 CLI。
普通成员只能查看非敏感摘要和选择对话资源。Android 的服务器设置仍然只是连接配置，
不是服务器管理页。

### MCP 配置

默认使用表单，无需了解 JSON：

- **服务地址（HTTP）**：填写 MCP URL；需要认证时，在 **Bearer Token** 密码框中
  填写 Token 本身，Spool 自动添加 `Bearer` 前缀。使用其他认证方式的服务可以添加
  自定义请求头。
- **旧式服务（SSE）**：使用相同 URL／请求头字段，但保留 SSE transport。新 Desktop
  设置快照显式广告 SSE 存储能力后允许新建；旧版或未知快照只允许编辑已有 SSE 条目。
  聊天选择时再独立核对 Agent 的 SSE 能力。新服务优先使用 Streamable HTTP。
- **本机命令（stdio）**：填写命令名或选择本机可执行文件。逐项添加参数，空格和
  空参数原样保留，不经过 shell 拆分。进程需要 Token 时，可以添加环境变量。

Token、请求头值和环境变量值均使用密码式输入。已保存的值不会返回编辑器，只显示
键名和“已保存，留空不修改”提示。修改一项会保留其他已保存值。使用**清除已保存
Token**或删除某一行来移除键；**空值**操作显式设置空字符串。清空输入框不表示
删除已保存值。只有希望清除整组值时才使用整组清除按钮。同一次保存不要同时修改
Bearer Token 和自定义 `Authorization` 请求头。

切换连接方式后，保存会清除旧连接方式不兼容的连接字段和凭据；保存前切换回去，
可以恢复该连接方式的草稿。

默认折叠的**高级配置 → 导入 MCP JSON（高级）**仍供高级用户使用，接受单个 MCP
配置，不是整个原生配置文件。先应用到表单，再保存；覆盖未保存修改或已保存凭据组
时需要确认。非法或尚未应用的 JSON 不会产生部分保存，编辑器也不会把表单中的 Token
导出为明文 JSON。本机进程使用 `stdio`：

```json
{
  "transport": "stdio",
  "command": "/absolute/path/to/mcp-server",
  "args": ["--read-only"]
}
```

HTTP MCP 服务使用 `http` 和 URL：

```json
{
  "transport": "http",
  "url": "https://mcp.example.com/mcp"
}
```

JSON 中的 `env` 和 `headers` 是可选的字符串键值映射。省略字段表示保留已保存的值，
显式 `{}` 清除对应映射，提供新映射则整体替换整组值。周期设置快照只包含摘要，不含
MCP 命令、凭据或 Skill 资源。

凭据保存在本机 Spool SQLite 数据库，尚未额外加密或接入钥匙串。密码式输入只防止
视觉回显，不等于加密。新输入的值会暂时留在保存前的草稿中，请勿截图、记录日志或
分享含 Token 的 JSON。当前支持静态 Token，不包括 OAuth 登录或自动刷新。

### Skills

通过已有原生目录选择器选择包含 `SKILL.md` 的本机目录，填写名称和说明，然后使用
**导入 Skill**。导入只复制并校验文件，不执行脚本、不获取包、不运行安装程序，也不
进行市场下载。

也可以留空导入目录，直接编辑 **SKILL.md 正文**。正文需要正常的 Skill frontmatter
（包括名称和说明）。资源库显示名称与说明独立于正文的原生元数据，例如显示名称可以是
“项目检查”，而 `SKILL.md` 的原生命令名是 `inspect-library`。保存只替换 `SKILL.md`，
保留原有其他文件与可执行标记。再次从目录导入时，以该目录内容重新导入整个 Skill。

## 在对话中管理 MCP 服务

有效的本地管理员可以通过 `admin.settings.library.mcp.*` 管理**当前对话所在服务器**的
MCP 资源。普通成员、联邦映射账号和委派子 Agent 不提供这些能力；计划模式只提供读取。
所有写操作都由本轮发起管理员在聊天中确认，不需要停止服务器。

先用 `search` 发现能力和 Schema，再用 `execute` 中的 `api.call` 调用：

- `list`：返回 MCP 安全摘要和条目 `revision`；支持 `offset`、`limit`（默认 50，最大 100），
  还有后续条目时返回 `next_offset`。分页同时遵守 JSON 编码字节预算，可能少于 `limit`。
- `read`：传 `id`，读取条目版本、传输方式、配置状态、参数数量及凭据键名；不返回完整
  URL、命令、参数或凭据值。用 `env_offset` / `header_offset` 继续读取返回的
  `mcp.next_env_offset` / `mcp.next_header_offset`，`limit` 默认及最大均为 100。
  总数包含所有键；单个超长键明确计入 `env_keys_omitted` / `header_keys_omitted`，不静默截断。
- `create`：传唯一的 `request_id` 和 `item`；名称与 MCP 配置必填，默认启用，由服务器
  生成 ID。不要求主机或全库 revision。
- `update`：传 `request_id`、`id`、刚读取的资源 `revision` 和非空 `patch`；只修改显式字段。
- `delete`：传 `request_id`、`id` 和资源 `revision`；仍被项目（包括归档项目）引用时拒绝。

最小 HTTP 配置示例：

```javascript
return await api.call("admin.settings.library.mcp.create", {
  request_id: "add-project-tools",
  item: {
    name: "Project tools",
    mcp: {transport: "http", url: "https://mcp.example.com/mcp"},
  },
});
```

需要 Token 时，在 `item` 或 `patch` 中提供 `private_credentials: {bearer_token: true}`，
管理员在私密审批框填写 Token 本身，Spool 添加 `Bearer` 前缀。自定义请求头和环境变量
使用 `private_credentials.headers` / `.env` 的键名数组；不要在普通聊天中发送秘密。
同一凭据键不能同时出现在普通 patch 和私密输入中，Bearer Token 不能与 `Authorization`
请求头输入冲突。HTTP/stdio 的字段与凭据限制和本机编辑器相同。Desktop、Web/PWA、Android
的私密环境变量输入保留换行并默认隐藏；环境变量和请求头可显式提交空字符串，Bearer Token
必须非空白。单个凭据最多 32768 个 UTF-8 字节，私密答案 JSON 编码总量最多 1 MiB。
非法答案会保留原审批表单供修正，只有对应的活跃私密审批使用匹配的有界 HTTP 解码预算。

已明确提供的凭据也可以放入 `credentials.headers` / `.env` 逐键 patch：省略保留、
`null` 删除、`""` 显式设置空值，不表示整组替换。切换传输方式会清除旧传输的不兼容字段和
凭据。省略的元数据保持不变；`enabled: false`、空说明或空参数数组明确修改对应状态。

审批仅发起管理员可见，展示安全配置状态、修改字段及 HTTP 服务 origin，不展示 URL
路径/query、环境变量或请求头凭据值。stdio 同时展示完整命令和参数数组，更新时展示修改前
的可执行配置，让命令及参数替换可审查。命令或参数自身可能包含秘密，仅出现在这份私密
审批中，不进入共享审计或 Agent 结果；配置过大而无法完整预览时拒绝操作，不截断后批准。

资源修改与脱敏成功记录在同一事务提交，成功时同步返回 `status: "succeeded"` 的 operation；
失败直接报错并回滚，不返回尚未完成的 `accepted`。成功记录保持紧凑并在提交前验证传输预算，
完整说明及后续键名页通过 `read` 获取。资源锁等待可取消，原管理员登录必须在提交时仍有效。
断线后可通过 `admin.settings.operations.get/list` 恢复成功结果。相同管理员的相同 `request_id` 与参数
返回原结果，不重复添加；不同参数不能复用 ID。审批期间目标资源变化时，重新读取其
revision 并重新确认，不能使用 `admin.settings.get` 的主机 revision。

保存不连接服务、不执行命令，也不会自动绑定项目或选入对话。保存后从 **/ → MCP** 选择，
或在项目资源库中绑定；运行中的配置仍在下一个安全轮次生效。关于权限和私密审批，参见
[管理员 MCP](admin-mcp.zh-CN.md)。

## 存储与备份

Skill 文件采用标准目录布局
`<Store.root>/skills/<SKILL.md frontmatter 的 name>/SKILL.md`，其中 `Store.root` 是
选定的 Spool 数据目录。`scripts/`、`references/` 等配套文件仍位于同一个 Skill 目录内。
目录名来自 `SKILL.md` frontmatter 的 `name`，不是资源 ID，也不是资源库显示名称。
原生 Skill 名称冲突时拒绝保存。

Skills 目录默认为 `~/.spool/skills`，开发环境为 `~/.spool-dev/skills`；通过
`SPOOL_HOME` / `--data-dir` 自定义数据目录时，Skills 目录也随之改变。对于 Skill，
SQLite 仅保存元数据、文件清单及大小和 `Executable` 标记、`user-invocable` 状态与
项目引用，不保存文件正文。`revision` 仅作数据库中的内容版本/缓存字段，不形成目录
层级。MCP 配置与凭据仍存于 SQLite，存储方式不变。

导入是一次性复制，不监听来源目录。Skill 目录由 Spool 管理，不应手动修改。Agent
仍使用临时私有副本，不直接在这些目录中运行。不迁移历史 Skill 存储，也没有后台
垃圾回收。

备份前先停止使用同一数据目录的 Desktop 或服务器，再备份整个 Spool 数据目录。
备份必须包含 SQLite 数据库与 `skills/` 目录树；如存在恢复所需的临时事务文件，也应
一并保留。仅备份 SQLite 或只挑选数据库与 `skills/` 目录，可能遗漏 Skill 文件或恢复
材料。数据库含有 MCP 凭据，请妥善保护备份。

## 在项目中引用

在 **设置 → 项目** 打开项目，在 **资源库** 下多选 **MCP** 与 **Skills**。默认不
引用任何条目。清空已有选择会显式删除对应引用。停用条目仍可显示为已选择，但不会
注入新轮次。若某个引用已不可用，可在项目编辑器中移除。

Desktop、Web/PWA 和 Android 的项目行仅在有引用时显示 MCP/Skill 数量。Skill
命令建议保持 `kind=skill`，来源显示为 **资源库**。原生命令路径由服务器解析，客户端
不发送文件系统路径，也不自行重写原生命令。

## 在对话中选择资源

Desktop、Web/PWA 和 Android 的 **/ → MCP** 子菜单可以多选对话所在服务器资源库
中的 MCP。项目已配置的 MCP 初始勾选，标记为**项目默认**。第一次手动增减后，会为
当前对话保存独立的完整选择；取消项目默认项不会修改项目或其他对话。手动清空表示
不使用任何资源库 MCP，**恢复项目默认**会重新继承项目配置。新对话的选择先保存在
草稿中，创建对话时才写入服务器。

已选 MCP 状态栏也支持移除资源，运行中仍可操作。选择立即保存，在**下一个安全轮次**
生效，不打断当前轮次，也不热换其 steer 配置。停用或已删除的条目标记为不可用，
仍可移除，但不会运行。仅被聊天手动选择的条目不会永久阻止资源库删除。

**Skills** 分组同时展示原生 Skill 与全库已启用、可由用户调用的 Skill，不要求先绑定
项目。点击只准备命令草稿，明确发送后才为当次调用加载，不是持久开关；原生 CLI
的支持情况和调用限制仍然适用。

有相应创建或控制对话权限的成员可以使用该服务器的全库已启用资源，但不能通过此菜单
读取凭据或管理条目。客户端只发送资源 ID，不发送配置或文件系统路径。跨服调用由
目标服务器解析资源，不复制来源服务器的凭据或来源对话的选择。旧服务器没有目录扩展
时，保留原菜单并隐藏新增的 MCP 选择入口。

### Antigravity MCP 与 Skills

Antigravity 对话复用项目默认、聊天覆盖、显式清空及恢复默认。客户端分别要求
`library_stdio`／`library_mcp`／`library_sse` 能力与明确的 `stdio`／`http`／`sse` 摘要；
旧 `mcp` 字段不能证明支持第三方资源，缺字段不开放 ACP 新路径。不支持的已有选择仍可
移除。这里的 SSE 是已弃用的 MCP transport，不是聊天事件流。原生 Codex／Claude 保留
既有 stdio／HTTP 行为；Codex 拒绝 SSE，Claude 需要明确的 SSE 支持。

`library_skills` 开放 **Spool MCP-backed Skills**，不冒充 agy 原生 discovery。prompt
只有有界 metadata catalog，不展开完整 `SKILL.md`；`library.skills`／`library.skill`
按需加载当前授权 revision 的指令和文件，包括 references、可执行脚本及二进制分块。
完整文件树在 owned 临时目录物化，不改变项目／provider Skill 目录；确认进程清理后
删除。每次读取复核实时 turn grant、资源选择与 revision。loader 不执行脚本，不额外
授予文件／网络／管理员权限；非法显式 `/library:<id>` 选择拒绝，不退化为普通 prompt。
该路径要求 Spool HTTP MCP。

保存和浏览目录不连接服务。显式准备通过 `session/load` 和空列表清空 MCP；下一条消息
以完整的当前 MCP／Skill 配置恢复同一 session。资源或凭据变化先停止并等待旧连接，再恢复。
第三方服务使用自身凭据，**不接收 Spool bearer，也不受 Spool Code Mode 审批或每回合
令牌撤销约束**。plan／review 等 Agent mode 名称不能证明第三方服务只读。

## 本机 Server CLI

也可以通过 `spool-server library list/show/add/update/import/delete` 管理资源。
先停止占用同一数据目录的 Desktop 或服务器，再运行本机管理命令；数据目录与运行租约
遵循 [Server CLI 指南](server-cli.md#help-and-data-directories)。

```sh
spool-server help library
spool-server library list
spool-server library add --name "Project tools" --mcp /path/to/mcp.json
spool-server library import --directory /path/to/skill --name "项目检查"
spool-server project update --project PROJECT_ID --mcps MCP_ID --skills SKILL_ID
```

`--mcps` / `--skills` 接受逗号分隔的条目 ID；省略参数保留已有绑定，显式 `''` 清除。
`library show` 只输出脱敏摘要。凭据使用 MCP JSON 文件或 `--env` / `--headers` JSON
对象文件提供，不应直接写入命令行；保护这些文件，`{}` 表示清除对应凭据映射。

## 运行与安全边界

- 变更在**下一个安全轮次**应用，不改写正在运行的轮次。原生 CLI 可能需要更新进程
  或会话，才能接收新配置。
- 每次运行时的资源存储 JSON 和未编码内容分别限制为 64 MiB。超限选择会在启动原生
  Agent 前报错；停用资源不读取正文。
- 推理前，所有选中的资源库 MCP 都必须由原生 CLI 确认已连接。启动失败、策略限制或
  不支持状态查询时会明确报错，不会在缺少工具的情况下继续推理。
- 解绑 Skill 不会抹掉已经载入会话的上下文。需要干净的上下文边界时，应新建会话。
- Spool 不把资源库配置写入原生 Codex/Claude 的用户配置、项目配置或供应商 home；
  已有原生资源保持独立。
- CLI 版本若不支持所需的原生 MCP 或 Skill 能力，请更新 CLI。Spool 不会悄悄模拟
  不支持的原生命令，也不会降级为普通提示词文本。
- MCP 服务和 Skill 脚本**不是操作系统沙箱**。本机可执行程序以主机权限运行，HTTP
  服务会接收发送给它的数据。启用或引用前应审查命令、环境变量、凭据与导入脚本。
  Agent 审批不能替代操作系统隔离。
