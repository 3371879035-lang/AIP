package main

import (
	"bytes"
	"strings"
	"testing"

	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/presentation"
)

func TestReceiptSeparatesModelReportFromWorkStatus(t *testing.T) {
	var output bytes.Buffer
	printReceipt(&output, host.Receipt{View: &presentation.View{
		Summary: "Required checks did not pass.", Report: "Export writes output/result.json.",
	}})
	for _, want := range []string{"Required checks did not pass.", "Model report (not verification):", "Export writes output/result.json."} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("missing %q in %q", want, output.String())
		}
	}
}

func TestReceiptEndsWithEvidenceConclusionNotWorkerClaims(t *testing.T) {
	for _, strength := range []outcome.VerificationStrength{outcome.Verified, outcome.PartiallyVerified, outcome.Unverified} {
		t.Run(string(strength), func(t *testing.T) {
			const report = "ALL PASS. 全程未联网，任务达成。\nChanged config/app.json."
			const limit = "Network behavior: unavailable"
			var output bytes.Buffer
			printReceipt(&output, host.Receipt{Verification: strength, Delivery: outcome.DeliveryCandidate, View: &presentation.View{
				Summary: "AIP recorded conclusion.", RequiredNext: "Review the remaining evidence.",
				Report: report, Verification: strength, Limits: []string{limit}, Candidate: "isolated/result",
			}})
			text := output.String()
			if !strings.Contains(text, report) || !strings.Contains(text, "Model report (not verification):") {
				t.Fatalf("lost the original work explanation: %q", text)
			}
			conclusion := strings.Index(text, "AIP recorded conclusion.")
			if conclusion < strings.Index(text, report)+len(report) {
				t.Fatalf("worker claims replaced the final conclusion: %q", text)
			}
			for _, want := range []string{"Verification: " + string(strength), "Delivery: candidate", limit, "Review the remaining evidence.", "isolated/result"} {
				if !strings.Contains(text[conclusion:], want) {
					t.Fatalf("missing authoritative outcome %q: %q", want, text)
				}
			}
		})
	}
}
