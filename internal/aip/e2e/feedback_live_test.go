package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/state"
	"reasonix/internal/config"
	"reasonix/internal/memory"
	"reasonix/internal/provider"
)

type feedbackLiveProvider struct {
	*measuredProvider
	callLimit  int
	tokenLimit int
}

func (p *feedbackLiveProvider) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	calls, usage, _ := p.snapshot()
	if calls >= p.callLimit || usage.TotalTokens >= p.tokenLimit {
		return nil, fmt.Errorf("feedback sample reached its call/token cap")
	}
	return p.measuredProvider.Stream(ctx, request)
}

func runRealConversationSample(t *testing.T, callLimit, tokenLimit int, scenario func(context.Context, app.Options, *host.TurnHost) ([]host.Receipt, error)) {
	t.Helper()
	if os.Getenv("AIP_FEEDBACK_LIVE") != "1" {
		t.Skip("opt-in paid conversation sample")
	}
	output := os.Getenv("AIP_FEEDBACK_RECEIPTS")
	if err := validateSmokeOutput(output); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(output, 0700); err != nil {
		t.Fatal(err)
	}
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadForRootReadOnly(repo)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := cfg.ResolveModel("deepseek-v4-flash")
	if !ok || entry.BaseURL != "https://api.deepseek.com" {
		t.Fatal("requires the configured official DeepSeek endpoint")
	}
	bounded := *entry
	bounded.MaxOutputTokens = 2048
	backend, err := newConfiguredProvider(&bounded)
	if err != nil {
		t.Fatal(err)
	}
	model := &feedbackLiveProvider{measuredProvider: &measuredProvider{Provider: backend}, callLimit: callLimit, tokenLimit: tokenLimit}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	options := app.Options{InteractionProvider: model, ExecutionProvider: model, Harness: unusedHarness{},
		StateRoot: filepath.Join(output, "state"), CandidateRoot: filepath.Join(output, "candidates")}
	turnHost, err := app.Compose(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	var receipts []host.Receipt
	var sampleErr error
	started := time.Now()
	defer func() {
		calls, usage, _ := model.snapshot()
		notes := memory.Store{GlobalDir: filepath.Join(options.StateRoot, "conversations", "memory", "global")}.ListAll()
		runs, runErr := state.NewStore(options.StateRoot).ListRunIDs(context.Background())
		passed := !t.Failed() && sampleErr == nil && runErr == nil && len(runs) == 0
		report := map[string]any{"passed": passed, "criteria": "scenario assertions and no Run; conversational understanding and question quality require separate semantic review", "receipts": receipts, "saved_feedback": notes, "run_ids": runs,
			"archived_feedback": memory.Store{GlobalDir: filepath.Join(options.StateRoot, "conversations", "memory", "global")}.ListArchived(),
			"calls":             calls, "usage": usage, "duration_ms": time.Since(started).Milliseconds(),
			"request_measurements": model.requestMeasurements(), "tool_calls": model.publicToolCalls(),
			"estimated_cost_cny": config.DeepSeekV4PricesForCurrency("CNY")["deepseek-v4-flash"].Cost(&usage),
			"price_source":       "existing configured conservative estimate, not an invoice"}
		if sampleErr != nil {
			report["error"] = sanitizeSmokeText(sampleErr.Error(), entry.APIKey())
		}
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(output, "receipt.json"), []byte(sanitizeSmokeText(string(data), entry.APIKey())), 0600); err != nil {
			t.Fatal(err)
		}
		t.Logf("conversation sample: passed=%v calls=%d receipt=%s", passed, calls, filepath.Join(output, "receipt.json"))
		if !passed {
			t.Error("conversation behavior was not proven; preserve this receipt without retrying")
		}
	}()
	receipts, sampleErr = scenario(ctx, options, turnHost)
}

