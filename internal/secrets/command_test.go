package secrets

import (
	"strings"
	"testing"
)

func TestRedactCommandMasksCredentialArgumentsWithoutHidingTargets(t *testing.T) {
	tests := []struct {
		command string
		secret  string
		target  string
	}{
		{"deploy --password opaque-password-value production-record-21", "opaque-password-value", "production-record-21"},
		{"service --access-token opaque-token-value --target production", "opaque-token-value", "production"},
		{"curl --user alice:opaque-password-value https://example.test", "opaque-password-value", "https://example.test"},
		{"docker login -u alice -p opaque-password-value registry.example.test", "opaque-password-value", "registry.example.test"},
		{"sudo curl -u alice:opaque-password-value https://example.test", "opaque-password-value", "https://example.test"},
		{"sudo docker login -u alice -p opaque-password-value registry.example.test", "opaque-password-value", "registry.example.test"},
		{"docker login -u alice -popaque-password-value registry.example.test", "opaque-password-value", "registry.example.test"},
		{"/usr/bin/curl -u alice:opaque-password-value https://example.test", "opaque-password-value", "https://example.test"},
		{"docker --context production login -p opaque-password-value registry.example.test", "opaque-password-value", "registry.example.test"},
		{"CLIENT_SECRET=opaque-client-value deploy --target production", "opaque-client-value", "production"},
		{"& deploy -Password opaque-password-value -Target production", "opaque-password-value", "production"},
		{"deploy -password opaque-password-value -target production", "opaque-password-value", "production"},
		{"first --password one && second --refreshToken two destination", "one", "destination"},
	}
	for _, test := range tests {
		t.Run(test.command, func(t *testing.T) {
			got := RedactCommand(test.command)
			if strings.Contains(got, test.secret) {
				t.Fatalf("command credential leaked in %q", got)
			}
			if !strings.Contains(got, test.target) {
				t.Fatalf("command target disappeared from %q", got)
			}
		})
	}
}

func TestReviewCommandDoesNotInferExecutablesFromOrdinaryArguments(t *testing.T) {
	command := "deploy --note curl -u production-account"
	preview, ok := ReviewCommand(command)
	if ok || preview != "" {
		t.Fatalf("ambiguous credential-like short option should be refused, got ok=%v preview=%q", ok, preview)
	}
}

func TestReviewCommandRefusesUnknownNumericShortOption(t *testing.T) {
	for _, command := range []string{"deploy -p 8080 production", "sshpass -p 1234 ssh alice@example.test"} {
		preview, ok := ReviewCommand(command)
		if ok || preview != "" {
			t.Fatalf("ambiguous numeric short option should be refused, got ok=%v preview=%q", ok, preview)
		}
	}
}

func TestReviewCommandRecursivelyReviewsNestedInterpreters(t *testing.T) {
	tests := []string{
		"bash -c 'curl -u alice:opaque-password-value https://example.test'",
		"sh -c 'curl -u alice:opaque-password-value https://example.test'",
		"pwsh -Command 'curl -u alice:opaque-password-value https://example.test'",
		"powershell.exe -Command 'curl -u alice:opaque-password-value https://example.test'",
		"cmd.exe /c 'curl -u alice:opaque-password-value https://example.test'",
		"cmd.exe /k 'curl -u alice:opaque-password-value https://example.test'",
	}
	for _, command := range tests {
		preview, ok := ReviewCommand(command)
		if !ok || strings.Contains(preview, "opaque-password-value") || !strings.Contains(preview, "example.test") {
			t.Fatalf("nested command was not reviewed safely: ok=%v preview=%q", ok, preview)
		}
	}
}

func TestReviewCommandDecodesPowerShellEncodedCommand(t *testing.T) {
	payload := "UgBlAG0AbwB2AGUALQBJAHQAZQBtACAALQBMAGkAdABlAHIAYQBsAFAAYQB0AGgAIABDADoAXABVAHMAZQByAHMAXABQAHUAYgBsAGkAYwBcAGEAcABwAHIAbwB2AGEAbAAtAHQAYQByAGcAZQB0AC4AdAB4AHQAIAAtAEYAbwByAGMAZQA="
	for _, option := range []string{"-en", "-enc", "-EncodedCommand"} {
		preview, ok := ReviewCommand("powershell.exe -NoProfile " + option + " " + payload)
		if !ok || !strings.Contains(preview, "Remove-Item") || !strings.Contains(preview, "approval-target.txt") || strings.Contains(preview, "UgBlAG0A") {
			t.Fatalf("encoded PowerShell command %s was not rendered intelligibly: ok=%v preview=%q", option, ok, preview)
		}
	}
}

func TestReviewCommandRefusesInvalidPowerShellEncodedCommand(t *testing.T) {
	preview, ok := ReviewCommand("powershell.exe -EncodedCommand not-base64")
	if ok || preview != "" {
		t.Fatalf("invalid encoded command should be refused, got ok=%v preview=%q", ok, preview)
	}
}

func TestRedactCommandDoesNotTreatOrdinaryOpaqueIDsAsCredentials(t *testing.T) {
	command := "deploy --tokenizer unigram production-record-21"
	if got := RedactCommand(command); !strings.Contains(got, "production-record-21") || !strings.Contains(got, "unigram") {
		t.Fatalf("ordinary command arguments were hidden: %q", got)
	}
}
