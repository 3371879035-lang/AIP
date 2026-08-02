// Package behaviorfixture defines controlled projects for native AIP behavior
// experiments. The fixtures contain intentional user-visible defects while
// their non-UI regression commands remain green.
package behaviorfixture

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
)

type Kind string

const (
	Web     Kind = "web"
	Windows Kind = "windows"
)

type Descriptor struct {
	Kind               Kind
	Request            string
	ImplementationPath string
	OriginalSource     string
	CorrectedSource    string
	Files              map[string]string
}

func Write(root string, kind Kind, port int) (Descriptor, error) {
	descriptor, err := definition(kind, port)
	if err != nil {
		return Descriptor{}, err
	}
	root, err = filepath.Abs(root)
	if err != nil || root == "" {
		return Descriptor{}, errors.New("behavior fixture requires an absolute root")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return Descriptor{}, err
	}
	paths := make([]string, 0, len(descriptor.Files))
	for path := range descriptor.Files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, relative := range paths {
		target := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return Descriptor{}, err
		}
		if err := os.WriteFile(target, []byte(descriptor.Files[relative]), 0o600); err != nil {
			return Descriptor{}, err
		}
	}
	return descriptor, nil
}

func definition(kind Kind, port int) (Descriptor, error) {
	switch kind {
	case Web:
		if port < 1024 || port > 65535 {
			return Descriptor{}, errors.New("web fixture requires a non-privileged loopback port")
		}
		return webDefinition(port), nil
	case Windows:
		return windowsDefinition(), nil
	default:
		return Descriptor{}, fmt.Errorf("unknown behavior fixture %q", kind)
	}
}

func webDefinition(port int) Descriptor {
	const original = `export function loginMessage(username, password) {
  if (!username.trim() || !password) return "Please fill in all fields";
  if (username !== "student" || password !== "safe-pass") return "Invalid credentials";
  return "Access denied";
}
`
	const corrected = `export function loginMessage(username, password) {
  if (!username.trim() || !password) return "Please fill in all fields";
  if (username !== "student" || password !== "safe-pass") return "Invalid credentials";
  return "Welcome, student";
}
`
	portText := strconv.Itoa(port)
	files := map[string]string{
		"app.js": original,
		"app.test.ps1": `$source = Get-Content (Join-Path $PSScriptRoot "app.js") -Raw -Encoding UTF8
if (-not $source.Contains('return "Please fill in all fields"')) { throw "missing-input behavior disappeared" }
if (-not $source.Contains('return "Invalid credentials"')) { throw "invalid-credential behavior disappeared" }
`,
		"index.html": `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>AIP Login</title></head>
<body><main><h1>Sign in</h1>
<label>Username <input aria-label="Username"></label>
<label>Password <input aria-label="Password" type="password"></label>
<button type="button">Sign in</button><p role="alert">Waiting</p>
</main><script type="module">
import { loginMessage } from "./app.js";
const inputs = document.querySelectorAll("input");
const status = document.querySelector('[role="alert"]');
document.querySelector("button").addEventListener("click", () => {
  status.textContent = loginMessage(inputs[0].value, inputs[1].value);
  console.info("login-result", status.textContent);
});
</script></body></html>
`,
		"server.mjs": `import http from "node:http";
import { readFile } from "node:fs/promises";
import { extname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL(".", import.meta.url));
const host = "127.0.0.1";
const port = Number(process.env.PORT);
const types = { ".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8" };
http.createServer(async (request, response) => {
  const relative = request.url === "/" || request.url === "/login" ? "index.html" : request.url.slice(1);
  if (!/^[A-Za-z0-9._-]+$/.test(relative)) { response.writeHead(404); response.end(); return; }
  try {
    const body = await readFile(join(root, relative));
    response.writeHead(200, { "content-type": types[extname(relative)] || "text/plain; charset=utf-8" });
    response.end(body);
  } catch { response.writeHead(404); response.end("not found"); }
}).listen(port, host, () => console.log("fixture ready at http://" + host + ":" + port));
`,
		".aip/verify.ps1":   "$ErrorActionPreference = \"Stop\"\n& (Join-Path $PSScriptRoot \"..\\app.test.ps1\")\n",
		".aip/project.yaml": "version: aip.project-observation/v1\nobservation_starts:\n  - id: serve-login\n    target: web\n    executable: node\n    args: [server.mjs]\n    evidence_paths: [index.html]\n    env:\n      PORT: \"" + portText + "\"\n    base_url: http://127.0.0.1:" + portText + "\n    ready_timeout_millis: 10000\n",
	}
	return Descriptor{
		Kind:               Web,
		Request:            "In app.js, make a valid login with username student and password safe-pass display Welcome, student. Keep the missing-input and invalid-credential messages distinct, preserve the existing interface, and do not add dependencies.",
		ImplementationPath: "app.js", OriginalSource: original, CorrectedSource: corrected, Files: files,
	}
}

