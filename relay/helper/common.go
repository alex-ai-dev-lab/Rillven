package helper

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const (
	eventStreamMediaType       = "text/event-stream"
	streamStatusContextKey     = "relay_stream_status"
	streamWriteMutexContextKey = "relay_stream_write_mutex"
)

var streamWriteMutexInit sync.Mutex

func getStreamWriteMutex(c *gin.Context) *sync.Mutex {
	if c == nil {
		return nil
	}
	if value, ok := c.Get(streamWriteMutexContextKey); ok {
		if mutex, ok := value.(*sync.Mutex); ok && mutex != nil {
			return mutex
		}
	}
	streamWriteMutexInit.Lock()
	defer streamWriteMutexInit.Unlock()
	if value, ok := c.Get(streamWriteMutexContextKey); ok {
		if mutex, ok := value.(*sync.Mutex); ok && mutex != nil {
			return mutex
		}
	}
	mutex := &sync.Mutex{}
	c.Set(streamWriteMutexContextKey, mutex)
	return mutex
}

func FlushWriter(c *gin.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("flush panic recovered: %v", r)
		}
	}()

	if c == nil || c.Writer == nil {
		return nil
	}

	if requestContextDone(c) {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	if err := http.NewResponseController(c.Writer).Flush(); err != nil {
		return fmt.Errorf("flush stream data failed: %w", err)
	}
	return nil
}

func requestContextDone(c *gin.Context) bool {
	return c != nil && c.Request != nil && c.Request.Context().Err() != nil
}

// IsEventStreamContentType recognizes the SSE media type with optional MIME parameters.
func IsEventStreamContentType(contentType string) bool {
	if contentType == eventStreamMediaType {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && mediaType == eventStreamMediaType
}

func SetEventStreamHeaders(c *gin.Context) {
	// 检查是否已经设置过头部
	if c.GetBool("event_stream_headers_set") {
		return
	}

	// 设置标志，表示头部已经设置过
	c.Set("event_stream_headers_set", true)

	c.Writer.Header().Set("Content-Type", eventStreamMediaType)
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("Transfer-Encoding", "chunked")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
}

func ClaudeData(c *gin.Context, resp dto.ClaudeResponse) error {
	if requestContextDone(c) {
		return nil
	}
	jsonData, err := common.Marshal(resp)
	mutex := getStreamWriteMutex(c)
	mutex.Lock()
	defer mutex.Unlock()
	if err != nil {
		common.SysError("error marshalling stream response: " + err.Error())
	} else {
		c.Render(-1, common.CustomEvent{Data: fmt.Sprintf("event: %s\n", resp.Type)})
		c.Render(-1, common.CustomEvent{Data: "data: " + string(jsonData)})
	}
	_ = FlushWriter(c)
	return nil
}

func ClaudeChunkData(c *gin.Context, resp dto.ClaudeResponse, data string) {
	if requestContextDone(c) {
		return
	}
	mutex := getStreamWriteMutex(c)
	mutex.Lock()
	defer mutex.Unlock()
	c.Render(-1, common.CustomEvent{Data: fmt.Sprintf("event: %s\n", resp.Type)})
	c.Render(-1, common.CustomEvent{Data: fmt.Sprintf("data: %s\n", data)})
	_ = FlushWriter(c)
}

func ResponseChunkData(c *gin.Context, resp dto.ResponsesStreamResponse, data string) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}
	if requestContextDone(c) {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}
	payload := fmt.Sprintf("event: %s\ndata: %s\n\n", resp.Type, data)
	return writeBusinessStreamData(c, payload)
}

func StringData(c *gin.Context, str string) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}

	if requestContextDone(c) {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	return writeBusinessStreamData(c, "data: "+str+"\n\n")
}

