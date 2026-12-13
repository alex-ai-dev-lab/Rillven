package responsebridge

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service/openaicompat"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

const emitterContextKey = "responses_protocol_bridge_emitter"

type toolState struct {
	OutputIndex  int
	pendingBytes int
	ItemID       string
	CallID       string
	Name         string
	Arguments    strings.Builder
	Started      bool
}

type ResponsesStreamEmitter struct {
	Attempt        int
	ResponseID     string
	MessageID      string
	Model          string
	CreatedAt      int64
	Sequence       int
	Started        bool
	MessageStarted bool
	Text           strings.Builder
	Tools          map[int]*toolState
	ToolOrder      []int
	Usage          *dto.Usage
	FinishReason   string
	Completed      bool
	ToolMapping    openaicompat.ResponsesBridgeToolMapping

	// Chat tool indexes can be sparse. Responses indexes are dense, assigned once
	// on publication. A nil entry represents the single assistant text message.
	outputs      []*toolState
	messageIndex int
	callIDs      map[string]bool
	pendingBytes int
	pendingLimit int
	toolErr      error
}

func getEmitter(c *gin.Context, info *relaycommon.RelayInfo, chunk *dto.ChatCompletionsStreamResponse) *ResponsesStreamEmitter {
	attempt := 0
	if info != nil && info.Failover != nil {
		attempt = info.Failover.AttemptCount
	}
	if existing, ok := c.Get(emitterContextKey); ok {
		if emitter, ok := existing.(*ResponsesStreamEmitter); ok && emitter.Attempt == attempt {
			return emitter
		}
	}
	id := ""
	model := ""
	created := int64(0)
	if chunk != nil {
		id = chunk.Id
		model = chunk.Model
		created = chunk.Created
	}
	if id == "" {
		id = helper.GetResponseID(c)
	}
	responseID := id
	if !strings.HasPrefix(responseID, "resp_") {
		responseID = "resp_" + strings.TrimPrefix(responseID, "chatcmpl-")
	}
	if model == "" && info != nil {
		if info.ChannelMeta != nil {
			model = info.UpstreamModelName
		}
		if model == "" {
			model = info.OriginModelName
		}
	}
	if created == 0 {
		created = common.GetTimestamp()
	}
	emitter := &ResponsesStreamEmitter{
		Attempt:     attempt,
		ResponseID:  responseID,
		MessageID:   "msg_" + strings.TrimPrefix(responseID, "resp_"),
		Model:       model,
		CreatedAt:   created,
		Tools:       make(map[int]*toolState),
		ToolMapping: openaicompat.GetResponsesBridgeToolMapping(c),
	}
	c.Set(emitterContextKey, emitter)
	return emitter
}

func EmitChatChunk(c *gin.Context, info *relaycommon.RelayInfo, chunk *dto.ChatCompletionsStreamResponse) error {
	if c == nil || chunk == nil {
		return nil
	}
	emitter := getEmitter(c, info, chunk)
	if emitter.Completed {
		return nil
	}
	if emitter.toolErr != nil {
		return emitter.toolErr
	}
	if err := emitter.start(c); err != nil {
		return err
	}
	if chunk.Model != "" {
		emitter.Model = chunk.Model
	}
	if chunk.Usage != nil {
		copyUsage := *chunk.Usage
		emitter.Usage = &copyUsage
	}
	for _, choice := range chunk.Choices {
		text := choice.Delta.GetContentString()
		if text != "" {
			if err := emitter.ensureMessage(c); err != nil {
				return err
			}
			emitter.Text.WriteString(text)
			if err := emitter.send(c, "response.output_text.delta", map[string]any{
				"item_id": emitter.MessageID, "output_index": emitter.messageIndex, "content_index": 0, "delta": text,
			}); err != nil {
				return err
			}
		}
		for _, tool := range choice.Delta.ToolCalls {
			if err := emitter.emitTool(c, info, tool); err != nil {
				emitter.toolErr = err
				return err
			}
		}
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			emitter.FinishReason = *choice.FinishReason
		}
	}
	return nil
}

