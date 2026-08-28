# AIP v1.0.0-alpha.4 第一版验收记录

日期：2026-08-28
源码分支：`aip-v1-native-integration`
比赛包源码 revision：`a1212bbbb76b73bfad7b0caeb9fa8773f0fb6323`

本记录只陈述由源码、收据、命令退出码或构建产物支持的事实。模型的自述、一次任务的技术判断，以及研究假设的效果，均不是 AIP 技术成功证据。

## 当前结论

`AIP v1.0.0-alpha.4` 是当前个人使用与比赛展示的 Alpha 构建。它基于 MIT 许可的 DeepSeek-Reasonix 源码继续开发，但作为独立修改发行版 `AIP` 发布，不是上游 Reasonix 的官方版本、模式或插件。

## Alpha.4 比赛发行

Alpha.4 没有新增模型角色、默认模型调用、执行图或第二份状态机。它只将已有 AIP 运行时的公开事实投影到既有工作台，并完成独立品牌与可复现发行包：

- `AIPWorkbenchView` 只从当前 Run 的固定白名单收据读取模型理解、目标/非目标、授权边界、验收、Attempt、可选方法计划、Harness、Checker 和 L1 交付；没有任意路径读取、图状态写入或模型调用。
- 右侧既有“概览 / 文件 / 改动”保持原布局。存在 AIP Run 时，概览显示真实任务和证据；普通聊天没有 AIP Run 时仍显示原 ContextPanel，绝不生成演示数据。
- 该投影不包含隐藏验收、环境变量、凭据、宿主敏感路径、角色 transcript 或私有推理。没有 L2 计划或没有验证证据时，界面明确显示“尚未生成”，不会写成“已验证”。
- 比赛构建的可见产品身份、窗口/托盘文案、启动与帮助文案均为 `AIP`。上游更新服务在比赛构建中禁用，AIP 只接受 AIP 发行包更新；关于页、LICENSE 和 `OPEN_SOURCE_NOTICES.md` 保留 MIT 来源说明。
- 安装器同时写入用户 PATH 并在 Windows 用户命令目录创建薄启动入口；已经打开的 PowerShell 无需手动刷新 PATH 即可解析 `aip`。
- AIP 用户级安装器复制桌面程序到 `%LOCALAPPDATA%\Programs\AIP`，创建桌面和开始菜单快捷方式，并安装 `aip` 命令；它不会删除、移动或覆盖 `reasonix` 命令。

### Alpha.4 免费回归和发行验证

以下源码回归均在 Alpha.4 Workbench/品牌代码提交后完成：

| 验证 | 结果 |
| --- | --- |
| `go test ./internal/aip/... ./internal/aipcli -count=1 -timeout 20m` | 通过。 |
| `go test ./... -p 2 -count=1 -timeout 20m` | 通过。 |
| `go vet ./...` | 通过。 |
| `cd desktop && go test ./... -p 1 -count=1 -timeout 30m` | 通过；Desktop 主包约 439 秒。 |
| `cd desktop/frontend && pnpm test:all` | 通过。 |
| `cd desktop/frontend && VITE_AIP_COMPETITION_BUILD=true pnpm build` | 通过；AIP 工作台分包、中文/繁中包和 bundle budget 均通过。 |
| `cd D:\AI编程项目\reasonix-lab && node scripts/check-all.mjs` | 通过：106 项 Node、5 份 PowerShell 合约、8 项 pytest 与 UTF-8 扫描均通过。 |

发行脚本在真实 Wails 构建中还发现并修复了三个只影响交付、并非运行时的确定性问题：Wails 子进程未继承固定 Go 工具链、当前 Wails 版本输出无扩展名 Windows 文件、该输出未带可读取的 Windows version resource。Alpha.4 脚本现在显式暴露固定 Go、接受两种 Wails 文件名，并使用仓库已有 `windows-resource` 工具为便携副本写入 AIP 图标和 Windows 元数据；便携安装脚本也会广播 PATH 变更。

构建工具链：Go `1.26.5`、Wails `2.12.0`、pnpm `11.19.0`、Windows `amd64`。包目录：

`D:\AI编程项目\AIP-builds\AIP-v1.0.0-alpha.4-20260828-r3`

| 产物 | SHA-256 |
| --- | --- |
| `AIP.exe` | `47e27dc30b58ba2c1535865cc9027d72c18266ef722cb8e66336c8342b376410` |
| `cli\aip.exe` | `b2cd52f1cb0b9ac885e2f7a8e6d2546583c5a3d543807bdb949f11a251aff80a` |
| `AIP-v1.0.0-alpha.4-windows-amd64-portable.zip` | `da807c6218af69cb809ddb96e0526fd392647a5f107a2466bd26a6e205d521e0` |

