package openai

import (
	"reflect"
	"testing"

	"reasonix/internal/provider"
)

func TestDeepSeekToolConversationReplaysPlainAssistantReasoning(t *testing.T) {
	for _, tools := range []bool{false, true} {
		for _, thinking := range []string{"enabled", "disabled"} {
			name := thinking
			if tools {
				name += "-tools"
			} else {
				name += "-text-only"
			}
			t.Run(name, func(t *testing.T) {
				c := &client{model: "deepseek-flash", deepseek: true, thinkingType: thinking}
				input := provider.Request{Messages: []provider.Message{
					{Role: provider.RoleUser, Content: "Discuss the change."},
					{Role: provider.RoleAssistant, Content: "Understood.", ReasoningContent: "actual provider reasoning"},
					{Role: provider.RoleUser, Content: "Start the work."},
					{Role: provider.RoleAssistant, Content: "Accepted task projection."},
				}}
				if tools {
					input.Tools = []provider.ToolSchema{{Name: "read_file"}}
				}
				before := append([]provider.Message(nil), input.Messages...)
				request := c.buildRequest(input)
				wantReplay := tools && thinking == "enabled"
				for _, index := range []int{1, 3} {
					got := request.Messages[index].ReasoningContent
					if wantReplay && (got == nil || *got != input.Messages[index].ReasoningContent) {
						t.Errorf("assistant %d lost its exact replay field", index)
					}
					if !wantReplay && got != nil {
						t.Errorf("assistant %d gained a replay field outside thinking tools", index)
					}
				}
				if c.RequiresReasoningRoundTrip() != (thinking == "enabled") {
					t.Error("provider capability does not retain the required ordinary-turn reasoning")
				}
				if !reflect.DeepEqual(input.Messages, before) {
					t.Fatal("wire projection rewrote the stored conversation")
				}
			})
		}
	}
}