func (e *ResponsesStreamEmitter) emitTool(c *gin.Context, info *relaycommon.RelayInfo, tool dto.ToolCallResponse) error {
	index := 0
	if tool.Index != nil {
		index = *tool.Index
	}
	state := e.Tools[index]
	if state == nil {
		state = &toolState{}
		e.Tools[index] = state
		e.ToolOrder = append(e.ToolOrder, index)
	}
	if tool.ID != "" {
		if strings.TrimSpace(tool.ID) == "" || state.CallID != "" && state.CallID != tool.ID {
			return fmt.Errorf("invalid or conflicting chat tool call ID")
		}
		state.CallID = tool.ID
	}
	if tool.Function.Name != "" {
		if strings.TrimSpace(tool.Function.Name) == "" || state.Name != "" && state.Name != tool.Function.Name {
			return fmt.Errorf("invalid or conflicting chat tool name")
		}
		state.Name = tool.Function.Name
	}
	delta := tool.Function.Arguments
	if !state.Started {
		// Some providers send arguments first. Charge only unresolved tools to
		// a shared per-attempt budget, including a reserve for empty fragments.
		e.pendingBytes -= state.pendingBytes
		state.pendingBytes = 0
		if state.CallID == "" || state.Name == "" {
			if e.pendingLimit == 0 {
				e.pendingLimit = operation_setting.GetConversationRecoverySetting().MaxBufferBytes
				if info != nil && info.Conversation != nil {
					e.pendingLimit, _ = info.Conversation.BufferLimits()
				}
			}
			const pendingToolOverhead = 128
			state.pendingBytes = pendingToolOverhead + len(state.CallID) + len(state.Name) + state.Arguments.Len() + len(delta)
			if state.pendingBytes > e.pendingLimit-e.pendingBytes {
				return types.NewResponseBufferUnavailable()
			}
			e.pendingBytes += state.pendingBytes
			state.Arguments.WriteString(delta)
			return nil
		}
		if e.callIDs[state.CallID] {
			return fmt.Errorf("duplicate chat tool call ID")
		}
		if e.callIDs == nil {
			e.callIDs = make(map[string]bool)
		}
		e.callIDs[state.CallID] = true
	}
	state.Arguments.WriteString(delta)
	return e.publishTool(c, state, delta)
}

func (e *ResponsesStreamEmitter) publishTool(c *gin.Context, state *toolState, delta string) error {
	if !state.Started {
		state.ItemID = "fc_" + state.CallID
		state.OutputIndex = len(e.outputs)
		e.outputs = append(e.outputs, state)
		state.Started = true
		if err := e.send(c, "response.output_item.added", map[string]any{
			"output_index": state.OutputIndex, "item": e.toolItem(state, "in_progress"),
		}); err != nil {
			return err
		}
		// Deliver the pending prefix and the current fragment exactly once.
		delta = state.Arguments.String()
	}
	if delta == "" {
		return nil
	}
	return e.send(c, "response.function_call_arguments.delta", map[string]any{
		"item_id": state.ItemID, "output_index": state.OutputIndex, "delta": delta,
	})
}

// Only a credible terminal may synthesize IDs missing from a provider.
// Check every remaining identity before publishing any of these tools.
func (e *ResponsesStreamEmitter) flushPendingTools(c *gin.Context) error {
	if e.pendingBytes == 0 {
		return nil
	}
	for _, index := range e.ToolOrder {
		state := e.Tools[index]
		if state.Started {
			continue
		}
		if state.Name == "" {
			return fmt.Errorf("missing chat tool name")
		}
		state.CallID = fmt.Sprintf("call_%d", index)
		if e.callIDs[state.CallID] {
			return fmt.Errorf("duplicate chat tool call ID")
		}
	}
	for _, index := range e.ToolOrder {
		state := e.Tools[index]
		if !state.Started {
			if err := e.publishTool(c, state, ""); err != nil {
				return err
			}
			e.pendingBytes -= state.pendingBytes
			state.pendingBytes = 0
		}
	}
	return nil
}

// Do not manufacture a successful Responses terminal from an interrupted
// Chat stream. Other adapters and synthetic JSON have their own framing.
func chatStreamEnded(info *relaycommon.RelayInfo, finish string) bool {
	if info == nil || !info.IsStream || info.StreamStatus == nil ||
		info.RelayMode != relayconstant.RelayModeChatCompletions || info.RelayFormat != types.RelayFormatOpenAIResponses {
		return true
	}
	switch info.GetFinalRequestRelayFormat() {
	case types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses:
	default:
		return true
	}
	out := info.StreamStatus.Outcome()
	// The scanner may have read [DONE] before a handler rejected a frame.
	if out.SemanticEnd == relaycommon.StreamSemanticFailed || out.Code == relaycommon.StreamAttemptFailed {
		return false
	}
	switch out.TransportEnd {
	case relaycommon.StreamEndReasonDone:
		return true
	case relaycommon.StreamEndReasonEOF:
		return strings.TrimSpace(finish) != ""
	case relaycommon.StreamEndReasonNone:
		return out.RawFrameCount == 0
	default:
		return false
	}
}

