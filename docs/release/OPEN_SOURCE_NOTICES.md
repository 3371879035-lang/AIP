# 开源软件声明

## AIP 的代码基础

本 AIP 发行版包含基于 [DeepSeek-Reasonix](https://github.com/esengine/DeepSeek-Reasonix) 的修改。上游代码以 MIT 许可证提供；其适用许可证保留在本发行包的 [LICENSE](./LICENSE) 中。

AIP 是独立修改后的个人 Alpha 发行版，不是 DeepSeek-Reasonix 的官方发布、插件或关联产品。AIP 不主张拥有上游代码、名称、商标、发布基础设施或第三方依赖的所有权。

## 主要随附组件

| 组件 | 本发行包使用的版本 | 许可证 |
| --- | --- | --- |
| DeepSeek-Reasonix 源代码内核 | 修改后的代码基础 | MIT |
| Wails | v2.12.0 | MIT |
| React / React DOM | v19.2.7 | MIT |
| Vite | v8.0.16 | MIT |
| Xterm.js | v6.0.0 | MIT |
| Mermaid | v11.16.0 | MIT |
| Lucide React | v1.21.0 | ISC |

完整的 Go 与前端依赖声明可在对应源码树的 `go.mod`、`desktop/go.mod` 和 `desktop/frontend/package.json` 中查阅。
