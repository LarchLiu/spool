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

只有确切的本机 Desktop 设置 WebView 可以管理此资源库，没有 HTTP 管理 fallback
或远端资源库管理入口。普通 Web/PWA 和 Android 只显示非敏感项目摘要与 Skill 菜单
来源。Android 的服务器设置仍然只是连接配置，不是服务器管理页。现有 settings MCP
能力不会读取或修改资源库。

### MCP 配置

JSON 编辑器接受单个 MCP 配置，不是整个原生配置文件。本机进程使用 `stdio`：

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

`env` 和 `headers` 是可选的字符串键值映射。省略字段表示保留已保存的值，显式 `{}`
清除对应映射，提供新映射则整体替换。详情编辑器只返回已配置的键名，绝不返回已保存
的凭据值。周期设置快照只包含摘要，不含 MCP 命令、凭据或 Skill 资源。刚输入的凭据
会暂时留在保存前的草稿中，请勿对含凭据的草稿截图。

### Skills

通过已有原生目录选择器选择包含 `SKILL.md` 的本机目录，填写名称和说明，然后使用
**导入 Skill**。导入只复制并校验文件，不执行脚本、不获取包、不运行安装程序，也不
进行市场下载。

也可以留空导入目录，直接编辑 **SKILL.md 正文**。正文需要正常的 Skill frontmatter
（包括名称和说明）。资源库显示名称与说明独立于正文的原生元数据，例如显示名称可以是
“项目检查”，而 `SKILL.md` 的原生命令名是 `inspect-library`。保存只替换 `SKILL.md`，
保留原有其他文件与可执行标记。再次从目录导入时，以该目录内容重新导入整个 Skill。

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
