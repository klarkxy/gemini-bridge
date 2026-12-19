# gemini-bridge

确定性本地工具网关（纯 Go 1.27 + MyGo GPU 桌面 UI，零 CGO）。它取代旧的任意 Shell / Skill 安装模型：
沙箱里的代理只能通过 `gb.exe` 调用宿主**显式登记并授权**的 CLI 子命令与 MCP 工具，所有调用都经过统一策略、
工作区边界、PID 身份校验与可回查的任务中心。

## Binaries

| Binary | Subsystem | Role |
|---|---|---|
| `gemini-bridge.exe` | Windows GUI | MyGo 桌面/托盘、服务监听、策略、审批、执行与任务留存 |
| `gb.exe` | Console | Gemini 沙箱 / 本地代理使用的数据面客户端（发现、调用、回查、取消） |
| `gbctl.exe` | Console | 本机 Agent 管理入口（安装、启停、工具/MCP/工作区/认证管理） |

三条二进制在 `CGO_ENABLED=0` 下构建。只有 GUI 使用 `-ldflags "-H=windowsgui"`。

```powershell
.\scripts\start.ps1 -Build
```

## Architecture (frozen contracts)

- **双管道分权**：数据面 `\\.\pipe\gemini-bridge`（ACL：当前用户/BA/SY 完全控制，`S-1-15-2-1` 仅 `GRGW`，
  `PIPE_REJECT_REMOTE_CLIENTS` + `FILE_FLAG_FIRST_PIPE_INSTANCE`）；管理面 `\\.\pipe\gemini-bridge-admin`
  （仅当前用户 + SYSTEM，拒绝 AppContainer，独立管理凭证）。
- **鉴权链**：本地 Pipe ACL → `PeerVerifier`（`GetNamedPipeClientProcessId` + `QueryFullProcessImageName` +
  程序身份哈希；管理面额外校验非 AppContainer 且同用户）→ `ConstantTimeCompare` Token → 策略。
  数据面 token 解析顺序：`-key` > `GEMINI_BRIDGE_TOKEN` > `gb.exe` 同目录 `gb.token`。
- **配置 v2**（`config.json`，0600，原子替换 + 受限 ACL）：`armed` 默认 `false`（Paused）、无启用工具、
  无隐式工作区。旧版 `auto_approve` / `file_bridge_dir` 迁移时无条件废弃，备份为 `config.json.v1.bak`。
- **策略引擎**：`gb run` 的 argv 原样透传（零 Shell 拼接，`exec.CommandContext`）。匹配完整 leaf 子命令前出现
  任何 `-` 开头参数 → `rejected / pre_command_flag`；内置 `gh / git / docker / wrangler / cf / kubectl`
  预设与不可覆写的硬黑名单；`.cmd/.bat/.ps1` 包装器直接拒绝；工作区按真实路径（链接/Junction 解析）校验。
- **两级 help 懒加载**：添加/扫描探测一级，展开 group 才按需探测二级（5s、256 KiB、按程序身份失效）；
  支持手动补填与单命令模式；缓存仅作描述，不承载授权。
- **MCP Client**：官方 `github.com/modelcontextprotocol/go-sdk/mcp v1.9.1`，支持 `stdio` 与 `Streamable HTTP`
  （HTTPS，或本机回环 HTTP），`tools/list` 分页发现，新工具默认 Deny，Schema 实质变化撤销旧授权。
- **任务中心（JobManager）**：提交与等待分离；`gb run/call` 生成 128 位 `job_id`，默认 `-wait 45`（0–45），
  断管/超时/强杀不杀死服务端任务；同 ID 原子去重与冲突破检测；单向状态机；审批/执行前复核策略与程序身份；
  Windows Job Object 取消进程树；合并输出全局字节游标分页（32 KiB/页、UTF-8 边界）、单任务 256 KiB、
  全局 32 MiB、留存 200 条、TTL 24 小时。