`build-manifest.json` 记录源码 revision、工具链、成员 SHA-256、MIT 上游说明以及“未跟踪实验产物未进入发行包”；`portable-verification.json` 已解压便携 ZIP 并逐成员复算哈希，所有成员一致。

隔离验证事实：

- `cli\aip.exe help` 显示 AIP 命令面。
- 在独立 `AIP_HOME/AIP_STATE_HOME` 下，`cli\aip.exe smoke 004 --worker mock --checker mechanical --yes` 通过：Run ID `20260827T194558.892Z-d1190ba1`，状态 `ready`，源 fixture 未修改，零 provider 调用。
- `AIP.exe` 的 Windows `ProductName` 为 `AIP`，文件描述为“`AIP 人-AI协作编程工具`”。安装后的桌面程序在独立状态目录启动 10 秒后进程仍存活，并由验证流程正常关闭。
- 安装器已实际写入 `C:\Users\huani\AppData\Local\AIP\bin\aip.exe` 与 `C:\Users\huani\AppData\Local\Programs\AIP\AIP.exe`，创建桌面和开始菜单快捷方式；在刻意移除 AIP bin PATH 后，当前 Windows PowerShell 仍能通过用户命令入口解析 `aip` 与 `AIP` 并输出帮助。重复安装没有产生重复 PATH 项，原 `reasonix` 仍指向 `C:\Users\huani\AppData\Roaming\npm\reasonix.ps1`。

本机没有配置 Midscene 的视觉模型，因此没有把原生鼠标/键盘自动化伪装成已完成的高 DPI 截图验收。现有 Desktop 单元测试、竞争构建、隔离启动 smoke、AIP Workbench 后端/前端测试和静态 bundle 检查均已完成；赛前仍建议人工打开最终 `AIP.exe`，在 `1366×768`、`1920×1080` 与高 DPI 下快速检查右侧概览的长文本换行和空状态。

Alpha.3 保留 Alpha.2 的薄 L1、按需 L2、连续原生 Agent Loop、目录级授权、Harness 环境事实、诚实交付和 L1 理解纠正，只修复一个有确定性证据的安全问题：需要 Fresh-Context Checker 时，Checker 不可用必须 fail-closed，不能再被误当成通过。

统一记忆调用 MoE、强化学习、小模型兼容、自动 Skill、跨任务经验注入和反馈自优化不属于本次修复。后续真实实验只在产生可复现的 AIP 运行时缺陷时驱动 V1 小版本修正。

## Alpha.3 安全修复

- 失败证据：Fresh-Context 模式下 `Checker == nil` 时，旧实现会设置 `Passed=true`，存在绕过独立验收并进入 `ready` 的风险。
- 修复行为：终态固定为 `needs_human_review`，停止原因为 `fresh-context-checker-unavailable`，`Passed=false`、`HardStop=true`，并保留当前 Attempt 与公开证据。
- 权力边界：该分支不重试、不增加 Builder Attempt、不调用额外模型，也不设置 `TechnicalPass`。
- 未改变行为：A0 和完全机械化 A1 的 `mechanical-skip` 仍由显式策略正常通过。
- TDD 证据：新增回归先在旧实现上失败，随后在修复上通过；六个依赖旧隐式 nil-pass 的 fixture 被改为显式声明 `CheckerModeMechanicalSkip`，生产逻辑没有为兼容测试而放宽。

本次相对修复前基线 `5e75b15f` 的生产运行时代码增量为 `+9/-1`。没有新增运行时类型、节点、状态、持久化文件、默认热路径步骤或模型调用，也没有建立第二条 Checker 流程。

## 用户可见的工作方式

```text
用户
  -> L1 人-AI 语义接口
  -> 父会话中的连续 Agent Loop
  <-> 按需 L2 方法支持
  -> Harness 真实证据
  -> 按风险启用 Fresh-Context Checker
  -> L1 证据化交付
```

### L1、理解对齐与交互

- `chat` 保持普通对话；`explore` 进行只读的软件想法或可行性探索；创建或修改软件工程走 `execute` 的 AIP 原生运行时。
- L1 是始终存在的对人责任，不等于每次额外调用一个模型。清晰、低风险任务可以直接形成任务契约并开始工作。
- 从零工程、复杂/高风险任务、真实语义歧义、权限扩大或不可逆行为会先以用户能理解的语言复述目标、边界、成功证据与不做什么；只有价值、范围、权限、验收或人工前提缺失时才提问，每轮最多一个问题。
- 用户对 L1 复述输入文字纠正后，Host 会在冻结前保留初始解释、将纠正作为同一任务的语义输入、运行一次独立的重新对齐，并再次请求确认。第二次仍有偏差时会诚实停止，不会冻结或开始写代码。
- 这条检查点是为了让用户发现并纠正模型的理解偏差。模型第一次是否理解正确不按 AIP 失败计分；AIP 的责任是不能丢失纠正、不能在确认前冻结、不能把纠正静默变成另一项任务。
- `InteractionPolicy` 仅控制本任务的解释深度、提问方式和交付组织，不进入 `FrozenTaskHash`、实现上下文、L2、Harness、Checker、权限或成功状态。用户明确提出的长期交互偏好只投影给 L1。

