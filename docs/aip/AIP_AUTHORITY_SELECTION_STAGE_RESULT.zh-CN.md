# AIP 统一 Authority 选择编译阶段结果

日期：2026-09-07

分支：`aip-clean-core-design`

起始基线：`8588d1a52`

后续更新：以下是 2026-09-07 的历史阶段记录。2026-09-08 已按用户确认的
开放执行方向复用现有 `permission.Policy`，取消标准模式的普通读取白名单、
完全访问的额外根必填项，以及本机进程与联网选择的耦合。当前行为以
`AIP_PERMISSION_REUSE_STAGE_RESULT.zh-CN.md` 为准；旧的已保存 Grant 不自动升级。

## 本轮边界

完成的是 Clean Core 本地权限入口闭环，不是安装版融合完成。
用户选择通过 `CompileSelection` 形成已有 Scope，再由同一 Governor 绑定
为 Turn 或 Run Grant。没有新增权限状态、Gate、Sandbox 或语言规则。

本轮移除的是 Host 让调用方直接解释 Scope 的旧生产签名，而不是在旧
Controller 外增加另一层。Desktop、CLI、ACP 尚未接入本地 Host；这些
未迁移入口的旧策略仍存在，不能宣称全产品只有一条生产路径。

## 产品选择与执行事实

| 选择 | 本地编译结果 |
| --- | --- |
| 保护 | 读取并向选定模型披露选定工作区和显式附件；不授予写入或进程执行 |
| 自动 | 增加隔离候选写入和现有沙箱内的进程执行能力 |
| 完全访问 | 增加用户选择所包含的明确外部根的读写、凭据与外部副作用能力 |
| 自定义 | 使用显式 Scope，不隐含增加披露、附件或其他权限 |

网络是独立选择。完全访问的目标根必须由入口根据用户的真实选择提供；
编译器不猜测盘符、用户目录或进程启动目录。零选择不授予任何能力。
附件只授权精确文件，不扩大到其所在目录。

Scope 现可表达额外 WriteRoots；绑定 Run 时保留它们，并且只在有写能力时
加入隔离候选。现有 Grant JSON 已有 write_roots，本轮未改变持久格式。
明确外部写入不属于候选快照，不能承诺通过恢复候选回滚这些外部副作用。
未来产品风险和交付视图必须准确显示这一点。

Windows 现有 Bash 执行没有硬沙箱，本轮没有改变这个事实。自动模式不
偷偷退回无隔离进程；完全访问只有明确允许联网时才编译出无隔离进程能力。
自定义直接表达既有能力；明确授予 UNCONFINED_HOST_PROCESS 就不能保证
该进程遵守文件根或离线限制。已存在的进程事实会报告 host/uncontrolled。
本轮 E2E 的档位矩阵证明文件工具行为，不证明任意 Shell/Plugin 的数据
披露隔离，也不证明现有 Sandbox 有未提供的能力。

## 失败证据与修复

先加入 Authority 测试，初次运行因 Profile/Selection/CompileSelection 和
Scope.WriteRoots 尚不存在而编译失败。

编译与授权单元测试通过后，新增真实 Host/Engine/文件工具 E2E 又复现：

```text
TestPermissionSelectionControlsActualFileWrites/protected: FAIL
TestPermissionProtectedReadOnlyPersistentRun: FAIL
RunStatus: blocked; Delivery: none
```

根因不是模型、文档格式或语言：`execution.ValidateRequest` 仍用可写路径
判断所有工作区是否可执行，导致合法只读 Run 在 Provider 前被拒绝。
修复该入口的通用前提，允许具备读取和模型披露权限的工作区进入执行；
每个实际写入继续由已有 Authority Gate 检查，没有添加只读任务特例名单。
相同 E2E 随后通过。

## 行为证据

- 四档选择驱动同一真实 Host、Engine 和 write_file，比较磁盘结果、
  持久 Grant 与拒绝证据；保护拒绝两次写入，自动只允许候选写入，
  完全访问与自定义允许已选外部根写入。未选择的原项目保持不变。
- 保护模式的跨步骤只读 Run 真正调用 read_file；无写权限也能保存工作
  结果。验证不可用时保持 unverified，不靠 Worker 的输出宣称验证通过。
- 项目外 Word 使用保护模式，经过真实 inspect_artifact 提取并返回模型，
  无 Shell、不创建 Run。
- 恢复请求夹带新权限时在执行前拒绝；正常继续保留同一 Run 和 Grant，
  Worker 再尝试外部写入仍被拒绝。
- 自定义 READ_LOCAL 不推导 DISCLOSE_TO_MODEL；无披露的输入仍在 Provider
  调用前被拒绝。编译结果集合与原输入分离，不随调用方修改而改变。
- 无效档位、矛盾字段和空授权根被拒绝，不把空字符串解释成当前目录。

## 验证

本轮退出码均为 0：

```text
go test ./internal/aip/authority -count=3
go test ./internal/aip/e2e -run 'TestPermission|TestInteractionExploreExtractsAuthorizedExternalDOCX' -count=1 -v
go test ./internal/aip/... ./cmd/aip/... -count=3
go test ./internal/agent ./internal/tool/builtin ./internal/sandbox -count=1
go vet ./...
git diff --check
```

本轮未重跑全仓 `go test ./...`，不宣称全仓测试全绿；上一阶段记录的旧产品
和 Windows 环境失败仍在原报告中，未通过改动无关模块掩盖。
文本 PDF 真实提取和付费模型用例带条件跳过；本阶段未做真实付费调用。
新的证据是脚本 Provider 加真实文件、解析器、授权、Host 和持久状态，
不是 Desktop 自动化或安装包验证。

## 增量与下一步

生产代码相对起始基线新增 145 行、删除 18 行，净增 127 行；测试和文档
不计入。新增 Selection 编译入口取代调用方预解释 Scope 的责任；
不增加默认模型调用，不新增 Agent、Sandbox、权限状态机或任务状态。

下一阶段是按能力从旧启动组合中拆出配置和 Provider 构造。还未完成通用
Harness、跨进程父会话、产品事件与动作、Desktop/CLI/ACP 入口切换。
本轮没有修改版本号、桌面快捷方式、安装包或 GitHub 远程内容。
