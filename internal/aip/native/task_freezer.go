package native

import (
	"context"
	"errors"
	"fmt"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/control"
)

type taskFreezeInput struct {
	Request              control.AIPRunRequest
	Assurance            userAssurancePreference
	Interaction          InteractionPolicy
	Root                 string
	Route                scope.RouteDecision
	ExploreClarification *exploreClarification
	Inspection           aipruntime.ProjectInspection
	Budget               *adapter.BudgetMeter
	Store                *aipruntime.SessionStore
	Graph                graph.GraphInstance
	Journal              graph.RunJournal
	RecordReceipt        func(graph.NodeReceipt) error
	PersistState         func(graph.GraphInstance) error
}

type taskFreezeResult struct {
	Graph         graph.GraphInstance
	EvidencePaths []string
	Brief         contract.IdeaBrief
	Draft         contract.IntentDraft
}

const maxL1UnderstandingCorrectionRounds = 1

// l1UnderstandingCorrectionReceipt links the user's typed correction to the
// initial semantic proposal and the one bounded re-alignment attempt. It is
// evidence for the user-facing checkpoint, not a model-generated requirement.
type l1UnderstandingCorrectionReceipt struct {
	Version                 string `json:"version"`
	Round                   int    `json:"round"`
	InitialIntentID         string `json:"initial_intent_id"`
	InitialMeaningFrameHash string `json:"initial_meaning_frame_hash"`
	UserCorrection          string `json:"user_correction"`
	RevisedRequestHash      string `json:"revised_request_hash"`
	Status                  string `json:"status"`
	RevisedIntentID         string `json:"revised_intent_id,omitempty"`
}

// TaskFreezer owns the user-semantic portion of the application workflow. It
// may ask bounded value questions and run isolated L1/spec-check sessions, but
// it cannot derive write scope, acceptance commands, or execution readiness.
type TaskFreezer struct {
	Coordinator *Coordinator
}

func alignmentStopReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "alignment-model-call-timeout"
	}
	return "alignment-output-invalid"
}