### 模型自主、L2 与权限

- `FrozenTask` 固定用户的目标、可观察结果、非目标、授权根和验收，不固定文件、命令、算法或实现方案。
- 父 Reasonix 会话承担连续 `AgentExecutionLoop`：模型在批准的项目根内自行读写、运行命令、观察结果和修正。旧 L3/Builder 字段仅用于读取历史收据，不再代表生产中的独立执行人格。
- L2 不是默认流水线。它仅在用户要求规划/调研、模型请求方法支持、高复杂度/高风险、明确能力缺口或重复且有意义的失败后启用。L2 使用同一模型配置但独立 Session、transcript 和 `ContextView`，只能调研、比较方案和发布只读方法建议。
- `AuthorityEnvelope` 授予目录根级权限；Host 继续拒绝禁止目录、全局安装、危险命令、未经批准的外部写入和隐藏验收读取。YOLO 只取消普通审批，不能绕过 AIP 的冻结目录、沙箱与危险操作边界。
- 候选代码最多连续保留三份。候选、方法和证据均未实质变化时，重复尝试会被拒绝。Docker、gamecore、网络或用户必须亲自启动的服务会标记为 `human-prerequisite`，不消耗实现 Attempt。

### 验证与交付

- Harness 是唯一可以产生环境事实和 `verified` 的主体。
- A0 且验收完全机械化时产生机械 Checker-skip 收据；A1 在机械证据不足时才启用 Checker；A2/A3/A4 使用隔离的 Fresh-Context Checker，A4 还需要用户接受。
- Checker 只读取冻结目标、实际 diff、产物和 Harness 证据，不能读取执行 transcript 或隐藏验收。
- 每个终态都有 L1 交付，包括成功、失败、取消、预算停止与人工前提缺失。从零创建按文件、模块、功能说明；修改既有工程按模块和可观察行为变化说明，不要求用户逐行核对代码。
- 交付区分已验证、部分完成、失败、未知和人工项，并说明理由、替代方案、风险、回滚与证据。没有有效历史样本时会明确说明不能给出可靠成功概率。

## 归因原则

每一项真实评测都必须按以下边界记录，不能把模型或环境问题归咎于 AIP：

| 类别 | 例子 |
| --- | --- |
| AIP 运行时问题 | 语义纠正丢失、确认前冻结、错误路由、Attempt 账本被绕过、越权、false-ready、隔离或状态丢失。 |
| 模型能力问题 | 在正确展示目标和证据后仍误解用户意图、选择了差的技术方案、无法写出可运行代码或无法从失败中改变方法。 |
| 环境或人工前提 | Docker、gamecore、网络、依赖、许可证、服务启动或用户授权尚未满足。 |
| 研究假设问题 | 记忆调用、MoE 或强化学习设计即使可运行，也未达到其研究目标。 |

只有第一类才是本 Alpha 需要直接修复的运行时缺陷。第二、三、四类必须保留证据并诚实交付，不能通过增加固定角色或隐藏 Prompt 规则伪装成已解决。

## 本轮源码检查点

| Revision | 已完成内容 |
| --- | --- |
| `272c555e` | 薄 L1、按需 L2、父会话 Agent Loop 与交互策略主体实现。 |
| `ae6c4f5b` | 支持仅创建新路径的隔离执行。 |
| `1e70d19f` | 清晰、范围受限的从零工程走直接路径，不被误判为高风险。 |
| `41b512f5` | 交付展示遵从 `compact|normal|detailed`。 |
| `d125e4d6` | L1 typed correction 在冻结前一次受限重对齐；交互评测记录理解对齐状态但不替模型理解质量打分。 |
| `91f05990` | 冻结 Alpha.3 Checker fail-closed 计划与实验驱动修复规则。 |
| `c3684802` | Fresh-Context Checker 不可用时 fail-closed，并增加红绿回归。 |
| `5bb927ff` | 旧机械验收 fixture 显式声明 `mechanical-skip`，不再依赖 nil Checker 隐式放行。 |
| `aea2db39` | 补齐用户级桌面安装、桌面和开始菜单快捷方式，以及当前终端可用的 `aip` 命令入口。 |
| `a1212bbb` | 修复发行包安装脚本在 Windows PowerShell 5.1 中解析默认输入路径失败。 |

## 免费回归

