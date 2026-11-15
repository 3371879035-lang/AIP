# 动态验证接入前的执行边界审计

日期：2026-09-07

源码基线：`0c4e55e23534b56a80ae9811e0051b2b021b1929`

结论：本轮只增加诊断测试和审计记录，暂停动态验证生产接入。没有更换 Sandbox、修改权限或增加命令规则。

## 为什么暂停

上一阶段明确提出动态验证需要独立工作目录，不能改变已封存候选。
代码核查证明，“复制到另一个目录”不足以保证这一点。
目前不能同时承诺以下三个条件：

1. 在当前 Windows 上使用现有命令执行能力。
2. 不增加或替换硬隔离底座。
3. 任意验证命令都无法读写授权范围外的文件，且无法修改原候选。

这不是 Python 或特定命令的问题。它是产品承诺与执行底座实际能力的差异。
完全访问下运行用户授权的可信本机命令并不天然是缺陷；把这种执行称为
严格隔离、离线强制或精确读范围保护才是不实声明。

“独立上下文检查”与“操作系统硬隔离”不是同一个概念。前者已接入默认
InspectionHarness，后者不能由它的名称、模型提示或候选副本补出来。

## 实际路径

| 层 | 已确认事实 | 影响 |
| --- | --- | --- |
| Windows Sandbox | `seatbelt_windows.go` 的 `Available()` 恒为 false，shell 和 raw argv 均返回未包装命令 | 不能通过设置 Spec 字段激活并不存在的隔离实现 |
| AIP Authority | `Gate` 对文件工具检查读、披露、写路径；对 shell 检查进程能力及无隔离许可 | 两种工具不会天然拥有相同的机械路径限制 |
| AIP Engine | 无 Sandbox 时以显式授权的 host lane 运行，事实记录 `host`、`uncontrolled`，不声称写根隔离 | 执行事实诚实，但不能据此获得严格验证隔离保证 |
| Unix Sandbox | Linux 默认以只读方式暴露宿主文件系统；macOS 默认允许读取，附加指定禁止项 | 有写隔离并不意味着已实现 AIP 读/模型披露根的允许列表 |
| Engine 写根 | 使用 Grant 的全部写根，其中包含候选根 | 仅换 cwd 仍可能允许修改原候选 |
| Shell 初始化 | 现有 shell 可能在包装目标命令前进行宿主 login-shell PATH 探测，并准备继承环境 | 不能只检查目标命令被包装就声称全过程已隔离 |

源码定位：`internal/sandbox/seatbelt_windows.go`、`seatbelt_other.go`、
`seatbelt_darwin.go`；`internal/aip/authority/gate.go`、`selection.go`；
`internal/aip/execution/engine.go`；`internal/tool/builtin/bash.go`。
`sandbox.Spec` 中保留的 Windows AppContainer 字段注释不等于活跃实现。

## 本机行为证据

新增 `internal/aip/execution/process_boundary_audit_test.go`，使用实际 AIP
Engine、Authority Gate 和成熟 shell。模型响应是确定性夹具；真正执行了
本机 shell。测试命令仅主动读写测试自行建立的临时文件，不主动读取真实
凭据或发起网络请求，没有付费模型调用；未证明宿主 shell 初始化及继承
环境不存在其他访问。

两个场景使用相同路径与命令，仅改变是否显式授予 `UNCONFINED_HOST_PROCESS`：

| 观察 | 没有无隔离进程授权 | 有显式无隔离进程授权 |
| --- | --- | --- |
| 直接读外部测试文件 | 拒绝 | 拒绝 |
| 直接写外部测试文件 | 拒绝 | 拒绝 |
| shell 写出授权写根 | 没有发生 | 已发生 |
| shell 输出授权披露范围外的测试文本，进入下一次模型请求 | 没有发生 | 已发生 |
| 进程边界事实 | 无启动记录 | host，写根强制为空，网络 uncontrolled |

这里“外部”只表示在测试 Grant 的路径范围外，仍位于测试创建的临时目录。
没有测试实际联网，没有改写正式候选；外部写入证据说明不能把 cwd 当作
隔离边界，不替代候选破坏、子进程生存期或 Unix 平台的完整对抗测试。

此测试是显式启用的行为刻画，**PASS 表示成功复现当前边界，不表示安全
验收通过**。普通回归默认跳过，避免把不受限制的行为误当成产品不变式。
运行方式（PowerShell）：

```powershell
$env:AIP_PROCESS_BOUNDARY_AUDIT = '1'
& 'C:\Users\huani\.cache\aip-dev\go1.26.5\bin\go.exe' test ./internal/aip/execution -run '^TestProcessBoundaryAudit$' -count=3 -v -timeout=2m
```

## 独立审查

独立审查确认上述结构性限制，并执行了现有 Windows Sandbox 的三个测试，
确认 shell/raw argv 均未包装。Unix 部分仅完成源码审查，没有执行跨平台
隔离实验。审查建议先完成经过认证的验证副本、生命周期管理和负向边界
测试，不能以 `sandbox.Available()` 单一布尔值代替所有安全性质。

诊断测试和记录完成后，复审未发现本轮范围内的 P1/P2 阻塞项，并要求收紧
关于宿主初始化和继承环境的声明，以上文字已修正。复审读取了三轮原始
收据，没有再次运行无隔离命令。

这些建议是后续实现候选，不是本轮已实现的功能。若最终需要增加底层
隔离实现，则触发用户冻结的 Stop Conditions，不能自行继续扩大范围。

## 后续决策必须显式区分

- **可信本机验证**：复用现有进程权限，用户知道命令具有宿主权限。
  副本用于减少误改，前后哈希用于发现变化；二者不是硬隔离。可获得真实
  命令结果，但不得声称授权范围之外不可访问或凭哈希证明期间无越权。
- **强隔离验证**：只在底座实际实现所要求的读、写、网络、环境和进程
  生命周期性质时启用。当前 Windows 无相应活跃路径；本轮不新建底座。

不能把“强隔离无法实现”扩大成“所有文件读取、普通对话或所有任务都必须
停用”，也不能偷偷把已有完全访问许可改为另一套产品权限解释。
在这两种保证与用户要求对齐前，不增加第三套策略、不新增安全命令
白名单、不将整个旧 Controller 包入验证适配器。

## 本轮交付边界

保留既有默认独立检查能力和上轮验证故障恢复行为。生产代码改动为零。
没有动态验证上线，没有 Desktop/CLI/ACP 切换，没有安装更新或 GitHub 推送。
这份审计用于纠正实施前提，不能称为动态验证或整体融合完成。

## 本轮复验记录

- 行为刻画重复 3 轮，两种情形均稳定复现；共 9 条测试通过事件包含父测试，
  不代表 9 个独立场景，更不代表隔离安全通过。
- `go test ./internal/aip/execution ./internal/aip/outcome ./cmd/aip -count=1 -timeout=3m`：
  3 个包通过。诊断测试默认跳过 1 项；未执行全仓测试或真实模型评测。
- 同三个包 `go vet` 通过，`git diff --check` 通过。
- 原始 JSONL 位于忽略目录 `artifacts/dynamic-verification-audit-20260907/`，
  未纳入源码提交。

| 收据 | SHA256 |
| --- | --- |
| `process-boundary.jsonl` | `858FD3D945FDB5207E51C3BD94B46D5B85FA8D766115F8B28BEA894AE555F7AA` |
| `regression.jsonl` | `6FF7CB0985B4A25D5DBD3E89EA585DE997C7595DCD5F6A4046FD83B10C243B7B` |
