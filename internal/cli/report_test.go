package cli

import (
	"bytes"
	"strings"
	"testing"

	"reasonix/internal/crashreport"
	"reasonix/internal/i18n"
)

func isolateCLIReports(t *testing.T) string {
	t.Helper()
	i18n.DetectLanguage("en")
	t.Cleanup(func() { i18n.DetectLanguage("en") })
	home := t.TempDir()
	t.Setenv("AIP_HOME", home)
	t.Setenv("AIP_STATE_HOME", home)
	t.Setenv("REASONIX_HOME", "")
	t.Setenv("REASONIX_SAFE_MODE", "")
	t.Chdir(t.TempDir())
	return home
}

func captureCLIReport(t *testing.T, home string) crashreport.Pending {
	t.Helper()
	if err := crashreport.CapturePanic(home, "v1.20.0", "private panic value", []byte("goroutine 1 [running]:\nreasonix.run()\n\t/Users/alice/reasonix/main.go:12")); err != nil {
		t.Fatal(err)
	}
	pending, err := crashreport.Load(home, "")
	if err != nil {
		t.Fatal(err)
	}
	return pending
}

func TestReportCommandPreviewDoesNotSendNonInteractive(t *testing.T) {
	home := isolateCLIReports(t)
	pending := captureCLIReport(t, home)
	var out, errOut bytes.Buffer
	if rc := reportCommandWithIO(nil, false, strings.NewReader("y\n"), &out, &errOut); rc != 0 {
		t.Fatalf("report rc=%d stderr=%q", rc, errOut.String())
	}
	if !strings.Contains(out.String(), pending.ID) || !strings.Contains(out.String(), "Preview only") || !strings.Contains(out.String(), "<path>/main.go:12") {
		t.Fatalf("preview output:\n%s", out.String())
	}
	if _, err := crashreport.Load(home, pending.ID); err != nil {
		t.Fatalf("preview removed report: %v", err)
	}
}

func TestReportCommandInteractiveKeepsReportLocal(t *testing.T) {
	home := isolateCLIReports(t)
	pending := captureCLIReport(t, home)

	var out, errOut bytes.Buffer
	if rc := reportCommandWithIO(nil, true, strings.NewReader("y\n"), &out, &errOut); rc != 0 {
		t.Fatalf("report rc=%d stderr=%q", rc, errOut.String())
	}
	if strings.Contains(out.String(), "[y/N]") || !strings.Contains(out.String(), "Preview only") {
		t.Fatalf("interactive local-only output=%q", out.String())
	}
	if _, err := crashreport.Load(home, pending.ID); err != nil {
		t.Fatalf("local preview removed report: %v", err)
	}
}

func TestReportCommandSendIsDisabledAndKeepsReport(t *testing.T) {
	home := isolateCLIReports(t)
	pending := captureCLIReport(t, home)

	var out, errOut bytes.Buffer
	if rc := reportCommandWithIO([]string{"send", pending.ID}, false, strings.NewReader(""), &out, &errOut); rc != 1 {
		t.Fatalf("send rc=%d", rc)
	}
	if !strings.Contains(errOut.String(), aipReportUploadDisabled) {
		t.Fatalf("stderr=%q", errOut.String())
	}
	if _, err := crashreport.Load(home, pending.ID); err != nil {
		t.Fatalf("failed send removed report: %v", err)
	}
}

func TestLegacySafeModeEnvDoesNotBlockReportDelete(t *testing.T) {
	home := isolateCLIReports(t)
	pending := captureCLIReport(t, home)
	t.Setenv("REASONIX_SAFE_MODE", "1")

	var out, errOut bytes.Buffer
	if rc := reportCommandWithIO([]string{"delete", pending.ID}, false, strings.NewReader(""), &out, &errOut); rc != 0 {
		t.Fatalf("legacy-env delete rc=%d stderr=%q", rc, errOut.String())
	}
}

func TestReportCommandListShowAndNoReports(t *testing.T) {
	home := isolateCLIReports(t)
	pending := captureCLIReport(t, home)
	var out, errOut bytes.Buffer
	if rc := reportCommandWithIO([]string{"list"}, false, strings.NewReader(""), &out, &errOut); rc != 0 || !strings.Contains(out.String(), pending.ID) {
		t.Fatalf("list rc=%d out=%q err=%q", rc, out.String(), errOut.String())
	}
	out.Reset()
	if rc := reportCommandWithIO([]string{"show", pending.ID}, false, strings.NewReader(""), &out, &errOut); rc != 0 || !strings.Contains(out.String(), `"source": "cli.go"`) {
		t.Fatalf("show rc=%d out=%q err=%q", rc, out.String(), errOut.String())
	}
	if err := crashreport.Remove(home, pending.ID); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if rc := reportCommandWithIO(nil, false, strings.NewReader(""), &out, &errOut); rc != 0 || !strings.Contains(out.String(), "No pending") {
		t.Fatalf("empty rc=%d out=%q err=%q", rc, out.String(), errOut.String())
	}
}
