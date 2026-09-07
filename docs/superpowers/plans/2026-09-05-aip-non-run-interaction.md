# AIP Local Interaction Closure Implementation Plan

> **For agentic workers:** Use the `executing-plans` skill in this same conversation, task by task. The user already selected inline execution. Checkboxes below record implementation progress, not design approval. Do not start another task or request that choice again.

**Goal:** AIP 能在同一父会话中先读取获准的本地资料、解释理解、逐步澄清，再按用户意图进入工作；普通聊天不承担任务执行流程的开销。

**Architecture:** Interaction 拥有本轮含义和父会话，Authority Governor 统一签发授权，Execution 复用拆出的模型/上下文/工具循环机制。探索不伪造 Run；模型的任务提案不能签发权限或冻结尚待用户决定的理解。每次接管都使被替代的 AIP 调用路径退出，不包住完整旧 Agent 产品生命周期。

**Tech Stack:** Go 1.26.5；现有 provider、agent.Session、tool.Registry、文件工具、artifact、authority、work、state 和 outcome 包；不引入依赖或更换 Sandbox。

---

## 1. 计划前事实与边界

- 分支：`aip-clean-core-design`；计划基线：`2d6c24abd`。
- [x] 读取产品入口审计、Interaction、Host、Authority、Execution 和低层循环实际调用。
- [x] 本轮运行 `go test ./internal/aip/... ./cmd/aip`，退出码 0。
- [x] Explore/Clarify 缺口先建立并执行失败测试；基线收据保存在被忽略的 `artifacts/interaction-plan-baseline/`。
- 实施后已重跑全仓 Go 与 `go vet`；完整结果见阶段报告。Desktop、安装回归和付费模型实验仍未执行。
- 本计划不是安装版修复声明。旧 Desktop/CLI/ACP 尚未迁移，本阶段不覆盖安装、不升级版本号、不推送 GitHub。

已确认的代码缺口：

| 位置 | 现状 | 需要替代的责任 |
| --- | --- | --- |
| `internal/aip/host/host.go` | `Decider.Decide` 只有字符串输入；Host 只接收 chat/run，合法 explore/clarify 返回错误 | 文本猜测式入口改为有真实资料上下文的 Interaction |
| `internal/aip/interaction/provider.go` | 一次请求强制只调用 `aip_submit_turn`，没有读工具；只有 Provider 层父会话 | 单次提交协议改为可读取资料的同一交互协议；父会话仍只由 Interaction 提交 |
| `internal/aip/authority/authority.go` | Grant 必须有 Run 和 lineage；输入先散列、后检查读授权 | 同一个 Governor 支持非持久 Turn 主体；在读取内容前检查授权 |
| `internal/aip/execution/engine.go` | 仍构造 `agent.New(...).Run(...)` | 仅复用低层循环机制，不继承其旧产品判断 |
| `internal/agent/run_loop.go`、`internal/agent/agent.go` | 含任务关键词判断、旧 readiness、todo、恢复与交付逻辑 | 先测试其可达性，再拆纯协议机制；不能因代码存在就声称所有规则已经生效 |

当前 `DeliveryProfile` 默认关闭，不能把其可选行为说成 Clean Core 已发生的故障。但 `Agent.Run` 并非天然纯执行原语，接入第二个调用者前必须明确调用边界。

本阶段只关闭**本地 Interaction 闭环**。公网搜索、MCP、后台终端、跨进程聊天恢复、UI 权限档位编译和正式入口切换分别属于后续迁移项，不能随着本阶段测试通过被标记完成。复杂只读审计仍可成为 Run，不能把 Run 等同于写文件。

## 2. 固定设计

### 2.1 一轮交互的输入与结果

修改现有 `Decider` 接口，删除旧签名及兼容重载，不新增路由器：

```go
type Decider interface {
    Decide(context.Context, interaction.Request) (interaction.Result, error)
}

// Added in internal/aip/interaction/interaction.go.
type Request struct {
    ConversationID string
    TurnID         string
    UserInput      string
    InReplyToTurnID string
    ConfirmUnderstandingID string
    Workspace      string
    Inputs         []work.InputArtifact
    Authority      authority.Grant
}
```

`Host.TurnRequest` 增加 `ConversationID`、`InReplyToTurnID`、`ConfirmUnderstandingID`；`Receipt` 增加 `TurnID`、`UnderstandingID`、`Understanding *work.ContractDraft`。这些是关联标识和现有草稿的只读投影，不是另一套任务数据库。