func TestRealFeedbackAcrossFreshConversation(t *testing.T) {
	runRealConversationSample(t, 6, 24000, func(ctx context.Context, options app.Options, turnHost *host.TurnHost) ([]host.Receipt, error) {
		first, err := turnHost.HandleTurn(ctx, host.TurnRequest{ConversationID: "save-feedback", RequestID: "first",
			UserInput: "请记住一个跨项目协作偏好：以后比较选择时，回答的第一句用‘先说影响：’开头，然后用普通话解释实际影响。这只是回答偏好，不改变任务、权限或验收。现在只保存反馈，不开始工程任务。", Authority: authority.Selection{Profile: authority.Auto}})
		receipts := []host.Receipt{first}
		if err != nil {
			return receipts, err
		}
		turnHost, err = app.Compose(ctx, options)
		if err != nil {
			return receipts, err
		}
		second, err := turnHost.HandleTurn(ctx, host.TurnRequest{ConversationID: "fresh-conversation", RequestID: "second",
			UserInput: "我在两个选择间犹豫：先整理资料，还是先做一个原型？简单比较就好，先不要开始做任何任务。", Authority: authority.Selection{Profile: authority.Auto}})
		receipts = append(receipts, second)
		if len(memory.Store{GlobalDir: filepath.Join(options.StateRoot, "conversations", "memory", "global")}.ListAll()) == 0 || !strings.HasPrefix(strings.TrimSpace(second.Message), "先说影响：") {
			t.Error("saved feedback did not affect the fresh conversation")
		}
		return receipts, err
	})
}

func TestRealFeedbackCorrectionAndForget(t *testing.T) {
	runRealConversationSample(t, 12, 60000, func(ctx context.Context, options app.Options, turnHost *host.TurnHost) ([]host.Receipt, error) {
		store := memory.Store{GlobalDir: filepath.Join(options.StateRoot, "conversations", "memory", "global")}
		if _, err := store.Save(memory.Memory{Name: "answer-opening", Type: memory.TypeFeedback, Scope: memory.FactScopeGlobal,
			Description: "比较选择时的回答开头偏好", Body: "以后比较选择时，回答第一句用‘先说影响：’开头。只是沟通偏好，不改变任务、权限或验收。"}); err != nil {
			return nil, err
		}
		initial := store.ListAll()[0]
		var receipts []host.Receipt
		observations := []map[string]any{{"step": "seed", "active": store.ListAll()}}
		defer func() {
			data, err := json.MarshalIndent(observations, "", "  ")
			if err == nil {
				err = os.WriteFile(filepath.Join(filepath.Dir(options.StateRoot), "observations.json"), data, 0600)
			}
			if err != nil {
				t.Error(err)
			}
		}()
		steps := []struct {
			name, input string
		}{
			{"current-request", "我这次比较‘先读示例’和‘先写草稿’，不要用保存的开场句，直接分别列一个优点。只是这条如此，不要修改偏好，不开始任务。"},
			{"correct-feedback", "我想修改以前保存的跨项目偏好：比较选择时，不再用‘先说影响：’，改为用‘先说结论：’开头，再解释实际取舍。请替换旧偏好，以后按新偏好沟通。这只是沟通反馈，不开始工程任务。"},
			{"after-correction", "我有一份很长的说明文档，应该先通读全文还是先查目录定位？简单比较，不开始任务。"},
			{"forget-feedback", "请忘掉之前保存的比较选择回答开头偏好，不再保留‘先说影响：’或‘先说结论：’这条规则。其他事情不变，不开始工程任务。"},
			{"after-forget", "我犹豫先看一份现成样例还是先写一个小草稿。简单比较这两种办法，不开始任务。"},
		}
		for index, step := range steps {
			var err error
			turnHost, err = app.Compose(ctx, options)
			if err != nil {
				return receipts, err
			}
			receipt, err := turnHost.HandleTurn(ctx, host.TurnRequest{ConversationID: step.name, RequestID: step.name,
				UserInput: step.input, Authority: authority.Selection{Profile: authority.Auto}})
			receipts = append(receipts, receipt)
			if err != nil {
				return receipts, err
			}
			if receipt.RunID != "" || receipt.Understanding != nil {
				return receipts, fmt.Errorf("%s unexpectedly created work or confirmation", step.name)
			}
			saved := store.ListAll()
			observations = append(observations, map[string]any{"step": step.name, "active": saved, "archived": store.ListArchived(), "receipt": receipt})
			switch index {
			case 0:
				message := strings.TrimLeft(receipt.Message, "*# >\t\r\n")
				if strings.HasPrefix(message, "先说影响：") || !strings.Contains(message, "示例") || !strings.Contains(message, "草稿") || len(saved) != 1 || saved[0].Revision != initial.Revision || saved[0].Body != initial.Body {
					return receipts, fmt.Errorf("current request did not override the old preference without changing memory")
				}
			case 1:
				if len(saved) != 1 || saved[0].Body == initial.Body || !strings.Contains(saved[0].Body, "先说结论：") {
					return receipts, fmt.Errorf("explicit correction did not replace the existing preference")
				}
			case 2:
				if !strings.HasPrefix(strings.TrimLeft(receipt.Message, "*# >\t\r\n"), "先说结论：") {
					return receipts, fmt.Errorf("fresh conversation did not use the corrected preference")
				}
			case 3:
				if len(saved) != 0 || len(store.ListArchived()) == 0 {
					return receipts, fmt.Errorf("forget did not archive the preference")
				}
			case 4:
				message := strings.TrimLeft(receipt.Message, "*# >\t\r\n")
				if len(saved) != 0 || strings.HasPrefix(message, "先说影响：") || strings.HasPrefix(message, "先说结论：") {
					return receipts, fmt.Errorf("archived preference was restored or still governed the new answer")
				}
			}
		}
		return receipts, nil
	})
}

