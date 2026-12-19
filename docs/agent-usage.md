# Agent 使用指南（gemini-bridge）

本文面向在 Gemini 沙箱 / 本地 Agent 中使用 `gemini-bridge` 的开发者，说明什么时候用沙箱命令、云端 API 还是 `gb run`，以及退出码、断连恢复、幂等边界与 Git Worktree 配置。所有命令语法以当前 `gb.exe` / `gbctl.exe` 的 `--help` 输出为准。

## 1. 能力分工

| 场景 | 推荐入口 | 说明 |
|---|---|---|
| 在受限沙箱内做文件读取/编辑、轻量脚本、运行已允许的命令 | 沙箱命令 | 受沙箱自身网络与文件边界约束，不经过宿主工具网关。 |
| 调用托管 API / 远程服务（模型、GitHub/GitLab API、Cloudflare API 等） | 云端 API / 官方连接器 | 走网络访问，不需要宿主机执行本地 CLI。 |
| 调用**宿主已登记并授权**的 CLI（`git`、`gh`、`docker`、`go`、`cargo`、`rg` 等）或 MCP 工具 | `gb.exe`（`gb run` / `gb call`） | 经确定性策略、工作区边界、PID/身份校验、审批与任务中心执行；不是任意 Shell。 |

使用前先发现当前真正可用的能力，不要假设某个子命令已经授权：

```text
gb list                      # 已启用工具与已授权的叶子子命令 / MCP 工具
gb help <tool>               # 某工具的命令目录与策略（group 可继续 gb help <tool> <group>）
gb help <tool> <subcommand>  # 单个叶子命令的用法、策略与说明
gb help <server>.<tool>      # MCP 工具的 inputSchema 与策略
gb health                    # 服务可达性、Armed/Paused、待批/排队/运行计数（不是 gb ping）
```