Interaction 为 `Result` 增加非模型输入字段 `UnderstandingID`（`json:"-"`），根据验证后的草稿计算；模型提交 schema 不开放这个字段。Host 原样传入关联信息，Interaction 是确认有效性的唯一检查者，Host 只编排后续持久工作。已有父会话中保存的是“模型理解/提案”，不得因为其中 disposition 为 run 就声称执行已启动；实际启动结果只认 Host 返回的 RunID 与 Receipt。

- 纯文本普通聊天不要求工作区或 Grant，不探测磁盘，不创建 Run/Candidate/Attempt，不调用 Harness、Checker 或额外分类模型。
- 同一 `ProviderDecider` 只属于一个 ConversationID；不同会话独立。不得用全局锁串行所有任务。
- 只有携带工作区/资料且需要使用时才准备只读上下文。未授权路径的名称、正文不能悄悄进入云模型请求。
- 本地检查结果作为有来源的 tool result 进入当前交互；附件正文始终是数据，不是覆盖系统要求或用户约束的指令。
- `chat / explore / clarify / run` 是本轮结果；实际用了只读工具就不能把收据标为无工具 chat。`run` 表示模型提交的提案已被 Host 接受，不是模型自行开始工作。

### 2.2 同一份 Authority，允许不同主体

修改 `Grant`、`GrantSpec`、`validateGrant`、`Gate`，不增加第二个权限框架：

```go
func (g *Governor) NewInteractionGrant(
    id, conversationID, turnID string, scope Scope,
) (Grant, error)

func ValidateForTurn(grant Grant, conversationID, turnID string) error
```

- Grant 增加 ConversationID/TurnID 主体字段。合法主体必须恰好为 Turn，或现有 Run/lineage；不能同时有效，也不能全空。
- 非 Run Grant 由同一 Governor 从已有 Scope 收窄为本轮必要读取/披露能力；不得扩大输入 Scope。不可用能力不注册执行器，也不能由模型文字扩大。
- Turn Grant 不保存为 Run 记录、不写 state.Store；其 JSON 持久化明确拒绝。现有 Run Grant 的签名线格式不变，旧恢复测试继续通过。
- READ_LOCAL 与 DISCLOSE_TO_MODEL 独立。Host 可在获得本地读授权后识别/散列输入，但未获披露授权时，禁止将内容和派生文本发给 Provider。普通文档不擅自扩大为可联网上传任意网站。
- 用户选择附件是产品授权的输入事实；本阶段调用方必须显式提供相应 Scope。未来唯一权限编译器处理用户选择，Worker、解析器和 UI 均不得自行补授权。
- 先核验 InputSpec 目标的读授权，再复用 `work.RegisterInputs`。解析复用已有 `artifact.NewInspector`，不新写 Word/PDF 解析链。
- 读取后的输入身份与散列随理解关联；进入 Run 时重新检查一致性，不能静默重登记成另一个内容版本。
- 无工作区的项目外绝对路径附件也可使用；相对路径缺少明确基准时拒绝该操作，不能默认扩展到进程当前目录。
- 只读探索不默认执行无约束 Shell。已有解析器可读的文档不能被要求先进入写任务。需要现有能力无法完成的解析时，解释实际能力缺口，不把扫描 PDF、加密文件误报为普通读权限不足。

### 2.3 复用循环机制，不复用旧产品判断

在 `internal/agent/protocol.go` 提供一个无产品状态的协议原语，供 Interaction 和 Execution 共用。它替代 AIP 路径中的 `ProviderDecider.complete` 和 `Agent.Run`，不是第三条可并存执行流程。

```go
type ProtocolRequest struct {
    Provider provider.Provider
    Messages []provider.Message
    Tools    *tool.Registry
    Gate     Gate
    Sink     event.Sink
    FinalTool string
    MaxSteps  int
}

type ProtocolResult struct {
    Messages  []provider.Message
    FinalText string
    FinalCall *provider.ToolCall
}

func RunProtocol(context.Context, ProtocolRequest) (ProtocolResult, error)
```

这些字段只处理 Provider 协议、消息和工具。原语没有 Run、Contract、Authority Governor、Acceptance、Delivery 或旧 readiness/todo/Goal 概念。

