package harness

import (
	"encoding/json"
	"strings"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/packages/param"
	"github.com/openai/openai-go/v4/responses"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

func toTools(tools []tool.Tool) []responses.ToolUnionParam {
	var result []responses.ToolUnionParam

	for _, t := range tools {
		if t.Name == "" {
			continue
		}
		if t.NativeComputer && t.Name == "computer" {
			result = append(result, responses.ToolUnionParam{OfComputer: &responses.ComputerToolParam{}})
			continue
		}

		f := &responses.FunctionToolParam{
			Name:       t.Name,
			Parameters: t.Parameters,
			Strict:     openai.Bool(false),
		}

		if t.Description != "" {
			f.Description = openai.String(t.Description)
		}

		result = append(result, responses.ToolUnionParam{
			OfFunction: f,
		})
	}

	return result
}

func toInput(messages []Message) []responses.ResponseInputItemUnionParam {
	var items []responses.ResponseInputItemUnionParam
	var computers map[string]string

	// A tool result carries its own attachments (see toolOutput). Journals
	// written before that stored an image as a File entry next to the result;
	// those still travel as a user input message, flushed only after a
	// contiguous run of tool-result messages so strict backends never see a
	// user message between function call outputs.
	var images []responses.ResponseInputContentUnionParam

	flushImages := func() {
		if len(images) == 0 {
			return
		}
		items = append(items, responses.ResponseInputItemUnionParam{
			OfInputMessage: &responses.ResponseInputItemMessageParam{Role: "user", Content: images},
		})
		images = nil
	}

	for _, m := range messages {
		for _, c := range m.Content {
			if tc := c.ToolCall; tc != nil && tc.Name == "computer" && tc.Kind == "computer" {
				if computers == nil {
					computers = make(map[string]string)
				}
				computers[tc.ID] = tc.Args
			}
		}
		switch m.Role {
		case RoleAssistant:
			if !hasToolResult(m) {
				flushImages()
			}
			msgItems, msgImages := assistantToInput(m)
			items = append(items, msgItems...)
			images = append(images, msgImages...)
		case RoleSystem, RoleUser:
			flushImages()
			items = append(items, userToInput(m)...)
		}
	}
	flushImages()
	if len(computers) > 0 {
		replayComputer(items, computers)
	}
	return items
}

// Native outputs can only contain a screenshot. Keep a failed, declined or
// interrupted pair in function form so the model sees the error and we never
// fabricate a screenshot or acknowledge a safety check.
func replayComputer(items []responses.ResponseInputItemUnionParam, calls map[string]string) {
	positions := make(map[string]int)
	for i, item := range items {
		if call := item.OfFunctionCall; call != nil && calls[call.CallID] != "" {
			positions[call.CallID] = i
		}
		output := item.OfFunctionCallOutput
		if output == nil {
			continue
		}
		id := output.CallID.Value
		pos, ok := positions[id]
		parts := output.Output.OfResponseFunctionCallOutputItemArray
		if !ok || len(parts) != 1 || parts[0].OfInputImage == nil {
			continue
		}
		var stored struct {
			Type   string `json:"type"`
			CallID string `json:"call_id"`
		}
		if json.Unmarshal([]byte(calls[id]), &stored) != nil || stored.Type != "computer_call" || stored.CallID != id {
			continue
		}
		call := param.Override[responses.ResponseComputerToolCallParam](json.RawMessage(calls[id]))
		call.CallID = id
		shot := responses.ResponseComputerToolCallOutputScreenshotParam{ImageURL: parts[0].OfInputImage.ImageURL}
		shot.SetExtraFields(map[string]any{"detail": "original"})
		items[pos] = responses.ResponseInputItemUnionParam{OfComputerCall: &call}
		items[i] = responses.ResponseInputItemUnionParam{OfComputerCallOutput: &responses.ResponseInputItemComputerCallOutputParam{CallID: id, Output: shot}}
	}
}

func hasToolResult(m Message) bool {
	for _, c := range m.Content {
		if c.ToolResult != nil {
			return true
		}
	}
	return false
}

func userToInput(m Message) []responses.ResponseInputItemUnionParam {
	var items []responses.ResponseInputItemUnionParam

	input := &responses.ResponseInputItemMessageParam{
		Role: string(m.Role),
	}

	for _, c := range m.Content {
		if c.Text != "" {
			input.Content = append(input.Content, responses.ResponseInputContentUnionParam{
				OfInputText: &responses.ResponseInputTextParam{Text: c.Text},
			})
		}

		if c.File != nil && c.File.Data != "" {
			input.Content = append(input.Content, responses.ResponseInputContentUnionParam{
				OfInputImage: &responses.ResponseInputImageParam{
					ImageURL: openai.String(c.File.Data),
					Detail:   responses.ResponseInputImageDetailAuto,
				},
			})
		}

		if c.ToolResult != nil && c.ToolResult.ID != "" {
			items = append(items, responses.ResponseInputItemUnionParam{
				OfFunctionCallOutput: &responses.ResponseInputItemFunctionCallOutputParam{
					CallID: openai.String(c.ToolResult.ID),
					Output: toolOutput(c.ToolResult),
				},
			})
		}
	}

	if len(input.Content) > 0 {
		items = append(items, responses.ResponseInputItemUnionParam{OfInputMessage: input})
	}

	return items
}

func assistantToInput(m Message) ([]responses.ResponseInputItemUnionParam, []responses.ResponseInputContentUnionParam) {
	var items []responses.ResponseInputItemUnionParam
	output := &responses.ResponseOutputMessageParam{Phase: responses.ResponseOutputMessagePhase(m.Phase)}

	// Reasoning items must precede the output they belong to on the wire.
	for _, c := range m.Content {
		if c.Reasoning != nil {
			if p := reasoningToInput(c.Reasoning); p != nil {
				items = append(items, responses.ResponseInputItemUnionParam{OfReasoning: p})
			}
		}
	}

	for _, c := range m.Content {
		if c.Text != "" {
			output.Content = append(output.Content, responses.ResponseOutputMessageContentUnionParam{
				OfOutputText: &responses.ResponseOutputTextParam{Text: c.Text},
			})
		}

		if c.Refusal != "" {
			output.Content = append(output.Content, responses.ResponseOutputMessageContentUnionParam{
				OfRefusal: &responses.ResponseOutputRefusalParam{Refusal: c.Refusal},
			})
		}
	}

	if len(output.Content) > 0 {
		items = append(items, responses.ResponseInputItemUnionParam{OfOutputMessage: output})
	}

	for _, c := range m.Content {
		if c.ToolCall != nil && c.ToolCall.ID != "" {
			items = append(items, responses.ResponseInputItemUnionParam{
				OfFunctionCall: &responses.ResponseFunctionToolCallParam{
					CallID:    c.ToolCall.ID,
					Name:      c.ToolCall.Name,
					Arguments: c.ToolCall.Args,
				},
			})
		}

		if c.ToolResult != nil && c.ToolResult.ID != "" {
			items = append(items, responses.ResponseInputItemUnionParam{
				OfFunctionCallOutput: &responses.ResponseInputItemFunctionCallOutputParam{
					CallID: openai.String(c.ToolResult.ID),
					Output: toolOutput(c.ToolResult),
				},
			})
		}
	}

	var images []responses.ResponseInputContentUnionParam
	for _, c := range m.Content {
		if c.File != nil && c.File.Data != "" {
			images = append(images, responses.ResponseInputContentUnionParam{
				OfInputImage: &responses.ResponseInputImageParam{
					ImageURL: openai.String(c.File.Data),
					Detail:   responses.ResponseInputImageDetailAuto,
				},
			})
		}
	}

	return items, images
}

// reasoningToInput replays a reasoning item only when its opaque payload can
// actually be used: the provider requires the original item ID plus encrypted
// content. Payloads from other models never reach this point — the agent loop
// purges them from the transcript when the session model changes.
func reasoningToInput(r *Reasoning) *responses.ResponseReasoningItemParam {
	if r == nil || r.Content == "" || r.ID == "" {
		return nil
	}

	p := &responses.ResponseReasoningItemParam{
		ID:               r.ID,
		EncryptedContent: openai.String(r.Content),
		Summary:          []responses.ResponseReasoningItemSummaryParam{},
	}

	if r.Summary != "" {
		p.Summary = []responses.ResponseReasoningItemSummaryParam{
			{Text: r.Summary},
		}
	}

	return p
}

func responseToUsage(r responses.Response) Usage {
	return Usage{
		InputTokens:              r.Usage.InputTokens,
		OutputTokens:             r.Usage.OutputTokens,
		ReasoningTokens:          r.Usage.OutputTokensDetails.ReasoningTokens,
		CacheReadInputTokens:     r.Usage.InputTokensDetails.CachedTokens,
		CacheCreationInputTokens: r.Usage.InputTokensDetails.CacheWriteTokens,
	}
}

func toMessages(items []responses.ResponseInputItemUnionParam) []Message {
	var messages []Message
	toolCallsByID := make(map[string]ToolCall)

	for _, item := range items {
		switch {
		case item.OfMessage != nil:
			if m, ok := fromEasyInput(item.OfMessage); ok {
				messages = append(messages, m)
			}

		case item.OfInputMessage != nil:
			if m, ok := fromInput(item.OfInputMessage); ok {
				messages = append(messages, m)
			}

		case item.OfOutputMessage != nil:
			if m, ok := fromOutput(item.OfOutputMessage); ok {
				messages = append(messages, m)
			}

		case item.OfFunctionCall != nil:
			tc := ToolCall{
				ID:   item.OfFunctionCall.CallID,
				Name: item.OfFunctionCall.Name,
				Args: item.OfFunctionCall.Arguments,
			}
			toolCallsByID[tc.ID] = tc
			messages = append(messages, Message{
				Role:    RoleAssistant,
				Content: []Content{{ToolCall: &tc}},
			})

		case item.OfComputerCall != nil:
			raw, err := json.Marshal(item.OfComputerCall)
			if err != nil {
				continue
			}
			tc := ToolCall{ID: item.OfComputerCall.CallID, Name: "computer", Kind: "computer", Args: string(raw)}
			toolCallsByID[tc.ID] = tc
			messages = append(messages, Message{Role: RoleAssistant, Content: []Content{{ToolCall: &tc}}})

		case item.OfComputerCallOutput != nil:
			output := item.OfComputerCallOutput
			if img, ok := tool.ParseImageDataURL(output.Output.ImageURL.Value); ok {
				tc := toolCallsByID[output.CallID]
				tr := ToolResult{ID: output.CallID, Name: "computer", Kind: "computer", Args: tc.Args, Content: tool.Content{{Image: img}}}
				messages = append(messages, Message{Role: RoleAssistant, Content: []Content{{ToolResult: &tr}}})
			}

		case item.OfFunctionCallOutput != nil:
			tc := toolCallsByID[item.OfFunctionCallOutput.CallID.Value]
			tr := ToolResult{
				ID:      item.OfFunctionCallOutput.CallID.Value,
				Name:    tc.Name,
				Args:    tc.Args,
				Content: fromToolOutput(item.OfFunctionCallOutput.Output),
			}
			messages = append(messages, Message{
				Role:    RoleAssistant,
				Content: []Content{{ToolResult: &tr}},
			})

		case item.OfReasoning != nil:
			if m, ok := fromReasoning(item.OfReasoning); ok {
				messages = append(messages, m)
			}
		}
	}

	return messages
}

func fromEasyInput(m *responses.EasyInputMessageParam) (Message, bool) {
	if m == nil {
		return Message{}, false
	}

	contents := inputContentToContents(m.Content.OfInputItemContentList)
	if text := m.Content.OfString.Value; text != "" {
		contents = append(contents, Content{Text: text})
	}

	if len(contents) == 0 {
		return Message{}, false
	}

	var role MessageRole
	switch m.Role {
	case responses.EasyInputMessageRoleAssistant:
		role = RoleAssistant
	case responses.EasyInputMessageRoleSystem, responses.EasyInputMessageRoleDeveloper:
		role = RoleSystem
	default:
		role = RoleUser
	}

	message := Message{Role: role, Content: contents}
	if role == RoleAssistant {
		message.Phase = MessagePhase(m.Phase)
	}
	return message, true
}

func fromInput(m *responses.ResponseInputItemMessageParam) (Message, bool) {
	if m == nil {
		return Message{}, false
	}

	contents := inputContentToContents(m.Content)
	if len(contents) == 0 {
		return Message{}, false
	}

	role := MessageRole(m.Role)
	switch m.Role {
	case string(responses.ResponseInputMessageItemRoleSystem), string(responses.ResponseInputMessageItemRoleDeveloper):
		role = RoleSystem
	case string(responses.ResponseInputMessageItemRoleUser):
		role = RoleUser
	}

	return Message{Role: role, Content: contents}, true
}

func fromOutput(m *responses.ResponseOutputMessageParam) (Message, bool) {
	if m == nil {
		return Message{}, false
	}

	var contents []Content
	for _, part := range m.Content {
		if text := part.OfOutputText; text != nil && text.Text != "" {
			contents = append(contents, Content{Text: text.Text, TextID: m.ID})
		}

		if refusal := part.OfRefusal; refusal != nil && refusal.Refusal != "" {
			contents = append(contents, Content{Refusal: refusal.Refusal, TextID: m.ID})
		}
	}

	if len(contents) == 0 {
		return Message{}, false
	}

	return Message{Role: RoleAssistant, Phase: MessagePhase(m.Phase), Content: contents}, true
}

func inputContentToContents(contentList responses.ResponseInputMessageContentListParam) []Content {
	var contents []Content

	for _, part := range contentList {
		if text := part.OfInputText; text != nil && text.Text != "" {
			contents = append(contents, Content{Text: text.Text})
		}

		if image := part.OfInputImage; image != nil && image.ImageURL.Value != "" {
			contents = append(contents, Content{File: &File{Data: image.ImageURL.Value}})
		}
	}

	return contents
}

func fromReasoning(r *responses.ResponseReasoningItemParam) (Message, bool) {
	if r == nil {
		return Message{}, false
	}

	c := Content{Reasoning: &Reasoning{ID: r.ID}}

	var parts []string
	for _, s := range r.Summary {
		if s.Text != "" {
			parts = append(parts, s.Text)
		}
	}
	c.Reasoning.Summary = strings.Join(parts, "\n\n")

	if r.EncryptedContent.Valid() {
		c.Reasoning.Content = r.EncryptedContent.Value
	}

	if c.Reasoning.Summary == "" && c.Reasoning.Content == "" {
		return Message{}, false
	}

	return Message{Role: RoleAssistant, Content: []Content{c}}, true
}

// toolOutput encodes a tool result for the wire. Plain text stays a string. A
// result with attachments becomes an ordered list of parts, so every image
// stays inside the call that produced it and keeps its place among the text.
func toolOutput(result *ToolResult) responses.ResponseInputItemFunctionCallOutputOutputUnionParam {
	content := result.Content
	detail := responses.ResponseInputImageContentDetailAuto
	if result.Name == "computer" {
		// Function compatibility mode uses the same screenshot coordinates.
		detail = responses.ResponseInputImageContentDetailOriginal
	}
	var parts responses.ResponseFunctionCallOutputItemListParam
	attached := false
	for _, block := range content {
		switch {
		case block.Image != nil && block.Image.Valid():
			attached = true
			parts = append(parts, responses.ResponseFunctionCallOutputItemUnionParam{
				OfInputImage: &responses.ResponseInputImageContentParam{
					ImageURL: openai.String(block.Image.DataURL()),
					Detail:   detail,
				},
			})
		case block.Text != nil && *block.Text != "":
			parts = append(parts, responses.ResponseFunctionCallOutputItemUnionParam{
				OfInputText: &responses.ResponseInputTextContentParam{Text: *block.Text},
			})
		}
	}
	if !attached {
		return responses.ResponseInputItemFunctionCallOutputOutputUnionParam{OfString: openai.String(content.Text())}
	}
	return responses.ResponseInputItemFunctionCallOutputOutputUnionParam{OfResponseFunctionCallOutputItemArray: parts}
}

func fromToolOutput(output responses.ResponseInputItemFunctionCallOutputOutputUnionParam) tool.Content {
	if len(output.OfResponseFunctionCallOutputItemArray) == 0 {
		return tool.TextContent(output.OfString.Value)
	}
	var content tool.Content
	for _, part := range output.OfResponseFunctionCallOutputItemArray {
		switch {
		case part.OfInputText != nil:
			content = append(content, tool.TextBlock(part.OfInputText.Text))
		case part.OfInputImage != nil:
			if img, ok := tool.ParseImageDataURL(part.OfInputImage.ImageURL.Value); ok {
				content = append(content, tool.ContentBlock{Image: img})
			}
		}
	}
	return content
}
