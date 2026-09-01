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
| giraffesyo/pdf | v0.6.0 | MIT; includes Adobe Glyph List data under Apache-2.0 |

完整的 Go 与前端依赖声明可在对应源码树的 `go.mod`、`desktop/go.mod` 和 `desktop/frontend/package.json` 中查阅。

## giraffesyo/pdf

MIT License

Copyright (c) 2026 Michael McQuade (@giraffesyo)

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

The PDF reader embeds Adobe Glyph List data. Copyright 2002-2019 Adobe
(http://www.adobe.com/). Redistribution and use in source and binary forms,
with or without modification, are permitted provided that redistributions of
source code retain the copyright notice and conditions, and that neither the
Adobe name nor contributor names are used to endorse derived products without
specific prior written permission. The data is provided without warranty.