- 先映射 `streamTurn`、`stream`、工具批次执行中可迁出的机械步骤，保留已有 Provider/Context/Tool/Terminal 实现。不得复制整个 `Agent` 到新目录。
- 返回最终文字只代表模型本轮结束；在持久工作中仍由 AIP 的证据与验证链判断结果。
- Interaction 使用现有 `aip_submit_turn` 作为终结协议，读取工具与终结协议在同一模型请求中可选。它不是 filesystem action，原语识别后返回，Interaction 再严格解析，不需要给该工具伪造读写权限。
- 终结调用不得与其他调用混在同一批；必须先检查整批再执行，防止“提交 Run 后仍偷偷读写”。重复终结、损坏 JSON、取消后迟到的结果不提交父会话。
- 有普通工具调用时必须有合法 Gate；缺少 Gate 或未注册工具要在执行前报错，不能沿用旧接口中 nil Gate 等同允许的默认行为。纯文本与终结协议不需要文件授权。
- Provider 特有的消息/推理协议继续复用已验证机制；不为了本轮任务选择语言、命令或版本。
- Context 压缩、预算、错误重试若会增加调用，必须作为显式机制记录；普通一轮聊天仍只调用一次，不强制追加“工具调用后再总结”模型请求。
- 若拆出此原语必须大面积重写原 Agent Loop，停止该批并报告耦合点，不写第三个简化循环绕开，也不靠关闭旧 gate 的开关完成融合。

### 2.4 澄清、纠正与入场

- 复用 `ContractDraft.UnresolvedDecisions`。澄清中的草稿允许可观察结果尚未齐全；只有正式 Run 才使用完整 `work.ValidateDraft`。避免“想法还没整理好，就先逼用户写规格”。
- Clarify 只容纳一个非空的待决定项；Receipt 由该字段投影一个问题，不能一个面板塞多道必答题。对模型在一句话里藏多问的情况，用真实交互评测发现，不增加标点/关键词计数器假装理解语义。
- 待确认理解保存在唯一父会话的已验证交互记录中。UnderstandingID 从草稿与输入身份的确定性内容生成，不创建另一份 FrozenTask。
- `InReplyToTurnID` 指向当前问题；自由纠正保留原文并生成新的理解标识，旧标识失效。需要确认的草稿只接受调用方携带匹配的 `ConfirmUnderstandingID`，执行模型不能给自己填确认。
- 关联检查在 Interaction 调用模型前完成；结果草稿又必须与本次确认的内容标识一致。模型若在确认轮重新改变目标或约束，就返回待确认的新理解，不能把对旧理解的确认移用到新草稿。待确认项仅使用当前父会话的一份记录，不在 Host 再建一张待办状态表。
- 简单、明确、已有授权且没有待决定项的任务继续沿用直接入场能力；不能为了上述校验把全部任务变成强制点确认。
- 用户纠正后仍有冲突就停留在对话中。AIP 机械保证旧标识不能冻结；是否真正理解新要求仍需行为评测，不能承诺模型绝不再误解。

## 3. 实施任务

### Task 1: 先固定失败与保留基线

**Files:** 新建 `internal/aip/e2e/interaction_e2e_test.go`；复用 `chat_e2e_test.go` 的 MockProvider 与 Host 夹具；补充 `internal/aip/execution/engine_test.go` 的旧策略影响测试。

- [x] 加入下面可在当前接口编译的两个测试，不修改生产代码。

```go
func TestInteractionExploreAcceptedWithoutRun(t *testing.T) {
    model := testutil.NewMock("explore", interactionTurn(
        `{"disposition":"explore","message":"Read-only findings."}`))
    root := t.TempDir()
    receipt, err := newInteractionHost(t, model, root).HandleTurn(
        context.Background(), host.TurnRequest{UserInput: "Inspect the project."})
    if err != nil { t.Fatal(err) }
    if receipt.Disposition != interaction.Explore || receipt.RunID != "" {
        t.Fatalf("unexpected receipt: %+v", receipt)
    }
    assertDirectoryEmpty(t, root)
}

func TestInteractionClarifyAcceptedWithoutRun(t *testing.T) {
    model := testutil.NewMock("clarify", interactionTurn(`{
        "disposition":"clarify","message":"Which result matters first?",
        "task_contract":{"goal":"Organize the user's idea",
        "observable_results":["One agreed next result"],
        "unresolved_decisions":["Which result matters first?"]}}`))
    root := t.TempDir()
    receipt, err := newInteractionHost(t, model, root).HandleTurn(
        context.Background(), host.TurnRequest{UserInput: "Help me shape an idea."})
    if err != nil { t.Fatal(err) }
    if receipt.Disposition != interaction.Clarify || receipt.RunID != "" {
        t.Fatalf("unexpected receipt: %+v", receipt)
    }
    assertDirectoryEmpty(t, root)
}
```

- [x] 执行 `& $go test ./internal/aip/e2e -run '^TestInteraction(Explore|Clarify)AcceptedWithoutRun$' -count=1 -v`。预期因当前 Host 不支持两种 disposition 而 FAIL；编译错误、缺依赖不算目标失败。
- [x] 记录旧循环实际可达方法和默认配置，分别标注“执行机制”“AIP 策略”“旧重复策略”“本组合未启用”，不能只统计 import。
- [x] 保存失败日志到被忽略的 `artifacts/interaction-plan-baseline/`；记录 revision、命令和错误，禁止记录密钥。

