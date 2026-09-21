# AIP 2026-09-20 修复与复验记录

## 范围与结论

源码基线：`130f3424dce402dadabd519ec77882559ef9a324`，分支 `aip-clean-core-design`。
本轮修改仍在工作区，未提交、未推送、未覆盖日常安装。

已修复确定性的协议误拒绝、桌面跨会话串位与首次停止失效。
真实模型仍存在一次未按结构化协议提交结果的失败，不能宣称全部 V1 功能或本轮所有真实场景已通过。

## 根因与修改

| 问题 | 根因 | 修改位置与行为 |
| --- | --- | --- |
| 边说明边调用工具被拒绝 | 配置 FinalTool 后，协议禁止任何工具调用同时带文字 | `internal/agent/protocol.go` 接受文字与工具并存；最终决定仍只取结构化调用，文字不授予权限或完成权 |
| 独立验证拒绝未知引用 | 模型被要求引用工具调用 ID，但 ID 只在传输关联字段中，没有明确进入可读结果 | 同一协议在工具结果正文标注真实调用 ID；事件中的原始输出不变，未知、失败或截断证据仍受校验 |
| A 阻止 B 提交，A 结果出现在 B | 前端只有一份 busy、receipt、pending、attachments 等状态，异步回调重新读取 activeId | `desktop/cmd/aip-desktop/frontend/dist/app.js` 按 session 缓存界面状态；异步操作捕获发起会话；旧全局状态退出生产路径 |
| 交付使用错误会话 ID | 展示的 receipt 与当前 activeId 来自不同会话 | 交付、继续、刷新均绑定发起会话；切换后保留各自 receipt，busy 时不重复发起交付 |
| 首次停止无作用 | 前端等待 RunID 才调用 Stop，后端没有当前 Interaction 的取消入口 | `desktop/cmd/aip-desktop/app.go` 按 session 保存当前调用的 cancel；空 RunID 取消该调用，不取消其他会话、不自行裁决 Run 终态 |
| 模型将自主实现选择列为用户问题 | 接口未明确 unresolved_decisions 只接受必须由用户决定的问题 | `internal/aip/interaction/provider.go` 补齐字段契约说明；不引入关键词、不自动删问题、不额外重试语义决定 |

没有修改 Sandbox、Authority 范围、Run/Attempt/Acceptance 所有权，没有建立第二运行状态机或语言专用规则。
工具结果增加引用标识会增加少量上下文字符，但没有新增模型调用。

## 先失败后修复

- 协议回归先复现 `model mixed visible text with tool calls`，后通过。
- 桌面前端最初新增 5 项测试全部失败，覆盖并行、停止、附件纠正、历史加载竞态、后台事件。
- 后端取消测试先失败：`stop did not cancel pending interaction`，后通过。
- 补充后台进度恢复、建立首个会话时草稿保留，以及初始化中停止/重复点击测试。
- 当前前端共 7 项通过。已接入 `desktop/frontend/package.json` 的 `test:aip-shell` 与 `pretest`，不是只存在于实验脚本中。
- 原先将“文字+最终工具”视为非法的旧测试改为验证：最终用户消息取结构化字段，不能被伴随文字中的完成声明覆盖。

## 实际 API 复测

通过 AIP 配置加载器核对：模型 `deepseek-v4-flash`，提供方 `deepseek-flash`，端点 `https://api.deepseek.com`，凭据可用。
配置中的 `kind=openai` 表示兼容接口协议，不表示选用了 OpenAI 模型。未输出密钥。

最终一轮：`artifacts/experiments/v1-fix/2026-09-20T14-28-12-903Z/`。

| 场景 | 次数 | 结果 |
| --- | --- | --- |
| 普通知识问答 | 2 | 2 次 chat 正常返回 |
| 项目外 Word 附件标记读取 | 2 | 1 次返回正确标记 BLUE-ORBIT-731；1 次协议失败，模型仅返回文字而未调用 aip_submit_turn |
| 项目外文本层 PDF 标记读取 | 2 | 2 次返回正确标记 SILVER-COMET-284 |
| 离线 CSV 汇总 | 2 | 2 次生成正确候选；completed / partially_verified / candidate |

合计 7/8 场景满足本轮检查，不是 8/8。两个 CSV 都不是完全验证。
独立验证缺少历史执行与输入初始哈希等证据时保留 unavailable，不能用本次实验额外检查反向修改 AIP 的验证状态。

随后使用同一实际 CLI 的 `serve/apply_delivery` 应用两个候选：

- 均变为 delivered，保持 partially_verified；RunID 和 DeliveryID 不变。
- 两份 summary.json 均为 done=2、in_progress=2、todo=1、total=5。
- 应用前源工作区不存在 output/summary.json；应用后内容与候选完全一致。
- 源文件与候选 tasks.csv 的 SHA-256 均为 `469d91e7864ee12f89c951a91a4664644f6d264b3269191ffe6261794e3efd79`，应用前后未变。
- 完整记录：同目录 `delivery-check.json`。

修复中的中间轮次也保留，没有删除失败样本：

- `2026-09-20T14-14-23-725Z`：CSV 一次准入失败，一次验证不可用。
- `diagnostic-1/trace.log`：验证模型自编 OBS-1 等引用，实际报 unknown observation。
- `diagnostic-2/trace.log`：提供可读真实调用 ID 后，验证返回无错误，候选部分验证。
- `diagnostic-3/trace.log`：捕获到模型将“由实现者选择 JSON 命名”放入 unresolved_decisions，作为接口说明修订的依据。
- `2026-09-20T14-23-38-227Z`：任务准入字段说明修订前的中间轮次。

这些是小样本诊断与回归，不是模型泛化性、各种语言环境、扫描 PDF 或完整复杂附件的普遍成功证明。没有把模型换成固定答案执行器来计算成功率。

## 自动化与界面检查

- `go test ./internal/agent ./internal/aip/... ./cmd/aip -count=1 -timeout=5m` 全部通过，见 `artifacts/experiments/v1-fix/go-tests.log`。
- 修改最终接口说明后再次运行 agent、interaction、outcome 测试。
- 新 Desktop 后端测试和 `go vet ./cmd/aip-desktop` 通过。
- `go vet ./internal/agent ./internal/aip/... ./cmd/aip` 通过。
- 真实 Edge 浏览器加载生产 app.js/app.css，模拟的仅是 Wails 后端桥；通过 A/B 同时提交、切换、停止与交付目标检查，无页面异常。
- 1280×800、1920×1080、2560×1440 截图及机器检查记录：`output/playwright/v1-fix/`。浏览器模拟桥不能代替真实 Desktop+远程模型联合并行验收。
- `-race` 未运行成功：当前 Go 环境没有启用 CGO，PATH 未找到 C 编译器。
- 本轮没有重跑已退出 AIP 生产入口的全部旧产品测试，不宣称全仓所有测试通过。

## 仍未关闭

1. 真实模型偶发只输出文字而未提交 AIP 结构化结果，本轮保留失败，不静默转成执行或完成，也不通过无限重试掩盖。
2. 任务理解中仍可能出现模型自行加入的非目标或限制；字段说明改善不构成已解决全部理解代差的证明。
3. 验证器不能完整观察历史动作，当前部分结果仍是 partially_verified。证据展示仍需后续评估，而不能简单放宽为 verified。
4. 日常安装仍为旧构建；本轮仅生成开发候选，不将其冒充已发布稳定版。
