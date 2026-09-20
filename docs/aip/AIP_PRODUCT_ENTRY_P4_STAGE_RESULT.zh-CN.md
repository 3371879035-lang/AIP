# AIP Product Entry P4 阶段结果

## 结论

P4 已将 ACP、Remote 和 NDJSON serve 接到与本地 CLI/Desktop 相同的 AIP
组合根。传输层只保存协议关联、SSH 连接和会话游标，不拥有 Run、Attempt、
Authority、Verification、Delivery 或完成语义。

本阶段没有导入旧 `internal/acp`、`internal/remote/workbench`、
`internal/remote/bootstrap`、`control.Controller` 或 `boot.Build`。Reasonix
来源的低层 SSH 实现继续提供主机解析、认证、host key 校验、跳板机和进程
通道，但远端执行的产品进程是 `aip acp`。

## 生产热路径

```text
ACP client
  -> internal/aip/transport/acp
  -> product.Session
  -> AIP TurnHost

Local ACP client
  -> aip remote HOST
  -> existing low-level SSH transport
  -> remote `aip acp`
  -> remote AIP TurnHost

NDJSON client
  -> aip serve
  -> same AIP composition root
```

`serve` 不再要求调用者自行提供三套必填路径；它与 `run`、`chat`、`acp`
共同使用 AIP_HOME 布局和同一模型配置读取方式。

## 所有权审计

| 能力 | 唯一生产 Owner | Transport 能做什么 | Transport 不能做什么 |
|---|---|---|---|
| Run / Attempt / Checkpoint | AIP Work | 传递 typed action | 创建平行状态或根据连接退出判定任务失败 |
| Authority / approval | AIP Authority | 转发审批请求与答案 | 自行扩大权限 |
| Verification / Delivery | AIP Outcome | 返回 Receipt、调用 ApplyDelivery | 从 Worker 文本推断完成或交付 |
| 用户语义 | AIP Interaction / Presentation | 投影公开事件与摘要 | 显示旧 Controller 状态作为产品结果 |
| SSH / host key / process | low-level remote + OS | 硬执行与事实错误 | 裁决 AIP Run 终态 |

未知 SSH host key 默认严格拒绝；只有显式 `--accept-new-host-key` 才会写入
`AIP_HOME/ssh/known_hosts`。这属于 SSH 身份校验，不是第二份 AIP 权限策略。

## 行为证据

- ACP 一个 `session/prompt` 只提交一个 AIP Turn。
- ACP 附件 resource 被转换为显式 AIP Input；Windows `file://C:/...` 与
  `file:///C:/...` 均归一化为本地文件路径，不经过隐藏 evidence 白名单。
- ACP 保留 request、reply 和 understanding confirmation 关联。
- continue、inspect、Delivery apply 调用现有 `product.Session` typed action。
- `session/load` 使用指定 conversation identity 重新组合 AIP Session；不恢复
  transport 自己的权限或任务状态。
- Remote 只透明传递 ACP frame；SSH 断开作为 transport error 返回，不伪造
  Run failed。
- `go list -deps ./cmd/aip` 未发现旧 ACP、Controller、boot、recovery、bot、
  remote workbench 或 bootstrap 生产依赖。

## 代码增量

相对 P3 提交，本阶段约增加 1362 行、删除 32 行；其中约 449 行是测试。
新增生产代码集中在两个边界：ACP wire/service 与 SSH tunnel/command。没有新增
Agent、Graph 节点、任务状态机、权限框架或语言专用规则。

默认模型调用次数未改变。ACP/Remote/serve 只改变入口传输，不增加规划、验证
或 Checker 调用。

## 已运行验证

- `go test ./internal/aip/transport/acp -count=1`
- `go test ./internal/aip/transport/remote -count=1`
- `go test ./cmd/aip -count=1`
- `go test ./internal/aip/e2e -count=1`
- `git diff --check`
- AIP 生产入口依赖扫描

上述项目均通过。完整全仓、Windows 候选、安装一致性和真实模型场景属于 P5，
不得用本报告代替。