func CompleteChatStream(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage, finishReason string) error {
	emitter := getEmitter(c, info, nil)
	if emitter.Completed {
		return nil
	}
	if finishReason == "" {
		finishReason = emitter.FinishReason
	}
	if !chatStreamEnded(info, finishReason) {
		return fmt.Errorf("chat stream ended without a valid terminal")
	}
	return emitter.complete(c, usage, finishReason)
}

func (emitter *ResponsesStreamEmitter) complete(c *gin.Context, usage *dto.Usage, finishReason string) error {
	if emitter.Completed || emitter.toolErr != nil {
		return emitter.toolErr
	}
	if usage != nil {
		copyUsage := *usage
		emitter.Usage = &copyUsage
	}
	if finishReason != "" {
		emitter.FinishReason = finishReason
	}
	eventType := "response.completed"
	status := "completed"
	incompleteReason := ""
	if emitter.FinishReason == constant.FinishReasonLength {
		eventType = "response.incomplete"
		status = "incomplete"
		incompleteReason = "max_output_tokens"
	} else if emitter.FinishReason == constant.FinishReasonContentFilter {
		eventType = "response.incomplete"
		status = "incomplete"
		incompleteReason = "content_filter"
	}
	if err := emitter.start(c); err != nil {
		return err
	}
	if err := emitter.flushPendingTools(c); err != nil {
		emitter.toolErr = err
		return err
	}
	for index, state := range emitter.outputs {
		var item map[string]any
		if state == nil {
			text := emitter.Text.String()
			if err := emitter.send(c, "response.output_text.done", map[string]any{"item_id": emitter.MessageID, "output_index": index, "content_index": 0, "text": text}); err != nil {
				return err
			}
			if err := emitter.send(c, "response.content_part.done", map[string]any{"item_id": emitter.MessageID, "output_index": index, "content_index": 0, "part": map[string]any{"type": "output_text", "text": text, "annotations": []any{}}}); err != nil {
				return err
			}
			item = emitter.messageItem(status)
		} else {
			if err := emitter.send(c, "response.function_call_arguments.done", map[string]any{"item_id": state.ItemID, "output_index": index, "arguments": state.Arguments.String()}); err != nil {
				return err
			}
			item = emitter.toolItem(state, status)
		}
		if err := emitter.send(c, "response.output_item.done", map[string]any{"output_index": index, "item": item}); err != nil {
			return err
		}
	}
	response, err := emitter.responseObject(status)
	if err != nil {
		return err
	}
	statusRaw, _ := common.Marshal(status)
	response.Status = statusRaw
	if incompleteReason != "" {
		response.IncompleteDetails = &dto.IncompleteDetails{Reasoning: incompleteReason}
	}
	if err := emitter.send(c, eventType, map[string]any{"response": response}); err != nil {
		return err
	}
	emitter.Completed = true
	return nil
}

func EmitChatResponseAsStream(c *gin.Context, info *relaycommon.RelayInfo, response *dto.OpenAITextResponse) error {
	if response == nil {
		return fmt.Errorf("chat response is nil")
	}
	created := int64(0)
	switch value := response.Created.(type) {
	case int64:
		created = value
	case int:
		created = int64(value)
	case float64:
		created = int64(value)
	}
	chunk := &dto.ChatCompletionsStreamResponse{Id: response.Id, Model: response.Model, Created: created, Usage: &response.Usage}
	for _, choice := range response.Choices {
		streamChoice := dto.ChatCompletionsStreamResponseChoice{Index: choice.Index, Delta: dto.ChatCompletionsStreamResponseChoiceDelta{Role: "assistant"}}
		streamChoice.Delta.SetContentString(choice.Message.StringContent())
		for _, tool := range choice.Message.ParseToolCalls() {
			index := len(streamChoice.Delta.ToolCalls)
			streamChoice.Delta.ToolCalls = append(streamChoice.Delta.ToolCalls, dto.ToolCallResponse{Index: &index, ID: tool.ID, Type: tool.Type, Function: dto.FunctionResponse{Name: tool.Function.Name, Arguments: tool.Function.Arguments}})
		}
		finish := choice.FinishReason
		streamChoice.FinishReason = &finish
		chunk.Choices = append(chunk.Choices, streamChoice)
	}
	if err := EmitChatChunk(c, info, chunk); err != nil {
		return err
	}
	finishReason := ""
	if len(response.Choices) > 0 {
		finishReason = response.Choices[0].FinishReason
	}
	return getEmitter(c, info, chunk).complete(c, &response.Usage, finishReason)
}

