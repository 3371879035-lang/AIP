# AIP v1.0.0-alpha.9 比赛候选发行记录

日期：2026-08-30  
运行时源码：`eec45b15e324ce8a79f8cacea4944337a6537452`  
分支：`aip-v1-native-integration`

## 定位

`AIP v1.0.0-alpha.9` 是面向当前比赛材料和后续现场准备的 Windows Alpha 候选。它纳入 Alpha.8 之后已经通过回归的结构修复、真实模型评测修复和发行身份修复，但不宣称为公众无监督可靠的最终版本。

本版没有加入 MoE、强化学习、小模型调度、自动 Skill、跨任务经验注入或反馈自优化。DeepSeek-Reasonix 等 MIT 开源项目继续作为内部工程基础，AIP 的独立任务准入、边界、状态、证据与交付责任保持不变。

## 本版变化

- 纳入授权项目闭包、长期交互偏好保存、评测器通用澄清和币种证据修复。
- 纳入单文件确定性文字替换的 requirement-grounded 机械验证；无法唯一推出目标时保持诚实停止。
- Windows Desktop 和 CLI 统一为 `v1.0.0-alpha.9`。
- 发行脚本将实际源码 revision 同时链接进 Desktop 与 CLI，避免构建 manifest 与程序内部身份不一致。
- 没有新增 Agent、图节点、任务状态、默认模型调用或平行生产流程。

## 回归证据

以下命令均在运行时源码 `eec45b15` 上重新执行并以 0 退出：

| 验证 | 结果 |
| --- | --- |
| `go test ./internal/aip/... ./internal/aipcli -count=1 -timeout 20m` | 通过。 |
| `go test ./... -p 2 -count=1 -timeout 20m` | 通过。 |
| `go vet ./...` | 通过。 |
| `cd desktop && go test ./... -p 1 -count=1 -timeout 30m` | 通过。 |
| `cd desktop/frontend && pnpm test:all` | 通过。 |
| `cd desktop/frontend && pnpm build` | 通过；bundle budget 全部通过。 |
| `cd D:\AI编程项目\reasonix-lab && node scripts/check-all.mjs` | 通过：106 项 Node、PowerShell 契约、8 项 pytest 和 440 文件 UTF-8 扫描。 |
| `git diff --check` | 通过。 |

## 真实模型证据

最终结构修复批次使用 `deepseek-v4-flash`，累计费用 CNY 0.882099。原始试验保存在 `D:\AI编程项目\AIP-experiments\aip-v1-final-structural-fixes-20260830`，没有保存 API Key。

- A5 理解纠正：3/3 AIP 约束通过，模型均保持只读探索，零写入。
- U1 长期偏好：主批次 3/3，补跑 2/2。
- U2 隐含提示：同一 revision 合计 4/5；唯一失败由模型遗漏目标字面量触发，AIP 未猜测并诚实停止。
- U3 技术事实隔离：3/3，由 Harness 验证。
- G1 授权项目闭包通过；P3 外部前提正确停止，没有用代码修改掩盖环境问题。

详细归因见 `docs/AIP_V1_FINAL_STRUCTURAL_FIX_AUDIT_20260830.zh-CN.md`。

## Windows 发行

发行目录：

`D:\AI编程项目\AIP-builds\AIP-v1.0.0-alpha.9-20260830-competition`

| 产物 | SHA-256 |
| --- | --- |
| `AIP.exe` | `cb777e194ee8e78813483af334c02e4135ad3be59034116c99d1125d3993d90c` |
| `cli\aip.exe` | `8b90e53922bae1561bed8d2b2b203198293fef7c2a82f90a6aa6e417871963a8` |
| `AIP-v1.0.0-alpha.9-windows-amd64-portable.zip` | `7e74407b3a5480470cac52e883054c1ba827ad7d7c12fac32e83ac23f8958504` |

`build-manifest.json` 记录 clean tracked tree、源码 revision、工具链和载荷哈希；`portable-verification.json` 已复算便携包成员。Desktop Windows 元数据为 `ProductName=AIP`、`ProductVersion=1.0.0.9`。

日常安装已覆盖为该候选：

- `C:\Users\huani\AppData\Local\Programs\AIP\AIP.exe`
- `C:\Users\huani\AppData\Local\Microsoft\WindowsApps\aip.exe`
- `C:\Users\huani\AppData\Local\AIP\bin\aip.exe`
- `C:\Users\huani\Desktop\AIP.lnk`

安装后的 Desktop 与 CLI 哈希均和发行包一致。新的无配置 PowerShell 解析到 WindowsApps 入口，`aip version` 返回 `aip v1.0.0-alpha.9`，`aip help` 返回 0。安装后的 Desktop 在独立 `AIP_HOME/AIP_STATE_HOME` 中冷启动 12 秒后仍存活。

## 已知限制

- G2 报告扩展任务仍保留一次真实 `false-ready`：模型遗漏 CLI 接线，内部 Harness/Checker 未发现，外部 grader 拒绝。它同时包含模型实现遗漏和 AIP 验收能力缺口，当前没有不扩大信任面且通用的修复，因此未添加 CLI 专用补丁。
- P1、P2、P4 失败诊断路径尚未取得足够的付费真实模型覆盖，不能把单元测试覆盖写成真实稳定性证据。
- 自然语言交互偏好的通用投影仍不完整；现有历史短语解析只影响 L1 呈现，不改变 FrozenTask、权限、执行、Harness、Checker 或成功状态。
- 当前可以用于比赛报名材料、产品截图、架构说明和受控演示准备；在 G2 缺口关闭并完成关键路径重复付费验证前，不应宣传为“零 false-ready”或公众无监督可靠版本。

