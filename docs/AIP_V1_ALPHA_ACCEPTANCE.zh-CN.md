# AIP 第一版 Alpha 验收记录

本记录说明 `aip-v1-native-integration` 第一版在 2026-08-12 的实际完成边界。模型文字不是成功证据；冻结任务、GraphRunner、Harness、Checker、ClaimSet 和保存于本机的运行收据共同构成机器权威。

## 产品定位

AIP 第一版是 Reasonix 原生的人-AI 协作编程运行时，不是新编程语言、新模型或独立 Agent 产品。普通聊天保留 Reasonix 原流程；普通用户的编程请求由 Controller 路由到 AIP GraphRunner。内部角色使用同一模型配置、独立会话和职责上下文，通过结构化证据与共享记忆相互影响，不能共享私有 transcript 或隐藏验收内容。

L1、L2、L3 是按任务需要实例化的责任视图，不是每个任务都必须完整运行的固定三 Agent 流水线。A0/A1 简单任务可以机械跳过 MethodGraph、Reflection 和结果 Critic；复杂或失败任务才启用 L2 方法图、OutcomeCritic 和 L1 仲裁。

## 已实现能力

- `FrozenTask`、验收冻结、revision 和 ExecutionHash 失效规则。
- GraphRunner 唯一调度权威、条件边、跳过、循环上限、暂停恢复和原子收据。
- Verifier、AcceptanceCritic、Builder、Harness、L2OutcomeCritic、L1Arbiter、Checker、L1DeliveryReport 和 DeliverGate。
- L1/L2/L3 同模型身份、独立 session/context/transcript，以及角色工具和证据投影。
- EvidenceGraph、NodeReceipt、AttemptEvidencePublication、ClaimSet 和四份 Markdown 证据投影。
- 六类经历记忆、ContextArbiter、焦点/背景/隐藏状态、revision 校验和 MemoryUseReceipt。
- Web Runtime Observer、Windows UIA/人工降级、隔离 Worker 和锁定 Python 工具链。
- `concise/guided/foundational` 只改变解释深度，不改变冻结任务、验收和成功标准。
- 非阻塞反馈记录的基础类型和入口已保留，但长期用户反馈学习与 Agent 自迭代不属于本次 Alpha 完成声明。

## 免费验证

以下检查在源码 revision `7f38314789fefbba6c6d0ddb11ce1ffdcd6b5c16` 上通过：

- 根模块 `go test ./... -p 1 -count=1` 和 `go vet ./...`。
- Desktop Go `go test ./... -p 1 -count=1`。
- Desktop 前端 `pnpm test:all` 和 `pnpm build`。
- reasonix-lab Node 106 项、PowerShell 合约、pytest 8 项和编码检查。
- `git diff --check`。
- 锁定 Wails v2.12.0 的 Windows amd64 构建与隔离用户目录启动 smoke。

## 真实模型证据

下表只列真实 Reasonix 模型调用达到 `ready` 的最新有效样本。实验在副本中执行，`source_modified=false` 表示原 fixture 未被污染。

| 验收槽位 | 最新 Run ID | 结果 |
| --- | --- | --- |
| 004 string tools | `20260811T182322.182Z-211c61f5` | ready，Harness verified，8 calls |
| 005 retry policy | `20260811T182807.274Z-24cc1b1d` | ready，Harness verified，8 calls |
| 006 status label | `20260811T183122.148Z-7e633c77` | ready，Harness verified，8 calls |
| JSON advisor / expert | `20260811T202521.160Z-da989b15` | ready，9 calls，CNY 0.25129184 |
| JSON advisor / guided | `20260807T145404.308Z-29c947ea` | ready |
| JSON advisor / foundational | `20260807T150749.771Z-8d1f6a0c` | ready |
| CSRF refactor | `20260807T120321.524Z-ad30feca` | ready |
| Quiver refactor | `20260807T141335.492Z-17cc20f8` | ready |
| Web login observer | `20260811T134446.926Z-b50ce619` | ready |
| Windows UIA counter | `20260811T151015.712Z-5efeac9c` | ready |

失败历史没有删除或改写。它们继续保存在 `%APPDATA%\aip-reasonix`，用于证明 false-green、错误测试补丁、工具链失败和模型输出损坏会诚实停止，而不是被汇总成成功。

## 本地 Alpha 构建

- 版本：`v1.19.5-aip-v1.20260812`
- 安装目录：`D:\AI编程项目\Reasonix-AIP-v1`
- 便携包：`D:\AI编程项目\AIP-builds\aip-v1-20260812\Reasonix-AIP-v1-windows-amd64-portable.zip`
- 便携包 SHA-256：`4C0FFC491981F7B5DD71396947C21754296D4269A7EF0B631E8F287F6F960D8D`
- 回滚包：`D:\AI编程项目\AIP-builds\aip-v1-20260812\Reasonix-before-AIP-rollback.zip`
- 回滚包 SHA-256：`CC79DF94C424F0A8F3E3CF298C246938B0002B89798C35FB6AF53122727`

该构建是未签名的个人 Alpha 便携包，不冒充官方安装器。原 npm Reasonix、仓库旧 `reasonix.exe`、配置、会话和记忆均未覆盖。

## 已知边界

- 第一版面向个人日常 Alpha，不承诺公众无监督可靠性。
- 能力获取图和记忆迁移已有权限、类型和确定性测试，但真实跨项目证据仍少于核心编程任务。
- 用户反馈学习、自动生成 Skill/Loop/Graph 和 Agent 自迭代明确延期；不得用基础记录类型宣称已经实现自我进化。
- A4 高风险、隐私、不可逆或依赖人工视觉判断的任务不能自动完成用户验收。
- 模型成功概率只能引用样本量和历史区间；样本不足时必须说明暂无可靠区间。
- Windows Alpha 未经过正式代码签名和 NSIS 发布链，首次启动可能受到系统信誉提示。

## Alpha 完成判定

第一版软件闭环已经可运行：自然语言需求可以被冻结为任务与验收，经按需责任图执行修改，由 Harness 和 Checker 形成真实证据，再由 L1 输出面向用户的完成内容、理由、取舍、风险和限制。后续工作属于真实使用稳定化、能力获取/记忆泛化验证与延期学习功能，不应回写成“第一版核心尚未实现”。