func (e *ResponsesStreamEmitter) start(c *gin.Context) error {
	if e.Started {
		return nil
	}
	helper.SetEventStreamHeaders(c)
	response, err := e.responseObject("in_progress")
	if err != nil {
		return err
	}
	status, _ := common.Marshal("in_progress")
	response.Status = status
	if err := e.send(c, "response.created", map[string]any{"response": response}); err != nil {
		return err
	}
	if err := e.send(c, "response.in_progress", map[string]any{"response": response}); err != nil {
		return err
	}
	e.Started = true
	return nil
}

func (e *ResponsesStreamEmitter) ensureMessage(c *gin.Context) error {
	if e.MessageStarted {
		return nil
	}
	e.MessageStarted = true
	e.messageIndex = len(e.outputs)
	e.outputs = append(e.outputs, nil)
	if err := e.send(c, "response.output_item.added", map[string]any{"output_index": e.messageIndex, "item": e.messageItem("in_progress")}); err != nil {
		return err
	}
	return e.send(c, "response.content_part.added", map[string]any{"item_id": e.MessageID, "output_index": e.messageIndex, "content_index": 0, "part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}}})
}

func (e *ResponsesStreamEmitter) messageItem(status string) map[string]any {
	content := []any{}
	if status != "in_progress" {
		content = append(content, map[string]any{"type": "output_text", "text": e.Text.String(), "annotations": []any{}})
	}
	return map[string]any{"type": "message", "id": e.MessageID, "status": status, "role": "assistant", "content": content}
}

func (e *ResponsesStreamEmitter) toolItem(state *toolState, status string) map[string]any {
	arguments := ""
	if status != "in_progress" {
		arguments = state.Arguments.String()
	}
	item := map[string]any{"type": "function_call", "id": state.ItemID, "status": status, "call_id": state.CallID, "name": state.Name, "arguments": arguments}
	if original, ok := e.ToolMapping.NamespaceTools[state.Name]; ok {
		item["name"] = original.Name
		item["namespace"] = original.Namespace
	}
	return item
}

func (e *ResponsesStreamEmitter) responseObject(status string) (*dto.OpenAIResponsesResponse, error) {
	// Use the shared envelope/usage conversion, but preserve the actual stream
	// identities and publication order rather than regenerating one Chat choice.
	chat := &dto.OpenAITextResponse{Id: e.ResponseID, Created: e.CreatedAt, Model: e.Model}
	if e.Usage != nil {
		chat.Usage = *e.Usage
	}
	response, err := openaicompat.ChatResponseToResponses(chat)
	if err != nil {
		return nil, err
	}
	if len(e.outputs) > 0 {
		response.Output = make([]dto.ResponsesOutput, 0, len(e.outputs))
	}
	for _, state := range e.outputs {
		if state == nil {
			response.Output = append(response.Output, dto.ResponsesOutput{
				Type: "message", ID: e.MessageID, Role: "assistant", Status: status,
				Content: []dto.ResponsesOutputContent{{Type: "output_text", Text: e.Text.String()}},
			})
			continue
		}
		arguments, err := common.Marshal(state.Arguments.String())
		if err != nil {
			return nil, err
		}
		response.Output = append(response.Output, dto.ResponsesOutput{
			Type: "function_call", ID: state.ItemID, CallId: state.CallID,
			Name: state.Name, Status: status, Arguments: arguments,
		})
	}
	openaicompat.RestoreResponsesBridgeOutput(response, e.ToolMapping)
	return response, nil
}

func (e *ResponsesStreamEmitter) send(c *gin.Context, eventType string, fields map[string]any) error {
	payload := make(map[string]any, len(fields)+2)
	for key, value := range fields {
		payload[key] = value
	}
	payload["type"] = eventType
	payload["sequence_number"] = e.Sequence
	e.Sequence++
	data, err := common.Marshal(payload)
	if err != nil {
		return err
	}
	return helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: eventType}, string(data))
}
