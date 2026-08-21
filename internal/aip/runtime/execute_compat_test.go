package runtime

import (
	"context"
	"fmt"
	"path/filepath"

	"reasonix/internal/aip/contract"
)

// Execute is retained only for package-level legacy fixture coverage. The
// production runtime is GraphRunner scheduling individual Activities.
func Execute(ctx context.Context, request ExecutionRequest) (result ExecutionResult, err error) {
	defer func() {
		result.Receipt = BuildVerificationReceipt(request, result)
		if request.ArtifactsDir != "" {
			if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, "verification-receipt.json"), result.Receipt); writeErr != nil && err == nil {
				err = fmt.Errorf("persist verification receipt: %w", writeErr)
			}
		}
	}()
	precheck, err := PrecheckActivity(ctx, request)
	request, result = precheck.Request, precheck.Result
	if err != nil || result.State != contract.StateExecuting {
		return result, err
	}
	var feedback *FailureEvidence
	lastFingerprint := ""
	for {
		builder, buildErr := BuilderActivity(ctx, BuilderActivityInput{
			Request: request, Result: result, FrozenTestHashes: precheck.FrozenTestHashes,
			TargetLifecycle: precheck.TargetLifecycle, Feedback: feedback, LastFingerprint: lastFingerprint,
		})
		request, result = builder.Request, builder.Result
		updateBudgetEvidence(&result, request.Budget)
		if buildErr != nil || builder.HardStop {
			return result, buildErr
		}
		if builder.Outcome.NeedsRepair {
			feedback = builder.NextFeedback
			if feedback != nil {
				lastFingerprint = feedback.Fingerprint
			}
			continue
		}
		verification, verifyErr := VerifyActivity(ctx, VerifyActivityInput{
			Request: request, Result: result, Attempt: builder.Attempt, Diff: builder.Diff, Baseline: precheck.Baseline,
			AuthorityScope: precheck.AuthorityScope, AcceptanceFailureFingerprint: precheck.AcceptanceFailureFingerprint,
		})
		request, result = verification.Request, verification.Result
		if verifyErr != nil || verification.HardStop {
			return result, verifyErr
		}
		attemptResult := verification.Attempt
		technical := verification.MechanicalPass
		if technical {
			checked, checkErr := CheckerActivity(ctx, CheckerActivityInput{
				Request: request, Result: result, Attempt: attemptResult, Worker: builder.Worker, Diff: builder.Diff,
				AuthorityScope: precheck.AuthorityScope, Assertions: precheck.Assertions,
			})
			request, result, attemptResult = checked.Request, checked.Result, checked.Attempt
			if checkErr != nil || checked.HardStop {
				return result, checkErr
			}
			technical = checked.Passed
		}
		attemptResult.TechnicalPass = technical
		delivery, deliveryErr := DeliveryActivity(DeliveryActivityInput{
			Request: request, Result: result, Attempt: attemptResult, Diff: builder.Diff, DiffSHA256: builder.DiffSHA256,
			TechnicalPass: technical, MechanicalPass: verification.MechanicalPass,
			MechanicalFeedback: verification.MechanicalFeedback, LastFingerprint: lastFingerprint,
		})
		request, result = delivery.Request, delivery.Result
		if deliveryErr != nil || delivery.HardStop {
			return result, deliveryErr
		}
		if delivery.Verified {
			setNode(&result, "deliver", "passed", attemptResult.Attempt)
			result.State, result.StopReason = contract.StateReady, "verified"
			return result, nil
		}
		feedback, lastFingerprint = delivery.Feedback, delivery.NextFingerprint
	}
}