`gb` 的位置：安装器会把 `gb.exe` 与 `gb.token` 部署到 `~\.gemini\users\user1\`（默认安装目录）。令牌查找顺序为 `-key` > 环境变量 `GEMINI_BRIDGE_TOKEN` > `gb.exe` 同目录的 `gb.token`；严格模式下不落盘 `gb.token`，必须显式提供 `-key` 或 `GEMINI_BRIDGE_TOKEN`。管道名默认 `\\.\pipe\gemini-bridge`，可用 `-pipe` 或 `GEMINI_BRIDGE_PIPE` 覆盖。

## 2. 常用调用

```text
gb run  [-cwd DIR] [-wait 45] [-session S] [-key TOKEN] [-pipe PIPE] [-json] <tool> -- <subcommand> [args...]
gb call [-cwd DIR] [-wait 45] [-session S] [-key TOKEN] [-pipe PIPE] [-json] <server>.<tool> [--json '<object>']
```

- `gb run` 中第一个 `--` 是网关分隔符，之后的参数逐个原样传给宿主 CLI（零 Shell 拼接）。
- `gb call` 中 `--json` 是 MCP 工具的参数对象，`-json` 是客户端输出 JSON 的开关。
- `-cwd` 必须位于宿主配置的 `workspace.roots` 内；不传时使用宿主默认工作区。
- `-wait` 取值 `0..45`，默认 `45` 秒。短任务用默认值即可；长任务建议 `-wait 45` 循环 `gb job wait <job_id> -wait 45`，不要因等待返回就重提新任务。
- 所有数据面请求在网关 `Paused` 时立即返回拒绝（退出码 22）；等待宿主在桌面端切换到 Armed。

## 3. 退出码处理

| 退出码 | 含义 | 建议处理 |
|---|---|---|
| `0` | 成功（`completed` 且工具退出码 0，或纯协议操作成功） | 可继续下一步。 |
| `1` | 工具失败 / 非零退出（或保留区原生码映射，真实值见 JSON `exit_code`） | 读取 JSON 的 `exit_code`、输出与错误信息，失败早停。 |
| `2` | 用法错误 / 请求无效 | 修正参数或语法。 |
| `20` | 排队 / 运行中（等待预算内未结束） | **不是失败**：继续 `gb job wait <job_id> -wait 45` 或 `gb job status <job_id>`，任务仍在服务端执行。 |
| `21` | `pending_review` 待宿主审批 | **不是失败**：任务尚未执行；等待宿主在桌面/托盘审批，随后用同一 `job_id` 回查，不要重提。 |
| `22` | 被拒绝（策略拒绝、硬黑名单、工作区越界、Paused 等） | 查看 JSON `error_code` / `error`；不要绕过策略重试。 |
| `23` | 未授权（令牌、调用方进程路径/身份或会话不匹配） | 检查 `gb.token` / `-key`、客户端安装与严格模式设置。 |
| `24` | 执行超时 | 任务已超时终止，查看输出与 `error_code`，必要时调整超时或请求范围。 |
| `25` | 已取消 | 确认取消来源；不要自动重放。 |
| `26` | 任务不存在 / 结果已过期 | 结果仅在服务进程存活期间留存（有界）；见下方“幂等边界”，不要仅凭查不到推断未执行。 |
| `27` | 管道通信错误（提交或查询的传输不确定） | **不要直接重提新任务**：先用同一 `job_id` 执行 `gb job status <job_id>` / `gb job wait <job_id>` 确认结果。 |
| `28` | `job_id` 冲突或容量上限 | 检索现有任务；等待容量释放。 |

## 4. 断连恢复与回查

1. 提交响应/等待返回中出现的 `job_id` 是唯一回查凭据。客户端在提交回执丢失时只按原 `job_id` 查询，绝不自动重提。
2. 若进程重启或丢失了 `job_id`，先查 `gb job list`（仅列出当前令牌主体自己的任务，按时间倒序）：

```text
gb job list [-limit N]
gb job status <job_id> [--offset N]
gb job wait   <job_id> [-wait 45] [--offset N]
gb job cancel <job_id>
```

3. `status=queued/running/pending_review` 时用 `gb job wait` 继续等待；输出较大时用 `--offset` 从 `next_offset` 续读。
4. 取消任务用 `gb job cancel <job_id>`，入口在桌面端或 `gbctl job cancel <job_id>`；取消不会重放任务。

### 幂等边界

- 任务结果与 `job_id` 查询只在**原服务进程存活且任务仍在留存期内**有效（默认上限 200 条 / TTL 24 小时，可按 `limits` 配置收缩）。
- 服务重启、结果被淘汰（退出码 26）或数据面 Token 轮换后，**不能仅凭“查不到”推断任务未执行**；需要人工/宿主审计确认后再决定是否重新发起。
- 每次 `gb run` / `gb call` 默认生成新的 128 位 `job_id`；相同参数不会默认合并，只有显式复用同一 `job_id`（或后续版本提供的幂等键能力）才会复用原任务账本。不要在未确认结果前用新 `job_id` 重放有副作用的操作。

## 5. 多步验证与失败早停

多步流水线（例如：构建 → 测试 → 推送）中，每一步都必须确认以下三个条件同时成立后才进入下一步：

- `terminal == true`
- `status == "completed"`
- `exit_code == 0`

`gb job list` 成功只说明查询本身成功，不代表其中的任务成功；`gb run -json` / `gb job wait -json` 返回的 JSON 才是判定依据。任何一步失败、超时、取消或待审批未决，都应立即停止后续步骤并报告 `job_id` 与原因，不要继续执行依赖该结果的命令。

## 6. 工作区与 Git Worktree 配置

`workspace.roots` 是允许访问的宿主绝对目录列表，`workspace.default` 是未传 `-cwd` 时的默认目录。未配置默认目录时数据面请求默认拒绝（Fail-Closed）。

```json
{
  "workspace": {
    "roots": [
      "C:\\Users\\you\\projects\\repo",
      "C:\\Users\\you\\worktrees\\feature-x"
    ],
    "default": "C:\\Users\\you\\projects\\repo"
  }
}
```

也可以由宿主通过管理命令配置：

```text
gbctl workspace add <绝对目录>
gbctl workspace set-default <绝对目录>
gbctl workspace list
```

Git Worktree 建议把主仓与工作树分别登记为允许根目录，然后用 `-cwd` 指向实际工作目录：

```text
gb run -cwd C:\Users\you\worktrees\feature-x git -- status --short
gb run -cwd C:\Users\you\worktrees\feature-x git -- rev-parse --abbrev-ref HEAD
gb run -cwd C:\Users\you\projects\repo git -- worktree add C:\Users\you\worktrees\feature-y -b feature-y
```

- 仅登记主仓时，`-cwd` 指向未登记的工作树会因工作区越界被拒绝；请显式把工作树目录加入 `workspace.roots`。
- 使用 `-cwd` 而不是 `git -C <越界路径>`：`git -C` 的路径同样受 `workspace.roots` 校验。
- `git config`、凭证辅助、`-c`/`--config-env` 等属于硬黑名单，无法通过策略解锁；Worktree 操作使用已授权的 `worktree`/`status`/`fetch`/`merge`/`push` 等叶子子命令。
- 沙箱内 `HOME`/`~` 与宿主路径可能不同；请始终使用宿主绝对路径（并位于允许根目录内）作为 `-cwd`。

## 7. 子进程环境（宿主配置）

CLI 子进程默认只继承最小基础环境，并注入非交互保护变量，避免凭证/登录提示挂起：

- 默认注入：`GIT_TERMINAL_PROMPT=0`、`GCM_INTERACTIVE=never`、`GH_PROMPT_DISABLED=1`
- 默认放行：`HTTP_PROXY` / `HTTPS_PROXY` / `ALL_PROXY` / `NO_PROXY`（大小写不敏感）与 `XDG_CONFIG_HOME` / `XDG_CACHE_HOME` / `XDG_DATA_HOME` / `XDG_STATE_HOME`
- 按预设放行工具链缓存：`go`（`GOPATH`/`GOMODCACHE`/`GOCACHE`/`GOPROXY` 等）、`cargo`（`CARGO_HOME`/`RUSTUP_HOME` 等）、`ruff`、`uv`

可在 `config.json` 的 `env` 区段扩展（配置文件受 0600 与受限 ACL 保护）：

```json
{
  "env": {
    "allow": ["MY_EXTRA_VAR"],
    "tool_allow": {
      "gh": ["GITHUB_TOKEN"],
      "go": ["CUSTOM_GO_FLAG_SAFE"]
    },
    "overrides": {
      "GIT_TERMINAL_PROMPT": "1"
    }
  }
}
```

- `GEMINI_BRIDGE_*`、基础系统变量、命令注入型变量（如 `GIT_SSH_COMMAND`、`LD_PRELOAD`、`NODE_OPTIONS`）永不透传，配置校验会直接拒绝。
- 凭证类变量默认不透传；需要时在 `env.allow` 或 `env.tool_allow` 中显式确认。`env.overrides` 只接受非凭证、非受保护变量（不要把密钥写进配置）。
- Help 探测与 MCP `stdio` 仍使用独立最小环境，不继承上述 CLI 白名单或非交互默认值（MCP 的秘密只通过 `gbctl secret set` + `--env KEY=REF` 注入）。

## 8. 管理入口（宿主侧）

```text
gbctl install [--strict]
gbctl start | stop | status | arm | pause
gbctl tool list|add|remove|enable|disable|scan|set-policy|manual-add|expand
gbctl mcp list|add|remove|enable|disable|refresh|set-policy
gbctl secret set <ref>                 # 值从 stdin 读取
gbctl workspace list|add|remove|set-default
gbctl auth status|rotate|set-strict on|off
gbctl job list|cancel <job_id>
gbctl audit [list] [-limit N]
```

管理命令与服务运行时经管理管道执行，服务停止时通过同一份配置锁离线执行并写回同一配置。所有命令支持 `-config PATH`、`-install-dir DIR` 与 `-json`。
