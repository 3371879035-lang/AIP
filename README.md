# AIP

[简体中文](README.zh-CN.md)

AIP is a human-AI coding tool. The interaction layer helps clarify the intended
result; the working model chooses the implementation. Repeated implementation
failures trigger an independent diagnosis instead of another blind patch.

## Use AIP

Open the installed AIP desktop application. The gear button opens model settings;
existing provider configuration and credentials are reused. Select a project when
work needs one, add input files, and describe the result you want.

Ordinary conversation does not create a Run. Clear work can start directly;
confirmation is for an unclear goal or a real user decision, not every message.
Separate conversations can work concurrently. While a task runs, you can send
additional instructions or pause it. Paused tasks can continue or be cancelled.

Automatic delivery applies results to the project with recoverable backups.
Asking to review first keeps a candidate instead. Work status, verification and
delivery remain separate; a model's completion claim is not verification.

On desktop, **自定义** lets you choose whether to ask before changes, enable
local commands and apply results automatically for new tasks. Continue with
an empty composer to resume the same work directly. To recover originals,
choose **导出修改前的文件**. It restores names and folders into a new directory,
without overwriting later work. Expand **查看这次工作** to find earlier results.

Ordinary work does not make an additional independent-model inspection call and
is delivered as unverified. Choose **独立复核成果** to inspect the saved result in
the same Run without rerunning implementation or application. Independent diagnosis
after repeated implementation failures remains enabled.

**Across projects:** ask AIP to remember a cause and a way to check it in
other projects. A successful on-demand inspection can also suggest a lesson
for you to consider. The interaction model can select a relevant entry from
the memory index for a new task. The worker receives it as a hypothesis,
not a permanent preference, an instruction or evidence. You can ask AIP to
correct or forget it.

## Command Line

```powershell
aip
aip chat --workspace C:\work\project
aip run --workspace C:\work\project --input C:\docs\requirements.docx "Implement the requested result"
aip version
```

Interactive commands: `/stop`, `/continue`, `/cancel`, `/confirm`,
`/history`, `/apply`, `/verify`, `/exit`. Use `/verify` for on-demand inspection,
or start with `--verify` to request inspection before delivery. When an action needs approval, its exact ID
is shown for `/approve ID` or `/deny ID`. Additional text during execution
is sent to the current work, not a second agent loop.

`aip serve` provides the typed NDJSON interface; `aip acp` and `aip remote`
use the same AIP product session. Run a command with `--help` for its flags.

## Build and Install on Windows

Use the Go toolchain required by [go.mod](go.mod), Node.js, and PowerShell 7.
From this checkout:

```powershell
$env:CGO_ENABLED = "0"
npm ci --prefix desktop/electron
./scripts/build-aip-windows.ps1 -Version v1-local -OutputRoot ./artifacts/AIP-v1-local
./scripts/install-aip-windows.ps1 -CandidateRoot ./artifacts/AIP-v1-local
```

The package includes the Electron runtime; the installed app needs no source
checkout or development server. A matching existing runtime can be passed with
`-ElectronRoot`. The installer updates desktop and CLI entries and retains the
previous executables for rollback without resetting user data.

CLI-only build: `go build -o bin/aip.exe ./cmd/aip`.

## Runtime and Sources

AIP owns interaction, task continuity, permissions, evidence, verification policy
and delivery. Model transport, context, tools, terminal and plugin implementations
are reused primarily from [DeepSeek-Reasonix](https://github.com/esengine/DeepSeek-Reasonix);
the desktop lifecycle also reuses DeepSeek Harness.

Compatibility configuration paths still use the `reasonix` name. This does not
select the legacy Reasonix product entry. Source attribution is retained in
[LICENSE](LICENSE) and [Open Source Notices](OPEN_SOURCE_NOTICES.md).

This delivery is **AIP V1 for trusted local use**, for your own trusted projects
and files. Existing approvals, task continuity, recoverable backups and honest
verification labels remain in place without new language or command restrictions.

It does not promise isolation from malicious scripts or untrusted repositories.
Windows shell execution uses the current user's identity unless the existing
dedicated-worker configuration is explicitly provisioned; setup does not silently
create an account or change system permissions. Literal record signing keys of
the current store are filtered from tool output and conversation text. This
does not prevent a local process from reading files or transforming their
contents. The network-tools toggle is not a firewall for local commands.

Developer checks: `go test ./cmd/aip`; from `desktop/`,
`go test ./cmd/aip-desktop`. Paid model tests are opt-in.