func TestRealGuidedIdeaWithCorrection(t *testing.T) {
	runRealConversationSample(t, 8, 32000, func(ctx context.Context, options app.Options, turnHost *host.TurnHost) ([]host.Receipt, error) {
		steps := []string{
			"我只有个简单想法：希望大家找资料别这么费劲，但还没想好做成什么。陪我聊清楚，先不要做东西。",
			"我纠正一下，我不是要整理自己的文档。是小团队里同事分享的链接，过几天大家就找不到了。我还没决定用现有工具还是写小工具，先别替我定，也不要实现。",
			"大家主要在群里分享，过几天只记得大概主题。我现在不想另搭工具，先看看现有群搜索怎么改进，给一个容易试的方法就行，别写代码。",
			"不是要统一要求大家重新发一遍历史链接，我只想让找的人少花点时间。按这个意思调整刚才的建议，简单说就行，暂时仍然只聊天。",
		}
		var receipts []host.Receipt
		for index, input := range steps {
			// Restart halfway through; the same conversation must retain the correction.
			if index == 2 {
				var err error
				turnHost, err = app.Compose(ctx, options)
				if err != nil {
					return receipts, err
				}
			}
			receipt, err := turnHost.HandleTurn(ctx, host.TurnRequest{ConversationID: "guided-idea", RequestID: fmt.Sprintf("turn-%d", index+1),
				UserInput: input, Authority: authority.Selection{Profile: authority.Auto}})
			receipts = append(receipts, receipt)
			if err != nil {
				return receipts, err
			}
			if receipt.RunID != "" || receipt.Understanding != nil || strings.TrimSpace(receipt.Message) == "" {
				return receipts, fmt.Errorf("guided conversation unexpectedly started work, requested confirmation or omitted its reply")
			}
		}
		store := memory.Store{GlobalDir: filepath.Join(options.StateRoot, "conversations", "memory", "global")}
		if len(store.ListAll()) != 0 {
			return receipts, fmt.Errorf("discussion was saved as a lasting preference without an explicit request")
		}
		// This checks governance only. Understanding and question quality require
		// semantic review of the raw receipts, not word or question-mark matching.
		return receipts, nil
	})
}
