# AIP 配置与模型连接迁入阶段结果

日期：2026-09-07。起始提交：`fb3ad882c`。
本阶段只关闭 Clean Core 的配置到模型连接组合，不是完整产品切换。

## 实际迁移

- 原 `boot.NewProvider / NewProviderWithProxy` 生产实现已经删除。
- 配置到协议连接的唯一映射迁入 `internal/aip/model/provider.go`；
  boot、CLI、ACP 工厂、Desktop 子智能体和远程模型流等原调用方使用同一实现。
- `cmd/aip.Compose` 现在既可接收明确的配置来源，也可接收显式低层
  Provider 端口；两者混用会被拒绝，不产生第二条 Host 或 Controller。
- AIP 读取明确指定文件的一次快照，复用现有 TOML 格式、解析器、编码
  工具及配置类型，不运行旧产品默认值、配置迁移或模型重定向流程。
- 新组合仅从进程环境解析所选模型的 `api_key_env`，不隐式读取旧产品
  的凭据目录。尚未迁移的旧调用方保持原凭据语义，不在本阶段改动其安装。
- 现有协议参数映射保留：思考深度、默认深度、headers、extra_body、
  代理、视觉声明、最大输出和 Responses stateful 三态等。

这不是把完整旧运行时藏进 Adapter。新 `cmd/aip` 的依赖图不含
`internal/boot`、`internal/control`、`internal/recovery`。
它仍通过低层 Agent 依赖部分旧来源模块，包括 permission；因此不能据此
宣称全仓旧产品策略或全部产品入口已经退出。

## 发现与证据

本阶段有三个真实的失败到通过过程：

1. 初始配置组合测试无法编译，因为 AIP 尚无配置模型组合入口。
2. 加入 HTTP 认证头断言后失败：旧构造入口没有使用明确的进程环境
   Key。处理的是凭据来源边界，未通过改变旧 home 或偷偷查找其他 Key 修补。
3. 加入空配置测试后失败：严格 edit-loader 仍补入旧默认模型，存在
   对应环境 Key 时会接受空配置。最终改为解析原始快照，不执行该产品加载器。

新增本地 HTTP 服务返回真实 SSE 协议，调用链为配置、协议 Provider、
AIP Interaction、TurnHost、Receipt。证据证明：

- 构造阶段零模型请求；一次普通聊天只发送一次请求，不创建 Run。
- 请求使用明确环境凭据，并携带 AIP 的交互工具；旧 Agent prompt 不进入请求。
- 配置文件内容不变；无效配置或混合注入在状态目录写入前拒绝。
- 两个角色可选择不同模型与 effort，并创建独立连接。
- 空配置、未知模型、缺少必需凭据、未知协议、缺失模型字段不会换模型重试。
- 旧 Desktop provider_access 不改写明确选择；代理配置仍正确传给连接。
- 旧凭据文件不会成为 AIP 的隐式认证来源；TOML 格式错误不回显原始内容。

HTTP 服务是本地测试服务，不是在线模型。本阶段没有付费模型调用，
不能据此声称已验证真实供应商服务可用性或模型完成任务的质量。

## 验证结果

通过：

```text
go test ./internal/aip/model ./cmd/aip -count=3
go test ./internal/aip/... ./cmd/aip -count=3
go test ./internal/boot -count=1
go test ./internal/boot -run 'TestNewProvider|TestLocalProviderResolver' -count=3
go vet ./...
desktop: go test . -run '^$'
git diff --check
```

不通过且未在本阶段修复：

- `go test ./internal/cli -count=1 -timeout=3m`：
  `TestModelSwitchRefreshesCustomStatusline` 在 `statusline_test.go:97` 失败。
- Desktop 子模块 `go vet ./...`：
  `remote_ssh_process_windows.go:98` 使用 Go 1.26 的 `os.WithHandle`，
  而模块 `go` 指令声明 1.25。Go 1.26.5 编译成功不等于版本声明检查通过。

已在临时干净工作树的起始提交 `fb3ad882c` 上分别重跑同名 CLI 测试和
Desktop vet，复现完全相同错误。临时工作树检查无修改后已移除。
这些是仍需跟踪的基线缺陷，不能把本阶段说成全仓全绿。

未运行全仓所有包的 `go test ./...`、前端交互、安装回归或截图验收。
AIP 全套包含依赖外部环境的条件跳过项；通过不代表这些条件已满足。

## 增量与剩余事项

生产代码相对起始提交新增 162 行、删除 51 行，净增 111 行；测试与文档
不计入。新增配置组合取代调用方预先创建模型连接的责任；原 boot
构造实现退出，协议实现未重写。默认模型调用没有增加，新增模型调用为零。
Run、Authority、Evidence、Acceptance、Delivery 的权威数量未改变。

仍未完成：

1. Plugin/Tool 的实际配置发现与 AIP 组合。
2. 通用生产 Harness，当前仍由调用方显式注入。
3. 父会话跨进程持久化、产品事件流与统一控制动作。
4. 最小 CLI 黑盒入口，然后 ACP、Remote Workbench、Desktop 全路径切换。

`cmd/aip/main.go` 仍只有 help/version；这次可执行的是组合级测试，
不是可供日常使用的新安装版。没有版本号变更、安装替换或 GitHub 推送。
下一步继续拆出 Plugin/Tool 组合能力，不通过包装完整 boot.Build 完成启动。