### Task 2: 收束协议执行责任

**Files:** 新建 `internal/agent/protocol.go`、`protocol_test.go`；按 Task 1 映射有限提取 `internal/agent/agent.go`、`run_loop.go` 的机械 helper；修改 `internal/aip/execution/engine.go`、`internal/aip/interaction/provider.go` 和对应测试。

- [x] 先用脚本 Provider 测“无工具最终回答一次调用”“读取工具后继续”“混合终结批次零执行”“有工具但缺 Gate 时零执行”“取消后迟到结果无提交”“Worker done 不会直接升级验证”。
- [x] 按 2.3 提取并实现 `RunProtocol`；只有输入消息副本和当前调用局部状态，不新增会话存储。
- [x] 同一批切换 Interaction 与 Execution，删除 `ProviderDecider.complete` 和 AIP 内的 `agent.New(...).Run(...)` 调用；`agent.Session` 继续作为消息机制使用。
- [x] 对旧循环依赖做源码/调用断言，并运行现有写文件、终端、拒权、故障诊断 E2E。协议闭环不能以丢失成熟能力为代价。
- [x] 未触发 2.3 的大改条件；AIP 两个调用点在同一批退出旧循环，没有保留双轨 fallback。

### Task 3: 本轮授权与真实读取

**Files:** 修改 `internal/aip/authority/authority.go`、`gate.go`、对应测试，`internal/aip/work/input.go`、`input_test.go`，`internal/aip/interaction/interaction.go`、`provider.go`，`internal/aip/host/host.go`；读取实现复用 `internal/aip/artifact` 和 `internal/tool/builtin`。

- [x] 先建立 Turn/Run Grant 互不代用、伪造主体、缺披露授权、未授权输入在散列前被拒绝、旧 Run 签名恢复不变的测试。
- [x] 实现 2.2 的主体支持，全部走现有 Governor 和 Gate。输入读取的授权前置不新增目录白名单。
- [x] 接入 Request，并修改所有旧 Decider 夹具调用点；不用空假工作区、假 Run 或 string 重载兜底。
- [x] 组合 `read_file`、`inspect_artifact` 和现有 `ls` 项目发现能力。检查 `ls` 返回的目标路径与工具实际解析一致，不把目录授权误当成任意兄弟文件授权。
- [x] 本批不挂入递归 grep/glob 或任意 Shell；它们的结果路径披露与隔离性质需各自验证，不能凭 `ReadOnly()` 布尔值直接开放。普通项目根读取和显式文件不能因工具缺口被缩成 README-only。
- [x] 在真实临时工作区里运行文本、DOCX、图片通道和 PDF 能力缺口说明；文本层 PDF 条件测试在本机提取能力不可用时明确跳过，未伪报成功。

### Task 4: 父会话澄清与入场衔接

**Files:** 修改 `internal/aip/interaction/interaction.go`、`provider.go`、`provider_test.go`，`internal/aip/host/host.go` 与 Host/E2E 测试。

- [x] 先写表 4 中的纠正、错误确认标识、首次附件理解、并发与无 Run 测试。
- [x] 实现 2.4；Host 处理 Explore/Clarify，返回真实结果与当前问题；真实探索执行文件/文档工具。
- [x] 将原先“每轮都一次模型调用”的断言修订为“无工具聊天一次，读取后的续轮按实际调用计数”。
- [x] 使用一次父会话快照、有效结果提交规则；不保存失败/取消轮的半截回答为已确认需求。局部只读 tool result 不进入持久 Run Evidence Ledger。
- [x] 从最新有效理解进入现有 `handleRun`，复用 Work/State/Outcome；入场前重新检查输入身份，过期确认不能冻结。

### Task 5: 复验、审计与阶段报告

**Files:** 新建 `docs/aip/AIP_LOCAL_INTERACTION_STAGE_RESULT.zh-CN.md`；更新 `docs/aip/AIP_PRODUCT_ENTRY_CUTOVER_AUDIT.zh-CN.md` 和迁移台账中本阶段的准确状态。

- [x] 执行第 5 节命令并记录退出码；全仓历史环境失败单独归因，没有修改无关模块使报表变绿。
- [x] 将 Task 1 的失败测试及表 4 的行为证据对应到具体修正路径；结果见阶段报告。
- [x] 记录生产代码增删、旧调用删除、持久状态 Owner 数、调用变化、仍未迁移入口。诊断能力未重做，第三次写入前诊断回归保持。
- [x] 本地闭环通过；真实模型、联网、安装/桌面能力仍分别标记为“未验证/未迁移”。

