// Package presentation projects AIP-owned records into a concise read-only
// user view. It cannot execute work or mutate authoritative records.
package presentation

import (
	"fmt"
	"slices"

	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
)

type View struct {
	State   string `json:"state"`
	Summary string `json:"summary"`
	// Report is the model's public explanation, not a verification finding.
	Report string `json:"report,omitempty"`
	Lesson string `json:"lesson,omitempty"`
	// StopReason is the Run owner's recorded reason, for technical details only.
	StopReason               string                       `json:"stop_reason,omitempty"`
	RequiredNext             string                       `json:"required_next,omitempty"`
	Candidate                string                       `json:"candidate,omitempty"`
	BackupCount              int                          `json:"backup_count,omitempty"`
	Verification             outcome.VerificationStrength `json:"verification"`
	Limits                   []string                     `json:"limits,omitempty"`
	Conflicts                []string                     `json:"conflicts,omitempty"`
	TechnicalDetailAvailable bool                         `json:"technical_detail_available"`
}

func Project(run work.RunRecord, verification outcome.VerificationStrength, delivery *outcome.DeliveryRecord, evidenceIDs []string, records ...outcome.EvidenceRecord) (View, error) {
	if !validVerification(verification) {
		return View{}, fmt.Errorf("invalid verification strength %q", verification)
	}
	view := View{
		State: string(run.Status()), Verification: verification,
		TechnicalDetailAvailable: len(evidenceIDs) > 0,
	}
	if delivery != nil {
		// Delivery records the assessment at application time; the Run may now
		// refer to a newer assessment of the same sealed candidate.
		sameAssessment := run.AcceptanceID() == "" || run.AcceptanceID() == delivery.AcceptanceID()
		if delivery.RunID() != run.ID() || delivery.RunLineageID() != run.LineageID() || (sameAssessment && delivery.Strength() != verification) {
			return View{}, fmt.Errorf("Delivery does not match the projected Run and Verification")
		}
		view.Candidate = delivery.CandidatePath()
		if sameAssessment {
			view.Limits = delivery.RemainingLimits()
		}
		for _, item := range delivery.ApplicationItems() {
			if item.BackupPath != "" {
				view.BackupCount++
			}
			if item.State == outcome.ApplicationConflicted {
				view.Conflicts = append(view.Conflicts, item.Path)
			}
		}
	}
	// One Attempt can have several assessments. Only the current one's
	// findings belong in this reply, not the whole journal or raw tool output.
	reviewed := false
	var concerns []string
	for _, r := range records {
		f, ok := r.Finding()
		if !ok || !slices.Contains(evidenceIDs, r.ID()) {
			continue
		}
		reviewed = true
		if run.Status() == work.RunCompleted && verification == outcome.Verified && f.Required && f.Status == outcome.FindingPass && view.Lesson == "" {
			view.Lesson = f.Lesson
		}
		if f.Concern != "" {
			label := "待核实："
			if f.Status == outcome.FindingFail {
				label = "未通过："
			}
			concerns = append(concerns, label+f.Concern)
		}
	}
	switch run.Status() {
	case work.RunRunning:
		view.Summary = "正在处理你的任务。"
	case work.RunBlocked:
		view.StopReason = run.BlockReason()
		view.Summary = "任务已暂停，当前进度和证据已保留。"
		view.RequiredNext = "查看暂停原因后，可以继续当前任务。"
		if view.StopReason == work.BlockedRepairReview {
			view.Summary = "任务已暂停。修改后接连遇到问题，原因还没查清，已保留当前进度。"
			view.RequiredNext = "继续当前任务即可接着排查，不用重新描述需求。"
		}
	case work.RunFailed:
		view.StopReason = run.TerminalReason()
		view.Summary = "任务未完成，已有结果和证据已保留。"
		view.RequiredNext = "查看详情，再决定下一步。"
	case work.RunCancelled:
		view.StopReason = run.TerminalReason()
		view.Summary = "任务已取消。"
	case work.RunCompleted:
		switch verification {
		case outcome.Verified:
			view.Summary = "任务所需的检查已通过。"
		case outcome.PartiallyVerified:
			view.Summary = "已有结果，部分事项尚未验证。"
			view.RequiredNext = "使用结果前，请查看尚未验证的事项。"
		case outcome.Unverified:
			view.Summary = "已有结果，尚未验证。"
			view.RequiredNext = "需要确认时，可独立复核已有成果。"
			view.Limits = []string{"本次未进行独立复核。"}
			if reviewed {
				view.Summary = "复核未得出结论，结果尚未验证。"
				view.RequiredNext = "可以单独重试复核，不用重新执行任务。"
				view.Limits = []string{"独立复核未能确认结果是否符合要求。"}
			}
		}
	default:
		return View{}, fmt.Errorf("invalid Run status %q", run.Status())
	}
	if len(concerns) > 0 && (run.Status() == work.RunBlocked || run.Status() == work.RunCompleted) {
		view.Limits = concerns
		if run.Status() == work.RunBlocked {
			view.Summary = "复核发现问题，任务已暂停。"
		} else {
			view.Summary = "复核提出了待核实的问题。"
		}
		view.RequiredNext = "请先查看详情中的复核意见。"
	}
	if delivery != nil && delivery.Status() == outcome.DeliveryCandidate {
		if len(view.Conflicts) != 0 {
			view.Summary += "应用遇到冲突，未覆盖冲突文件，结果已保留。"
			view.RequiredNext = "继续当前对话，合并两边改动后再应用。"
		} else {
			view.Summary += "结果尚未应用到项目，已保留供你查看。"
			if len(concerns) == 0 {
				view.RequiredNext = "查看结果后，再决定是否应用。"
			}
		}
	}
	if delivery != nil && delivery.Status() == outcome.Delivered {
		switch {
		case len(delivery.ApplicationItems()) > 0:
			view.Summary += "结果已应用到项目。"
		case delivery.ApplicationPlanned():
			view.Summary += "本次没有文件改动。"
		default:
			view.Summary += "交付已记录。"
		}
		if view.BackupCount > 0 {
			view.Summary += "原内容已备份。"
		}
	}
	view.TechnicalDetailAvailable = view.TechnicalDetailAvailable || view.StopReason != ""
	return view, nil
}

// ProjectRepairDiagnosis adds the decision a user needs to the current outcome
// view. A diagnosis cannot replace the assessment, candidate or work report.
func ProjectRepairDiagnosis(run work.RunRecord, diagnosis outcome.RepairDiagnosis, view View) (View, error) {
	if run.Status() != work.RunBlocked {
		return View{}, fmt.Errorf("Repair diagnosis can only project a blocked Run")
	}
	if err := diagnosis.Validate(); err != nil {
		return View{}, err
	}
	if diagnosis.Scope == outcome.RepairLocal {
		return View{}, fmt.Errorf("local Repair diagnosis permits continuation and is not a paused projection")
	}
	view.Summary = "任务已暂停。" + diagnosis.Explanation
	view.RequiredNext = diagnosis.NextStep
	return view, nil
}

func validVerification(value outcome.VerificationStrength) bool {
	switch value {
	case outcome.Verified, outcome.PartiallyVerified, outcome.Unverified:
		return true
	default:
		return false
	}
}