- **零打扰提示**：默认不弹右下角 OS 系统通知（待审批、任务完成、Peer 拒绝等事件不触发系统 toast）；
  状态通过托盘 tooltip、待批/运行中计数菜单项、窗口标题与窗内提示呈现。

## Data-plane CLI (`gb.exe`)

```text
gb list
gb help [tool] [subcommand...]
gb run  [-cwd DIR] [-wait 45] [-session S] [-key TOKEN] [-pipe PIPE] [-json] <tool> -- <subcommand> [args...]
gb call [-cwd DIR] [-wait 45] [-session S] [-key TOKEN] [-pipe PIPE] [-json] <server>.<tool> [--json '<object>']
gb health
gb job list
gb job status <job_id> [--offset N]
gb job wait   <job_id> [-wait 45] [--offset N]
gb job cancel <job_id>
```

- `gb run` 中第一个 `--` 是网关分隔符，之后的参数逐个原样传给策略引擎。
- `gb call` 中 `--json` 是 MCP 工具参数对象，`-json` 是客户端输出 JSON 的开关。
- 退出码：`0` 成功 · `1` 失败 · `2` 用法/请求错误 · `20` 排队/运行中 · `21` 待审批 ·
  `22` 拒绝（含 Paused/硬拒） · `23` 未授权 · `24` 执行超时 · `25` 已取消 · `26` 过期/不存在 ·
  `27` Pipe 通信错误 · `28` job_id 冲突/容量限制。原生退出码落在保留区间时进程退出 `1`，JSON 保留真实值。
- 未完成响应包含 `job_id`、`status`、`terminal:false`、当前输出、`next_offset` 与后续命令提示。
  回执丢失时客户端只按原 `job_id` 查询，绝不自动重提。

## Management CLI (`gbctl.exe`)

```text
gbctl install [--strict]
gbctl start | stop | status | arm | pause
gbctl tool list | add | remove | enable | disable | scan | set-policy | manual-add | expand
gbctl mcp  list | add | remove | enable | disable | refresh | set-policy
gbctl secret set <ref>          (value read from stdin)
gbctl workspace list | add | remove | set-default
gbctl auth status | rotate | set-strict on|off
gbctl job list | cancel <job_id>
gbctl audit
```

所有命令支持 `-config PATH`、`-install-dir DIR`、`-json`。服务运行时走管理管道；服务未运行时通过同一份配置锁与
`Service` 代码路径离线执行（单写者）。`gbctl install` 部署 `gb.exe` 与 `gb.token` 到 `~\.gemini\users\user1\`
并记录程序身份；`--strict`（或 `gbctl auth set-strict on`）删除 `gb.token` 并轮换 token。

## Security notes

- `Paused` 下数据面所有请求（包括 `health`、`list`、`help`、`job.*`）立即返回 `rejected / paused`（退出码 22）。
- 工作区校验只覆盖网关能识别的目录与路径参数边界；普通宿主进程或第三方 MCP Server 仍可能访问其他文件，
  本网关不承诺完整文件系统沙箱。
- 结果仅在本服务进程存活期间保留（有界）。服务重启或结果淘汰后的未知 ID 明确返回不可查，不自动重试执行。
- `config.json`、`secrets/`（DPAPI 加密、仅当前用户 + SYSTEM ACL）、`help_cache.json`、`mcp_cache.json`
  位于宿主程序同目录（可用 `-config` / `GEMINI_BRIDGE_CONFIG` 覆盖），不放在 Gemini 可写工作区。

## Documentation

- Agent 使用指南（沙箱命令 / `gb` / 云端 API 分工、退出码与断连恢复、幂等边界、Worktree 与多根配置）：[docs/agent-usage.md](docs/agent-usage.md)

## Development

```powershell
$env:CGO_ENABLED = "0"
go test ./...
go vet ./...
```

## License

[The Star And Thank Author License (SATA) 2.1](LICENSE) · Copyright © 2026 klarkxy(https://github.com/klarkxy)
