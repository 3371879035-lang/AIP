# AIP v1.0.0-alpha.10 所有权收束候选版

## 定位

Alpha.10 不是新功能版，而是 AIP / Reasonix 产品所有权的收束版：

- AIP 拥有用户语义、Run / Attempt / Checkpoint、Authority、风险裁决、验收、交付与用户展示。
- Reasonix 作为 Worker 保留模型、Context、Tool、Terminal、Plugin 和底层 Agent Loop，可报告事实和提议动作，不得自行扩权、终止 Run、宣布 AIP 完成或决定交付。
- Harness / Checker 只拥有独立验证结论；现有 Sandbox 只负责文件、进程和网络的硬约束。
- 产品权限只由 AIP Authority 表达；`READ_LOCAL`、`DISCLOSE_TO_MODEL` 和 `SEND_TO_NETWORK` 保持独立。
- Run、Delivery 和 Verification 是三个独立状态轴；Worker 的 `done` 不能覆盖验证事实。

详细约束、旧路径归属与反套壳场景分别记录在：

- `docs/AIP_REASONIX_OWNERSHIP_CONTRACT.zh-CN.md`
- `docs/AIP_REASONIX_OWNERSHIP_AUDIT_20260831.zh-CN.md`
- `docs/AIP_REASONIX_ANTI_SHELL_E2E_MATRIX_20260831.zh-CN.md`

## 回归证据

2026-09-01 在 Windows 上完成：

- 核心 Go 全仓：`go test ./... -count=1`
- Desktop Go 全仓：`go test ./... -count=1`（`reasonix/desktop` 416.069s）
- 核心与 Desktop：`go vet ./...`
- 前端全量：`pnpm test:all`
- 前端生产构建：`pnpm build`
- 差异格式：`git diff --check`
- PowerShell 解析、编码回归和凭据泄漏扫描
- 反套壳 E2E：外部输入授权、Worker 虚假完成、Worker 扩权请求、同 Run 恢复、重复失败诊断、用户纠正、简洁 Presentation、两个独立 Run 并行。

## 产物与安装

候选包：

`D:\AI编程项目\AIP-builds\AIP-v1.0.0-alpha.10-20260901-ownership-final`

- Desktop SHA-256: `cdcd4f3ae555e3a2bee172139229d686c01e192afee12e74497c3e28c4db4728`
- CLI SHA-256: `c60f43cf7a6ead2dde73b11acf41b0dfd462f036ec6d6d472540cdec3da47039`
- Portable ZIP SHA-256: `d3dccb451e6a4c450e7e16b349ac305114edc0c941618dfaeae17510196e0092`
- 便携包成员哈希复算：全部一致。
- Windows 元数据：`ProductName=AIP`，`ProductVersion=1.0.0.10`。

已安装并核对：

- `C:\Users\huani\AppData\Local\Programs\AIP\AIP.exe`
- `C:\Users\huani\AppData\Local\Microsoft\WindowsApps\aip.exe`
- `C:\Users\huani\Desktop\AIP.lnk`

安装后 Desktop / CLI 哈希与候选包一致；新 Windows PowerShell 中 `aip version` 返回 `aip v1.0.0-alpha.10`，`aip help` 返回 0。Desktop 使用隔离的 `AIP_HOME/AIP_STATE_HOME` 冷启动 15 秒后仍存活。

## 边界

- 此候选版由 revision `5590d917f9e503224fc54f285dc74d121fd2a148+dirty` 构建；它是已验证的本地候选，不是 clean-tree 正式发布。
- 自动化回归能证明所有权与状态契约，不能代替用户对不同模型、不同项目和长时间并发任务的实际体验。
- 本轮未替换 Sandbox，未新建权限框架，未重写 Reasonix Agent Loop。
