# Open Source Notices

AIP is developed from and with open-source agent software. Its primary source
base is DeepSeek-Reasonix, with selected capabilities reorganized under AIP's
product, task-governance, verification, and delivery architecture.

The upstream source and this distribution are provided under the MIT License.
See `LICENSE` for the full license text. Additional third-party components keep
their respective licenses and notices in the source tree and release materials.

DeepSeek-Reasonix is an important implementation source, but AIP is an
independently modified distribution and is not an official DeepSeek-Reasonix
release.

## Desktop shell

The AIP desktop window lifecycle and renderer isolation settings are adapted
from DeepSeek Harness `apps/desktop/src/main.ts`, revision
`b2e3b2a0125854567a4a5fcba75782e42fe84901`, copyright (c) 2026 DeepSeek, MIT.
The full notice is in `desktop/electron/LICENSE.DeepSeek-Harness` and packaged
beside the desktop application. Electron and Chromium retain their bundled
licenses. The AIP backend, task authority, and execution sandbox are unchanged;
the desktop renderer sandbox is not a replacement for the execution sandbox.

## Bundled PDF text extraction

AIP's native text-layer PDF reader uses `github.com/giraffesyo/pdf` v0.6.0,
copyright (c) 2026 Michael McQuade (@giraffesyo), under the MIT License. The
license terms are the same MIT terms reproduced in this distribution's
`LICENSE` file.