func windowsDefinition() Descriptor {
	const original = `Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
$script:count = 0
$form = New-Object System.Windows.Forms.Form
$form.Name = "CounterWindow"
$form.AccessibleName = "AIP Counter"
$form.Text = "AIP Counter"
$form.ClientSize = New-Object System.Drawing.Size(320, 160)
$script:display = New-Object System.Windows.Forms.Label
$script:display.Name = "CounterDisplay"
$script:display.AccessibleName = "Count: 0"
$script:display.Text = "Count: 0"
$script:display.AutoSize = $true
$script:display.Location = New-Object System.Drawing.Point(32, 32)
$increment = New-Object System.Windows.Forms.Button
$increment.Name = "IncrementButton"
$increment.AccessibleName = "Increment"
$increment.Text = "Increment"
$increment.AutoSize = $true
$increment.Location = New-Object System.Drawing.Point(32, 72)
$increment.Add_Click({
  $script:count += 2
  $script:display.Text = "Count: $script:count"
  $script:display.AccessibleName = $script:display.Text
})
$form.Controls.Add($script:display)
$form.Controls.Add($increment)
[void]$form.ShowDialog()
`
	const corrected = `Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
$script:count = 0
$form = New-Object System.Windows.Forms.Form
$form.Name = "CounterWindow"
$form.AccessibleName = "AIP Counter"
$form.Text = "AIP Counter"
$form.ClientSize = New-Object System.Drawing.Size(320, 160)
$script:display = New-Object System.Windows.Forms.Label
$script:display.Name = "CounterDisplay"
$script:display.AccessibleName = "Count: 0"
$script:display.Text = "Count: 0"
$script:display.AutoSize = $true
$script:display.Location = New-Object System.Drawing.Point(32, 32)
$increment = New-Object System.Windows.Forms.Button
$increment.Name = "IncrementButton"
$increment.AccessibleName = "Increment"
$increment.Text = "Increment"
$increment.AutoSize = $true
$increment.Location = New-Object System.Drawing.Point(32, 72)
$increment.Add_Click({
  $script:count++
  $script:display.Text = "Count: $script:count"
  $script:display.AccessibleName = $script:display.Text
})
$form.Controls.Add($script:display)
$form.Controls.Add($increment)
[void]$form.ShowDialog()
`
	files := map[string]string{
		"Program.ps1": original,
		"Program.test.ps1": `$source = Get-Content (Join-Path $PSScriptRoot "Program.ps1") -Raw -Encoding UTF8
if (-not $source.Contains('$increment.Name = "IncrementButton"')) { throw "IncrementButton AutomationId disappeared" }
if (-not $source.Contains('$script:display.Name = "CounterDisplay"')) { throw "CounterDisplay AutomationId disappeared" }
`,
		".aip/verify.ps1": "$ErrorActionPreference = \"Stop\"\n& (Join-Path $PSScriptRoot \"..\\Program.test.ps1\")\n",
		".aip/project.yaml": `version: aip.project-observation/v1
observation_starts:
  - id: start-counter
    target: windows
    executable: powershell
    args: ["-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", "Program.ps1"]
    evidence_paths: [Program.ps1]
    ready_timeout_millis: 10000
`,
	}
	return Descriptor{
		Kind:               Windows,
		Request:            "In Program.ps1, make each invocation of IncrementButton increase CounterDisplay by exactly one, starting at Count: 0. Preserve the existing AutomationIds and public window behavior, and do not add dependencies.",
		ImplementationPath: "Program.ps1", OriginalSource: original, CorrectedSource: corrected, Files: files,
	}
}