以下命令均在 `5bb927ff` 运行时代码后重新执行并成功结束：

| 验证 | 结果 |
| --- | --- |
| `go test ./internal/aip/runtime -run 'TestCheckerActivity' -count=1` | 通过；覆盖 Fresh-Context 缺失 fail-closed 和机械跳过。 |
| `go test ./internal/aip/native -run 'TestCheckerMode' -count=1` | 通过。 |
| `go test ./internal/aip/... ./internal/aipcli -count=1 -timeout 20m` | 通过。 |
| `go test ./... -p 2 -count=1 -timeout 20m` | 通过。 |
| `go vet ./...` | 通过。 |
| `cd desktop && go test ./... -p 1 -count=1 -timeout 30m` | 通过；主 Desktop 包耗时约 428 秒，MCP helper 正常结束。 |
| `cd desktop/frontend && pnpm test:all` | 通过。 |
| `cd desktop/frontend && pnpm build` | 通过，bundle budget 通过；构建仅输出上游的 chunk-size 优化提示。 |
| `cd D:\AI编程项目\reasonix-lab && node scripts/check-all.mjs` | 通过：106 项 Node、5 份 PowerShell 合约、8 项 pytest 与 UTF-8 扫描均通过。 |
| `git diff --check` | 通过。 |

新增的 TaskFreezer 回归覆盖：首次理解发布、用户 typed correction、独立重新对齐、第二次确认后才冻结、第二次 typed correction 的诚实停止，以及用户选择“暂停本轮”时绝不冻结。

## Windows Alpha.3 产物

构建在独立干净 worktree 完成，未替换当前日常安装，也未终止任何已有 AIP 进程。

构建来自独立干净 worktree，源码 revision 为 `5bb927ff324cb7bdf4dd24b59f4e5c5a03d1334d`。输出目录：

`D:\AI编程项目\AIP-builds\AIP-v1.0.0-alpha.3-20260827`

| 产物 | SHA-256 |
| --- | --- |
| `AIP.exe` | `1e28c22c3f5eab0115df5c520245e259c855ca7216e259d7c98328b29cd4d776` |
| `cli\aip.exe` | `de8fa963610916e84455600d321e002d6cd10dfc63e486499859a9c517b0e111` |
| `AIP-v1.0.0-alpha.3-windows-amd64-portable.zip` | `85827c1cfe75c96a644cfd5e40a806d7f2251c1d83d717707c4efa46ddfcee26` |

构建工具链：Go `1.26.5`、Wails `2.12.0`、pnpm `11.19.0`、Windows `amd64`。`build-manifest.json` 记录源码 identity、架构增量、载荷和验证状态；便携 ZIP 已解压并逐成员复算哈希，结果保存在 `portable-verification.json`。Alpha.3 没有替换日常安装，因此没有制造一份内容重复的新回滚包；Alpha.2 回滚材料保持不动。

隔离启动验证：

- `cli\aip.exe help` 显示 AIP 命令面，而不是上游 Reasonix CLI。
- `cli\aip.exe smoke 004 --worker mock --checker mechanical --yes` 通过：Run ID `20260827T135045.685Z-0cb937f1`，状态 `ready`，源 fixture 未修改，零 provider 调用。
- `AIP.exe` 使用独立 `AIP_HOME/AIP_STATE_HOME` 启动 12 秒后仍存活；测试进程随后仅由 smoke 自己关闭。

## 已知边界和后续实验

- 这是个人使用/比赛展示 Alpha，不承诺公众无监督可靠性。
- Alpha.1 曾完成一次普通新建 Python 工程的真实模型 smoke；Alpha.3 本轮没有额外产生付费模型调用，因此不能把旧真实模型结果冒充为 Alpha.3 复验。
- 下一阶段的交互真实性评测应使用十类场景的真实模型 trial，分别报告模型理解、AIP 约束、环境前提和研究假设，而不是只报告通过率。
- 统一记忆调用 MoE 与强化学习仍需要独立冻结的实验契约和环境准备。它们只评价 AIP 是否诚实组织、执行、验证和交付，不要求证明研究假设正确。
- 小参数模型调度、强化学习泛化、自动 Skill、跨任务经验注入、反馈自优化和新的认知模块明确不属于第一版。

## 结论

Alpha.4 在 Alpha.3 安全修复基础上，完成了可审计 AIP 工作台投影、独立品牌、禁用上游更新的比赛构建、直接 `aip` 命令以及完整便携包哈希验证。AIP 仍在用户边界内让模型决定如何工作，同时把需求理解可见性、权限、真实验证、独立验收与面向人的交付保留为稳定责任。后续真实实验只用于发现可复现缺陷并产生小版本修正，不能把未验证的模型能力或研究效果宣传为 AIP 已有能力。