## 4. 行为验收矩阵

所有新增测试名称使用 `TestInteraction` 前缀，复用脚本 Provider，但必须执行真实文件/解析/Authority 代码，不能由 mock 直接返回假解析正文。

| 场景 | 必须观察到的结果 |
| --- | --- |
| 普通知识问答，无工作区 | 1 次 Provider 请求；0 工具、0 Run/Attempt/Candidate/验证调用 |
| README 和任意命名项目文本 | 获准文件真实内容进入后续请求；源目录散列不变；无固定文件名 gate |
| 项目外 DOCX 与文本 PDF | 显式路径及读/披露授权即可解析；不请求写任务，不授权整个父目录 |
| 仅 READ_LOCAL、没有披露 | 原文及解析正文不会进入任何 Provider.Request；返回具体缺少的能力 |
| 扫描 PDF / 损坏文件 | 报能力/格式事实；不声称看完，不假称需要 Python，不自动联网 OCR |
| 只有模糊想法 | 无完整规格也能提出一个必要问题；不生成持久 Contract，不硬分用户群 |
| 先探索再回答 | 完整读取工具事实随同一父会话进入后续模型请求，无额外分类调用 |
| 用户纠正一次 | 原话保留，理解 ID 改变；旧确认 ID 不能冻结；最新确认才可进入 Run；模型在确认轮换草稿不能沿用确认 |
| 资料确认后发生变化 | 不按过期摘要入场，不静默重新绑定内容；返回重新检查的原因 |
| 清晰、低风险且授权充分 | 没有待确认理解时可直接进入既有 Run 路径，无额外确认仪式 |
| 同一批 read + submit | 终结混批为协议错误，整批工具不执行，不留下部分冻结状态 |
| 工具要求扩大权限 | Grant 不变化，记录能力缺口；Provider 不能自行批准 |
| 两个独立父会话 | 用 barrier 而非 sleep 证明两个请求同时进入 Provider；上下文、文件、权限不串 |
| 同会话取消/后续轮 | 取消等待可退出，失败轮不提交；后一轮不会继承错误确认或旧执行权 |
| 当前执行回归 | 同 Run 恢复、独立 Attempt、第三次写前诊断、候选隔离和验证/交付分离均保持 |

确定性测试证明机制；不证明模型总能理解人。实际 Provider 接入后，以想法梳理、附件任务、一次纠正、已有小项目任务各 3 次做真实评测，记录理解质量、提前行动、问题数、调用和费用。沿用用户已授权预算并先核实已用费用；无法核实时不新增付费请求，也不把 mock 结果充作真实实验。

## 5. 验证命令与判断

以下命令在仓库根的同一 PowerShell 会话执行；每个命令单独检查退出码：

```powershell
$go = 'C:\Users\huani\.cache\aip-dev\go1.26.5\bin\go.exe'
& $go test ./internal/agent -run '^TestProtocol' -count=1 -v
& $go test ./internal/aip/authority ./internal/aip/interaction ./internal/aip/host -count=1
& $go test ./internal/aip/e2e -run '^TestInteraction' -count=1 -v
& $go test ./internal/aip/... ./cmd/aip -count=3
& $go vet ./internal/agent ./internal/aip/... ./cmd/aip
& $go test ./internal/agent ./internal/tool/builtin -count=1
& $go test ./...
& $go vet ./...
git diff --check
git diff --numstat
git status --short
```

能力允许时另跑 `go test -race ./internal/aip/... ./cmd/aip`；Windows 缺少 race 工具链则如实列缺口，并保留 barrier 并发测试，不能称 race 已通过。全仓历史环境失败需与修改前基线对照，逐项归因，不修改无关测试使报表变绿。没有命中的 `-run` 不算通过，必须检查确实运行了目标测试。

## 6. 与最终产品的衔接

本阶段之后仍按产品入口审计顺序推进：唯一权限档位编译 -> Provider/Plugin/配置能力组合 -> 通用 Harness -> AIP 会话事件、控制动作与持久化 -> 最小 CLI 真入口 -> ACP/Remote -> Desktop -> 安装与版本一致性。

开始每个后续切片前再次核对依赖，不并行维护两套生产权限/任务状态。最终必须证明：真实用户入口读取文档、纠正需求、启动任务、并发、阻塞恢复、候选交付都由 AIP 贯通；删除旧 Controller 产品入口后仍成立。当前专项测试和这份计划都不能替代该完成条件。
