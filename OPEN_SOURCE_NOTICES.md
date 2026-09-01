# Open Source Notices

## AIP source basis

This AIP distribution contains modifications to
[DeepSeek-Reasonix](https://github.com/esengine/DeepSeek-Reasonix), obtained
from its MIT-licensed source repository. AIP is an independent modified
distribution and is not endorsed by, affiliated with, or an official release
of the upstream project. The applicable upstream MIT license is retained in
[LICENSE](./LICENSE).

## Primary bundled components

The release build is assembled from the following principal components. Their
respective license texts remain available in the source tree, Go module cache,
or package distribution as required by their licenses.

| Component | Version in this source tree | License |
| --- | --- | --- |
| DeepSeek-Reasonix source kernel | modified source basis | MIT |
| Wails | v2.12.0 | MIT |
| React | v19.2.7 | MIT |
| React DOM | v19.2.7 | MIT |
| Vite | v8.0.16 | MIT |
| Xterm.js | v6.0.0 | MIT |
| Mermaid | v11.16.0 | MIT |
| Lucide React | v1.21.0 | ISC |
| giraffesyo/pdf | v0.6.0 | MIT; includes Adobe Glyph List data under Apache-2.0 |

The full Go module and frontend dependency graphs are declared in
[`go.mod`](./go.mod), [`desktop/go.mod`](./desktop/go.mod), and
[`desktop/frontend/package.json`](./desktop/frontend/package.json). AIP does
not claim ownership of upstream code, dependencies, names, trademarks, or
release infrastructure.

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
