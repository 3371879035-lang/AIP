# AIP 独立结果状态轴阶段结果

日期：2026-09-04  
核心提交：`8c0e06211`  
分支：`aip-clean-core-design`

## 结论

`Run`、`Verification` 和 `Delivery` 现在不再因为 Host 的一个便捷分支
重新合并。执行已经形成密封 Candidate、但目标环境检查无法获得时，Run
可以正常结束，同时明确保留 `partially_verified` 或 `unverified`，并只
提供带限制的 Candidate。只有 Harness 给出必需条件的明确失败时，Run
才会暂停等待修正。

这不是降低完成标准。Worker 的“已完成”文字仍不能改变 Outcome；原有
对抗测试继续证明，只要必需检查明确失败，Run 就保持 blocked，且用户
视图不会引用 Worker 的成功声明。

## 所有权变化

替代的旧责任：

- `TurnHost` 中 `verification != verified => Run blocked` 的重复策略。

唯一新 Owner：

- `outcome.AcceptanceRecord` 记录并认证“是否存在必需检查失败”。

保留的 Owner：

- `work.Governor` 仍独占 Run 状态转换。
- Harness 仍只产生独立 Finding，不决定 Run 或 Delivery。
- `outcome.Governor` 仍独占 Acceptance 和 Delivery。
- Presentation 仍只投影事实，不改变状态。

## 行为证明

- 必需检查全部 unavailable：Run completed，Verification unverified，
  Delivery candidate，限制信息保留。
- 一项必需检查 pass、一项 unavailable：Run completed，Verification
  partially_verified，Delivery candidate。
- 必需检查 fail：Run blocked；Worker 即使声称 done/verified/completed
  也不能升级结果。
- 阻塞判定进入带认证标签的 Acceptance 记录，进程恢复后不丢失。
- completed + limited verification 的用户摘要不会声称“通过全部检查”。

## 代码增量

核心提交 `8c0e06211`：

- 生产代码：新增 25 行，删除 9 行，净增 16 行。
- 测试代码：新增 123 行，删除 4 行。
- 默认模型调用：`+0`。
- 新依赖：`0`。
- 新状态机或新状态枚举：`0`。

## 验证

通过：

```text
go test ./internal/aip/e2e -run TestUnavailableVerificationDoesNotBlockFinishedRun -count=1 -v
go test ./internal/aip/... -count=1
go test ./internal/aip/... -count=3
go vet ./internal/aip/...
go vet ./...
git diff --check
```

全仓 `go test ./... -count=1` 中，本次涉及的 AIP、Agent、Control、Boot
和 Serve 均通过。未全绿项与此前基线一致：CLI 自定义状态栏刷新、
OpenAI 流重放时序、OpenSSH include，以及当前 Windows 账户没有创建
符号链接权限导致的 installsource、remote/workbench/files 和 repair
测试失败。这些不写成本阶段通过，也没有用 AIP 代码掩盖。

## 未完成边界

- 没有迁移 Desktop、CLI 或 ACP 产品入口；安装版尚未使用 Clean Core。
- 没有新增生产通用 Harness。
- 没有迁移 Terminal。Windows 旧 shell 无硬隔离并依赖旧审批策略，
  当前按 Stop Condition 保持未接入，而不是添加命令或语言特判。
- 没有宣称 AIP 与旧产品的整体所有权迁移已经完成。