func (s TaskFreezer) Freeze(ctx context.Context, input taskFreezeInput) (taskFreezeResult, error) {
	c := s.Coordinator
	if c == nil {
		return taskFreezeResult{}, errors.New("task freezer requires a coordinator")
	}
	requestGraph := input.Graph
	evidencePaths := alignmentEvidence(input.Inspection, input.Request.RawInput)
	semanticSource := input.Request.RawInput
	structuredL1 := requiresStructuredL1(input.Request.RawInput, input.Route, input.Assurance)
	prealignedAdmission := input.Request.AdmissionBrief != nil
	if prealignedAdmission {
		brief := contract.NormalizeBrief(*input.Request.AdmissionBrief)
		structuredL1 = structuredL1 || admissionRequiresStructuredL1(brief, input.Inspection, input.Assurance, input.Request.RawInput)
	}
	if input.ExploreClarification != nil && input.ExploreClarification.ConfirmsTaskIntent {
		// The one explicit L1 clarification already resolved the value choice
		// which made this exploration ambiguous. Do not spend a model call or
		// ask the same user to confirm it again through a second wrapper.
		structuredL1 = false
	}
	var brief contract.IdeaBrief
	var draft contract.IntentDraft
	var meaningFrame semantic.MeaningFrame
	understandingCorrectionRound := 0
	pendingUnderstandingCorrection := ""
	var activeUnderstandingCorrection l1UnderstandingCorrectionReceipt
	stopState := contract.StateNeedsHumanReview
	stopStage := "understand"
	stopReason := ""
	needsInput := false
	fail := func(node graph.NodeTemplate, state contract.State, stage, reason string, ask bool, cause error) (graph.NodeReceipt, error) {
		stopState, stopStage, stopReason, needsInput = state, stage, reason, ask
		if cause == nil {
			cause = errors.New(reason)
		}
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Failed, StopReason: reason}, cause
	}

	var graphErr error
	requestGraph, graphErr = executePreparationGraphNodePersisted(ctx, requestGraph, "understand", func(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		if prealignedAdmission {
			brief = contract.NormalizeBrief(*input.Request.AdmissionBrief)
			brief.Version = contract.Version
			brief.ID = "idea-" + shortID(semanticSource)
			brief.RawRequest = semanticSource
			meaningFrame = meaningFrameFromBrief(brief, input.Route, false)
			var technical []semantic.MeaningRequirement
			meaningFrame, technical = separateVerificationProcessRequirements(meaningFrame)
			if len(technical) > 0 {
				if _, writeErr := input.Store.WriteJSON("technical-verification-constraints.json", technical); writeErr != nil {
					return fail(node, contract.StateNeedsHumanReview, "understand", writeErr.Error(), false, writeErr)
				}
			}
			if _, writeErr := input.Store.WriteJSON("idea-brief.json", brief); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "understand", writeErr.Error(), false, writeErr)
			}
			if _, writeErr := input.Store.WriteJSON("meaning-frame.json", meaningFrame); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "understand", writeErr.Error(), false, writeErr)
			}
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed, StopReason: "parent-model-task-admission", Artifacts: []string{"idea-brief.json", "meaning-frame.json"}}, nil
		}
		if !structuredL1 {
			brief = directIdeaBrief(input.Request.RawInput, evidencePaths)
			if _, writeErr := input.Store.WriteJSON("idea-brief.json", brief); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "understand", writeErr.Error(), false, writeErr)
			}
			meaningFrame = directMeaningFrame(brief, input.Route, input.ExploreClarification)
			var technical []semantic.MeaningRequirement
			meaningFrame, technical = separateVerificationProcessRequirements(meaningFrame)
			if len(technical) > 0 {
				if _, writeErr := input.Store.WriteJSON("technical-verification-constraints.json", technical); writeErr != nil {
					return fail(node, contract.StateNeedsHumanReview, "understand", writeErr.Error(), false, writeErr)
				}
			}
			if _, writeErr := input.Store.WriteJSON("meaning-frame.json", meaningFrame); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "understand", writeErr.Error(), false, writeErr)
			}
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed, StopReason: "direct-user-intent", Artifacts: []string{"idea-brief.json", "meaning-frame.json"}}, nil
		}
		candidate, alignErr := adapter.AlignIdeaBrief(ctx, semanticSource, input.Root, evidencePaths, adapter.ReasonixOptions{
			Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(input.Store.Dir, "aligner"),
			Budget: input.Budget, Factory: c.Factory, Runtime: input.Request.Runtime, ModelCallTimeout: alignerModelCallTimeout,
		})
		if candidate.Transcript != "" {
			if _, writeErr := input.Store.Write("alignment-transcript.jsonl", []byte(candidate.Transcript)); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "aligning", writeErr.Error(), false, writeErr)
			}
		}
		if alignErr != nil {
			if _, writeErr := input.Store.WriteJSON("alignment-error.json", struct {
				Error     string `json:"error"`
				SessionID string `json:"session_id"`
			}{Error: alignErr.Error(), SessionID: candidate.SessionID}); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "aligning", writeErr.Error(), false, writeErr)
			}
			return fail(node, contract.StateNeedsHumanReview, "aligning", alignmentStopReason(alignErr), false, alignErr)
		}
		brief = candidate.Brief
		brief.ID = "idea-" + shortID(semanticSource)
		brief.RawRequest = semanticSource
		brief = contract.NormalizeBrief(brief)
		if _, writeErr := input.Store.WriteJSON("idea-brief.json", brief); writeErr != nil {
			return fail(node, contract.StateNeedsHumanReview, "aligning", writeErr.Error(), false, writeErr)
		}
		meaningFrame = meaningFrameFromBrief(brief, input.Route, alignErr != nil)
		var technical []semantic.MeaningRequirement
		meaningFrame, technical = separateVerificationProcessRequirements(meaningFrame)
		if len(technical) > 0 {
			if _, writeErr := input.Store.WriteJSON("technical-verification-constraints.json", technical); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "aligning", writeErr.Error(), false, writeErr)
			}
		}
		if _, writeErr := input.Store.WriteJSON("meaning-frame.json", meaningFrame); writeErr != nil {
			return fail(node, contract.StateNeedsHumanReview, "aligning", writeErr.Error(), false, writeErr)
		}
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed, StopReason: "meaning-frame-created", Artifacts: []string{"idea-brief.json", "meaning-frame.json"}}, nil
	}, input.RecordReceipt, input.PersistState, input.Journal)
	if graphErr != nil {
		if stopReason == "" {
			stopReason = graphErr.Error()
		}
		return taskFreezeResult{}, c.stop(input.Store, input.Budget, stopState, stopStage, stopReason, needsInput)
	}

	guidanceRound := 0
	stopStage = "guiding"
	requestGraph, graphErr = executePreparationGraphNodePersisted(ctx, requestGraph, "guidance", func(ctx context.Context, node graph.NodeTemplate) (graph.NodeReceipt, error) {
		if !structuredL1 {
			if validateErr := semantic.ValidateMeaningFrame(meaningFrame); validateErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "meaning-frame", validateErr.Error(), false, validateErr)
			}
			specCheck, checkErr := directSpecCheck(meaningFrame)
			if checkErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "semantic-checking", checkErr.Error(), false, checkErr)
			}
			if _, writeErr := input.Store.WriteJSON("spec-check-result.json", specCheck); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
			}
			var compileErr error
			draft, compileErr = semantic.CompileIntent(meaningFrame, specCheck)
			if compileErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "semantic-checking", compileErr.Error(), false, compileErr)
			}
			if _, writeErr := input.Store.WriteJSON("intent-draft.json", draft); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
			}
			if _, writeErr := input.Store.WriteJSON("interaction-policy.json", input.Interaction); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "understanding", writeErr.Error(), false, writeErr)
			}
			profile := c.profileForIntent(draft)
			understanding := buildL1UnderstandingPublication(brief, meaningFrame, draft, input.Route, input.Assurance, len(input.Inspection.Snapshot.Files) == 0)
			if _, writeErr := input.Store.WriteJSON("l1-understanding.json", understanding); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "understanding", writeErr.Error(), false, writeErr)
			}
			if input.Interaction.shouldPublishUnderstanding() {
				c.emitL1UnderstandingPublication(understanding, profile)
			}
			return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed, StopReason: "direct-intent-frozen", Artifacts: []string{"meaning-frame.json", "spec-check-result.json", "intent-draft.json", "interaction-policy.json", "l1-understanding.json"}}, nil
		}
		if pendingUnderstandingCorrection != "" {
			understandingCorrectionRound++
			if understandingCorrectionRound > maxL1UnderstandingCorrectionRounds {
				return fail(node, contract.StateNeedsInput, "understanding", "understanding-correction-limit", true, nil)
			}
			revisedSource := l1UnderstandingCorrectionSource(input.Request.RawInput, pendingUnderstandingCorrection)
			revisedSourceHash, hashErr := contract.SHA256(revisedSource)
			if hashErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "understanding", hashErr.Error(), false, hashErr)
			}
			candidate, alignErr := adapter.AlignIdeaBriefWithAdditionalEvidenceLabels(ctx, revisedSource, input.Root, evidencePaths, []string{"source:user-correction"}, adapter.ReasonixOptions{
				Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(input.Store.Dir, fmt.Sprintf("aligner-understanding-revision-%02d", understandingCorrectionRound)),
				Budget: input.Budget, Factory: c.Factory, Runtime: input.Request.Runtime, ModelCallTimeout: alignerModelCallTimeout,
			})
			if candidate.Transcript != "" {
				if _, writeErr := input.Store.Write(fmt.Sprintf("alignment-understanding-revision-%02d-transcript.jsonl", understandingCorrectionRound), []byte(candidate.Transcript)); writeErr != nil {
					return fail(node, contract.StateNeedsHumanReview, "aligning", writeErr.Error(), false, writeErr)
				}
			}
			if alignErr != nil {
				if _, writeErr := input.Store.WriteJSON(fmt.Sprintf("alignment-understanding-revision-%02d-error.json", understandingCorrectionRound), struct {
					Error     string `json:"error"`
					SessionID string `json:"session_id"`
				}{Error: alignErr.Error(), SessionID: candidate.SessionID}); writeErr != nil {
					return fail(node, contract.StateNeedsHumanReview, "aligning", writeErr.Error(), false, writeErr)
				}
				return fail(node, contract.StateNeedsHumanReview, "aligning", alignmentStopReason(alignErr), false, alignErr)
			}
			semanticSource = revisedSource
			brief = contract.NormalizeBrief(candidate.Brief)
			brief.ID = "idea-" + shortID(semanticSource)
			brief.RawRequest = semanticSource
			meaningFrame = meaningFrameFromBrief(brief, input.Route, false)
			var technical []semantic.MeaningRequirement
			meaningFrame, technical = separateVerificationProcessRequirements(meaningFrame)
			if len(technical) > 0 {
				if _, writeErr := input.Store.WriteJSON(fmt.Sprintf("technical-verification-constraints-understanding-revision-%02d.json", understandingCorrectionRound), technical); writeErr != nil {
					return fail(node, contract.StateNeedsHumanReview, "aligning", writeErr.Error(), false, writeErr)
				}
			}
			for name, value := range map[string]any{
				fmt.Sprintf("idea-brief-understanding-revision-%02d.json", understandingCorrectionRound):    brief,
				fmt.Sprintf("meaning-frame-understanding-revision-%02d.json", understandingCorrectionRound): meaningFrame,
				"idea-brief.json":    brief,
				"meaning-frame.json": meaningFrame,
			} {
				if _, writeErr := input.Store.WriteJSON(name, value); writeErr != nil {
					return fail(node, contract.StateNeedsHumanReview, "aligning", writeErr.Error(), false, writeErr)
				}
			}
			activeUnderstandingCorrection.RevisedRequestHash = revisedSourceHash
			activeUnderstandingCorrection.Status = "compiled"
			activeUnderstandingCorrection.RevisedIntentID = brief.ID
			if _, writeErr := input.Store.WriteJSON(fmt.Sprintf("l1-understanding-correction-%02d-compiled.json", understandingCorrectionRound), activeUnderstandingCorrection); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "aligning", writeErr.Error(), false, writeErr)
			}
			pendingUnderstandingCorrection = ""
		}
		guidanceRound++
		agenda, agendaErr := semantic.BuildDecisionAgenda(meaningFrame, 5)
		if agendaErr != nil {
			return fail(node, contract.StateNeedsHumanReview, "guiding", agendaErr.Error(), false, agendaErr)
		}
		unknown, hasQuestion := semantic.NextDecisionQuestion(agenda)
		if hasQuestion {
			if transitionErr := c.transition(input.Store, input.Budget, contract.StateGuiding, "guiding", "intent.guidance.requested", unknown.ID, false); transitionErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "guiding", transitionErr.Error(), false, transitionErr)
			}
			if !input.Request.Interactive || input.Request.Ask == nil {
				return fail(node, contract.StateNeedsInput, "guiding", "unresolved-high-impact-intent:"+unknown.ID, true, nil)
			}
			selected, askErr := askGuidance(ctx, input.Request.Ask, unknown)
			if askErr != nil {
				return fail(node, contract.StateRejected, "guiding", askErr.Error(), false, askErr)
			}
			updated, decision, guidanceErr := applyMeaningGuidanceSelection(meaningFrame, unknown, selected, "user")
			if guidanceErr != nil {
				return fail(node, contract.StateRejected, "guiding", guidanceErr.Error(), false, guidanceErr)
			}
			meaningFrame = updated
			if _, writeErr := input.Store.WriteJSON(fmt.Sprintf("guidance-%02d.json", guidanceRound), decision); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "guiding", writeErr.Error(), false, writeErr)
			}
			if _, writeErr := input.Store.WriteJSON("meaning-frame.json", meaningFrame); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "guiding", writeErr.Error(), false, writeErr)
			}
			nextAgenda, nextErr := semantic.BuildDecisionAgenda(meaningFrame, 5)
			if nextErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "guiding", nextErr.Error(), false, nextErr)
			}
			if _, moreQuestions := semantic.NextDecisionQuestion(nextAgenda); moreQuestions {
				if guidanceRound >= 5 {
					stopState, stopStage, stopReason, needsInput = contract.StateNeedsInput, "guiding", "intent-alignment-limit", true
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Blocked, StopReason: stopReason, Artifacts: []string{fmt.Sprintf("guidance-%02d.json", guidanceRound), "meaning-frame.json"}}, nil
				}
				return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Running, StopReason: "guidance-answer-recorded", Artifacts: []string{fmt.Sprintf("guidance-%02d.json", guidanceRound), "meaning-frame.json"}}, nil
			}
		}
		if agenda, agendaErr := semantic.BuildDecisionAgenda(meaningFrame, 5); agendaErr != nil {
			return fail(node, contract.StateNeedsHumanReview, "guiding", agendaErr.Error(), false, agendaErr)
		} else if _, hasQuestion := semantic.NextDecisionQuestion(agenda); hasQuestion {
			return fail(node, contract.StateNeedsInput, "guiding", "intent-alignment-limit", true, nil)
		}
		if validateErr := semantic.ValidateMeaningFrame(meaningFrame); validateErr != nil {
			return fail(node, contract.StateNeedsInput, "meaning-frame", validateErr.Error(), true, validateErr)
		}
		currentState := c.Status().State
		if currentState != contract.StateGuiding {
			currentState = contract.StateAligning
		}
		if transitionErr := c.transition(input.Store, input.Budget, currentState, "semantic-checking", "spec-check.started", "", false); transitionErr != nil {
			return fail(node, contract.StateNeedsHumanReview, "semantic-checking", transitionErr.Error(), false, transitionErr)
		}
		var specChecker specCheckReviewer = directSpecChecker{}
		if requiresIndependentSpecCheck(input.Assurance, meaningFrame) {
			specChecker = &adapter.ReasonixSpecChecker{Options: adapter.ReasonixOptions{
				Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(input.Store.Dir, "spec-checker"),
				Budget: input.Budget, Factory: c.Factory, ModelCallTimeout: specCheckerModelCallTimeout,
			}}
		}
		specCheck, specTranscript, specErr := specChecker.Review(ctx, meaningFrame, input.Root, evidencePaths)
		if specTranscript != "" {
			if _, writeErr := input.Store.Write("spec-check-transcript.jsonl", []byte(specTranscript)); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
			}
		}
		if specErr != nil {
			if _, writeErr := input.Store.WriteJSON("spec-check-error.json", struct {
				Error string `json:"error"`
			}{Error: specErr.Error()}); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
			}
			return fail(node, contract.StateNeedsHumanReview, "semantic-checking", specErr.Error(), false, specErr)
		}
		if _, writeErr := input.Store.WriteJSON("spec-check-result.json", specCheck); writeErr != nil {
			return fail(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
		}
		if specCheckRequiresSemanticRepair(specCheck) {
			repaired, repairErr := adapter.RepairIdeaBriefFromSpecCheck(ctx, semanticSource, input.Root, evidencePaths, meaningFrame, specCheck, adapter.ReasonixOptions{
				Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(input.Store.Dir, "aligner-semantic-repair"),
				Budget: input.Budget, Factory: c.Factory, Runtime: input.Request.Runtime, ModelCallTimeout: specCheckerModelCallTimeout,
			})
			if repaired.Transcript != "" {
				if _, writeErr := input.Store.Write("semantic-repair-transcript.jsonl", []byte(repaired.Transcript)); writeErr != nil {
					return fail(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
				}
			}
			if repairErr != nil {
				if _, writeErr := input.Store.WriteJSON("semantic-repair-error.json", struct {
					Error     string `json:"error"`
					SessionID string `json:"session_id"`
				}{Error: repairErr.Error(), SessionID: repaired.SessionID}); writeErr != nil {
					return fail(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
				}
				return fail(node, contract.StateNeedsHumanReview, "semantic-checking", "semantic-repair-failed", false, repairErr)
			}
			brief = contract.NormalizeBrief(repaired.Brief)
			brief.ID, brief.RawRequest = "idea-"+shortID(semanticSource), semanticSource
			if _, writeErr := input.Store.WriteJSON("semantic-repair-idea-brief.json", brief); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
			}
			meaningFrame = meaningFrameFromBrief(brief, input.Route, false)
			var repairedTechnical []semantic.MeaningRequirement
			meaningFrame, repairedTechnical = separateVerificationProcessRequirements(meaningFrame)
			if validateErr := semantic.ValidateMeaningFrame(meaningFrame); validateErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "semantic-checking", "semantic-repair-invalid", false, validateErr)
			}
			if len(repairedTechnical) > 0 {
				if _, writeErr := input.Store.WriteJSON("technical-verification-constraints.json", repairedTechnical); writeErr != nil {
					return fail(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
				}
			}
			for _, artifact := range []string{"meaning-frame-repair-01.json", "meaning-frame.json"} {
				if _, writeErr := input.Store.WriteJSON(artifact, meaningFrame); writeErr != nil {
					return fail(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
				}
			}
			recheck := &adapter.ReasonixSpecChecker{Options: adapter.ReasonixOptions{
				Model: c.Model, MaxSteps: c.MaxSteps, SessionDir: adapter.SessionDir(input.Store.Dir, "spec-checker-after-semantic-repair"),
				Budget: input.Budget, Factory: c.Factory, ModelCallTimeout: specCheckerModelCallTimeout,
			}}
			specCheck, specTranscript, specErr = recheck.Review(ctx, meaningFrame, input.Root, evidencePaths)
			if specTranscript != "" {
				if _, writeErr := input.Store.Write("spec-check-recheck-transcript.jsonl", []byte(specTranscript)); writeErr != nil {
					return fail(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
				}
			}
			if specErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "semantic-checking", specErr.Error(), false, specErr)
			}
			for _, artifact := range []string{"spec-check-result-repair-01.json", "spec-check-result.json"} {
				if _, writeErr := input.Store.WriteJSON(artifact, specCheck); writeErr != nil {
					return fail(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
				}
			}
			if specCheck.Verdict == semantic.SpecCheckNeedsInput {
				// A repeated transfer defect is an internal semantic-validation
				// failure, not evidence that the user owes AIP a new value choice.
				return fail(node, contract.StateNeedsHumanReview, "semantic-checking", "semantic-transfer-unresolved-after-repair", false, nil)
			}
		}
		if specCheck.Verdict != semantic.SpecCheckPass {
			return fail(node, contract.StateNeedsHumanReview, "semantic-checking", "spec-check-blocked", false, nil)
		}
		var compileErr error
		draft, compileErr = semantic.CompileIntent(meaningFrame, specCheck)
		if compileErr != nil {
			return fail(node, contract.StateNeedsHumanReview, "semantic-checking", compileErr.Error(), false, compileErr)
		}
		if _, writeErr := input.Store.WriteJSON("intent-draft.json", draft); writeErr != nil {
			return fail(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
		}
		if understandingCorrectionRound > 0 {
			if _, writeErr := input.Store.WriteJSON(fmt.Sprintf("intent-draft-understanding-revision-%02d.json", understandingCorrectionRound), draft); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "semantic-checking", writeErr.Error(), false, writeErr)
			}
		}
		profile := c.profileForIntent(draft)
		if _, writeErr := input.Store.WriteJSON("interaction-policy.json", input.Interaction); writeErr != nil {
			return fail(node, contract.StateNeedsHumanReview, "understanding", writeErr.Error(), false, writeErr)
		}
		understanding := buildL1UnderstandingPublication(brief, meaningFrame, draft, input.Route, input.Assurance, len(input.Inspection.Snapshot.Files) == 0)
		if _, writeErr := input.Store.WriteJSON("l1-understanding.json", understanding); writeErr != nil {
			return fail(node, contract.StateNeedsHumanReview, "understanding", writeErr.Error(), false, writeErr)
		}
		if understandingCorrectionRound > 0 {
			if _, writeErr := input.Store.WriteJSON(fmt.Sprintf("l1-understanding-revision-%02d.json", understandingCorrectionRound), understanding); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "understanding", writeErr.Error(), false, writeErr)
			}
		}
		c.emitL1UnderstandingPublication(understanding, profile)
		if understanding.ConfirmationRequired {
			if !input.Request.Interactive || input.Request.Ask == nil {
				// A headless call cannot answer an Ask prompt. An explicit request
				// whose semantic agenda is already complete may continue, but the
				// receipt must not pretend that a human confirmation occurred.
				understanding.ConfirmationStatus = "recorded-headless-explicit"
			} else {
				answer, confirmed, confirmationErr := askL1UnderstandingConfirmation(ctx, input.Request.Ask, understanding)
				understanding.UserResponse = answer
				if confirmationErr != nil {
					understanding.ConfirmationStatus = "unanswered"
					if _, writeErr := input.Store.WriteJSON("l1-understanding.json", understanding); writeErr != nil {
						return fail(node, contract.StateNeedsHumanReview, "understanding", writeErr.Error(), false, writeErr)
					}
					return fail(node, contract.StateNeedsInput, "understanding", "understanding-confirmation-unanswered", true, confirmationErr)
				}
				if !confirmed {
					if answer == understandingRevisionLabel {
						understanding.ConfirmationStatus = "revision-requested"
						if _, writeErr := input.Store.WriteJSON("l1-understanding.json", understanding); writeErr != nil {
							return fail(node, contract.StateNeedsHumanReview, "understanding", writeErr.Error(), false, writeErr)
						}
						return fail(node, contract.StateNeedsInput, "understanding", "understanding-revision-required", true, nil)
					}
					if understandingCorrectionRound >= maxL1UnderstandingCorrectionRounds {
						understanding.ConfirmationStatus = "correction-limit-reached"
						if _, writeErr := input.Store.WriteJSON("l1-understanding.json", understanding); writeErr != nil {
							return fail(node, contract.StateNeedsHumanReview, "understanding", writeErr.Error(), false, writeErr)
						}
						return fail(node, contract.StateNeedsInput, "understanding", "understanding-correction-limit", true, nil)
					}
					initialHash, hashErr := semantic.MeaningFrameSHA256(meaningFrame)
					if hashErr != nil {
						return fail(node, contract.StateNeedsHumanReview, "understanding", hashErr.Error(), false, hashErr)
					}
					understanding.ConfirmationStatus = "correction-received"
					activeUnderstandingCorrection = l1UnderstandingCorrectionReceipt{
						Version: contract.Version, Round: understandingCorrectionRound + 1,
						InitialIntentID: draft.ID, InitialMeaningFrameHash: initialHash,
						UserCorrection: answer, Status: "received",
					}
					for name, value := range map[string]any{
						"idea-brief-understanding-initial.json":        brief,
						"meaning-frame-understanding-initial.json":     meaningFrame,
						"spec-check-result-understanding-initial.json": specCheck,
						"intent-draft-understanding-initial.json":      draft,
						"l1-understanding-initial.json":                understanding,
						"l1-understanding-correction-01.json":          activeUnderstandingCorrection,
					} {
						if _, writeErr := input.Store.WriteJSON(name, value); writeErr != nil {
							return fail(node, contract.StateNeedsHumanReview, "understanding", writeErr.Error(), false, writeErr)
						}
					}
					if input.Request.RecordUserSemanticReply != nil {
						input.Request.RecordUserSemanticReply(ctx, answer)
					}
					if _, writeErr := input.Store.WriteJSON("l1-understanding.json", understanding); writeErr != nil {
						return fail(node, contract.StateNeedsHumanReview, "understanding", writeErr.Error(), false, writeErr)
					}
					pendingUnderstandingCorrection = answer
					return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Running, StopReason: "understanding-correction-received", Artifacts: []string{"l1-understanding-initial.json", "l1-understanding-correction-01.json"}}, nil
				}
				understanding.ConfirmationStatus = "confirmed"
				meaningFrame = confirmedMeaningFrameFromPublication(understanding, semanticSource)
				if validateErr := semantic.ValidateMeaningFrame(meaningFrame); validateErr != nil {
					return fail(node, contract.StateNeedsHumanReview, "understanding", validateErr.Error(), false, validateErr)
				}
				confirmedSpecCheck, confirmedErr := directSpecCheck(meaningFrame)
				if confirmedErr != nil {
					return fail(node, contract.StateNeedsHumanReview, "understanding", confirmedErr.Error(), false, confirmedErr)
				}
				draft, confirmedErr = semantic.CompileIntent(meaningFrame, confirmedSpecCheck)
				if confirmedErr != nil {
					return fail(node, contract.StateNeedsHumanReview, "understanding", confirmedErr.Error(), false, confirmedErr)
				}
				for name, value := range map[string]any{
					"meaning-frame.json":     meaningFrame,
					"spec-check-result.json": confirmedSpecCheck,
					"intent-draft.json":      draft,
				} {
					if _, writeErr := input.Store.WriteJSON(name, value); writeErr != nil {
						return fail(node, contract.StateNeedsHumanReview, "understanding", writeErr.Error(), false, writeErr)
					}
				}
			}
		}
		if _, writeErr := input.Store.WriteJSON("l1-understanding.json", understanding); writeErr != nil {
			return fail(node, contract.StateNeedsHumanReview, "understanding", writeErr.Error(), false, writeErr)
		}
		if understandingCorrectionRound > 0 {
			if _, writeErr := input.Store.WriteJSON(fmt.Sprintf("l1-understanding-revision-%02d-confirmation.json", understandingCorrectionRound), understanding); writeErr != nil {
				return fail(node, contract.StateNeedsHumanReview, "understanding", writeErr.Error(), false, writeErr)
			}
		}
		return graph.NodeReceipt{NodeID: node.ID, Role: node.Role, Status: graph.Passed, StopReason: "intent-understanding-and-spec-check-passed", Artifacts: []string{"meaning-frame.json", "spec-check-result.json", "intent-draft.json", "l1-understanding.json"}}, nil
	}, input.RecordReceipt, input.PersistState, input.Journal)
	if graphErr != nil {
		if stopReason == "" {
			stopReason = graphErr.Error()
		}
		return taskFreezeResult{}, c.stop(input.Store, input.Budget, stopState, stopStage, stopReason, needsInput)
	}
	if brief.StateChangeRequired != nil && !*brief.StateChangeRequired {
		if _, writeErr := input.Store.WriteJSON("execution-admission-withdrawn.json", struct {
			Reason string `json:"reason"`
		}{Reason: "user-confirmed-read-only-understanding"}); writeErr != nil {
			return taskFreezeResult{}, writeErr
		}
		return taskFreezeResult{
			Graph: requestGraph, EvidencePaths: evidencePaths, Brief: brief, Draft: draft,
		}, nil
	}

	requestGraph, graphErr = graph.FreezeTask(requestGraph, frozenTaskSemantics(draft))
	if graphErr != nil {
		return taskFreezeResult{}, c.stop(input.Store, input.Budget, contract.StateNeedsHumanReview, "freeze-task", graphErr.Error(), false)
	}
	requestGraph, graphErr = advancePreparedGraphNodePersisted(ctx, requestGraph, "freeze-task", graph.Passed, "task-semantics-frozen", input.RecordReceipt, input.PersistState, input.Journal, "frozen-task-semantics.json")
	if graphErr != nil {
		return taskFreezeResult{}, c.stop(input.Store, input.Budget, contract.StateNeedsHumanReview, "graph.freeze-task", graphErr.Error(), false)
	}
	for name, value := range map[string]any{
		"frozen-task-semantics.json": frozenTaskSemantics(draft),
		"graph-instance.json":        requestGraph,
		"graph-state.json":           requestGraph,
	} {
		if _, err := input.Store.WriteJSON(name, value); err != nil {
			return taskFreezeResult{}, err
		}
	}
	if err := c.transition(input.Store, input.Budget, contract.StateAwaitingScope, "awaiting_scope", "scope.derivation.started", input.Route.Reason, false); err != nil {
		return taskFreezeResult{}, err
	}
	return taskFreezeResult{Graph: requestGraph, EvidencePaths: evidencePaths, Brief: brief, Draft: draft}, nil
}

func admissionRequiresStructuredL1(brief contract.IdeaBrief, inspection aipruntime.ProjectInspection, preference userAssurancePreference, rawRequest string) bool {
	if preference.Explicit && graph.AtLeast(preference.Requested, graph.AssuranceA2) {
		return true
	}
	if len(brief.Unknowns) > 0 || len(brief.NonGoals) > 0 || len(brief.Requirements) >= 3 {
		return true
	}
	irreversible, external, sensitive := requestRiskSignals(rawRequest)
	if irreversible > 0 || external > 0 || len(sensitive) > 0 {
		return true
	}
	// An empty visible project is a structural greenfield fact. Confirm the
	// model's understanding before it creates a new project shape.
	return len(inspection.Snapshot.Files) == 0
}