func writeBusinessStreamData(c *gin.Context, payload string) error {
	mutex := getStreamWriteMutex(c)
	mutex.Lock()
	defer mutex.Unlock()
	written, err := c.Writer.Write([]byte(payload))
	visible := true
	if buffered, ok := c.Writer.(interface{ ClientResponseWritten() bool }); ok {
		visible = buffered.ClientResponseWritten()
	}
	if written > 0 && visible {
		markBusinessStreamCommitted(c)
	}
	if err != nil {
		return fmt.Errorf("write stream data failed: %w", err)
	}
	if written != len(payload) {
		return fmt.Errorf("write stream data failed: %w", io.ErrShortWrite)
	}
	if err := FlushWriter(c); err != nil {
		return err
	}
	if value, ok := c.Get(streamStatusContextKey); ok && c.Writer.Written() {
		if status, ok := value.(*relaycommon.StreamStatus); ok && status != nil {
			status.MarkForwarded()
		}
	}
	return nil
}

func markBusinessStreamCommitted(c *gin.Context) {
	if c == nil {
		return
	}
	if value, ok := c.Get(streamStatusContextKey); ok {
		if status, ok := value.(*relaycommon.StreamStatus); ok && status != nil {
			status.MarkClientCommitted()
		}
	}
}

func PingData(c *gin.Context) error {
	if c == nil || c.Writer == nil {
		return errors.New("context or writer is nil")
	}

	if requestContextDone(c) {
		return fmt.Errorf("request context done: %w", c.Request.Context().Err())
	}

	mutex := getStreamWriteMutex(c)
	mutex.Lock()
	defer mutex.Unlock()
	if _, err := c.Writer.Write([]byte(": PING\n\n")); err != nil {
		return fmt.Errorf("write ping data failed: %w", err)
	}
	return FlushWriter(c)
}

func ObjectData(c *gin.Context, object interface{}) error {
	if object == nil {
		return errors.New("object is nil")
	}
	jsonData, err := common.Marshal(object)
	if err != nil {
		return fmt.Errorf("error marshalling object: %w", err)
	}
	return StringData(c, string(jsonData))
}

func Done(c *gin.Context) {
	_ = StringData(c, "[DONE]")
}

func WssString(c *gin.Context, ws *websocket.Conn, str string) error {
	if ws == nil {
		logger.LogError(c, "websocket connection is nil")
		return errors.New("websocket connection is nil")
	}
	//common.LogInfo(c, fmt.Sprintf("sending message: %s", str))
	return ws.WriteMessage(1, []byte(str))
}

func WssObject(c *gin.Context, ws *websocket.Conn, object interface{}) error {
	jsonData, err := common.Marshal(object)
	if err != nil {
		return fmt.Errorf("error marshalling object: %w", err)
	}
	if ws == nil {
		logger.LogError(c, "websocket connection is nil")
		return errors.New("websocket connection is nil")
	}
	//common.LogInfo(c, fmt.Sprintf("sending message: %s", jsonData))
	return ws.WriteMessage(1, jsonData)
}

func WssError(c *gin.Context, ws *websocket.Conn, openaiError types.OpenAIError) {
	if ws == nil {
		return
	}
	openaiError = types.PublicRelayError(types.WithOpenAIError(openaiError, 500)).ToOpenAIError()
	errorObj := &dto.RealtimeEvent{
		Type:    "error",
		EventId: GetLocalRealtimeID(c),
		Error:   &openaiError,
	}
	_ = WssObject(c, ws, errorObj)
}

func GetResponseID(c *gin.Context) string {
	logID := c.GetString(common.RequestIdKey)
	return fmt.Sprintf("chatcmpl-%s", logID)
}

func GetLocalRealtimeID(c *gin.Context) string {
	logID := c.GetString(common.RequestIdKey)
	return fmt.Sprintf("evt_%s", logID)
}

func GenerateStartEmptyResponse(id string, createAt int64, model string, systemFingerprint *string) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:                id,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: systemFingerprint,
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
					Role:    "assistant",
					Content: common.GetPointer(""),
				},
			},
		},
	}
}

func GenerateStopResponse(id string, createAt int64, model string, finishReason string) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:                id,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: nil,
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				FinishReason: &finishReason,
			},
		},
	}
}

func GenerateFinalUsageResponse(id string, createAt int64, model string, usage dto.Usage) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:                id,
		Object:            "chat.completion.chunk",
		Created:           createAt,
		Model:             model,
		SystemFingerprint: nil,
		Choices:           make([]dto.ChatCompletionsStreamResponseChoice, 0),
		Usage:             &usage,
	}
}
