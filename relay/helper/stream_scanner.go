package helper

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/compat/ssepool"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	InitialScannerBufferSize    = 64 << 10
	DefaultMaxScannerBufferSize = 64 << 20
	DefaultPingInterval         = 10 * time.Second
	streamWriteTimeout          = 30 * time.Second
)

func getScannerBufferSize() int {
	if constant.StreamScannerMaxBufferMB > 0 {
		return constant.StreamScannerMaxBufferMB << 20
	}
	return DefaultMaxScannerBufferSize
}

func NewStreamScanner(reader io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, InitialScannerBufferSize), getScannerBufferSize())
	return scanner
}

// ParseSSEField accepts both the canonical "field: value" form and the
// compact "field:value" form allowed by the SSE specification.
func ParseSSEField(line, field string) (string, bool) {
	prefix := field + ":"
	if !strings.HasPrefix(line, prefix) {
		return "", false
	}
	value := strings.TrimPrefix(line, prefix)
	if strings.HasPrefix(value, " ") {
		value = value[1:]
	}
	return strings.TrimSpace(value), true
}

func applySSEEventTypeFallback(data, eventType string) string {
	eventType = strings.TrimSpace(eventType)
	if eventType == "" || !gjson.Valid(data) || strings.TrimSpace(gjson.Get(data, "type").String()) != "" {
		return data
	}
	updated, err := sjson.Set(data, "type", eventType)
	if err != nil {
		return data
	}
	return updated
}

// ExtendWriteDeadline prevents one slow client write from blocking stream
// cleanup forever. Writers without deadline support are ignored.
func ExtendWriteDeadline(c *gin.Context) {
	if c == nil || c.Writer == nil {
		return
	}
	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(streamWriteTimeout))
}

// streamIdleReader times only reads from the upstream. The separate first
// semantic timer governs the stream until the handler sees its first output.
type streamIdleReader struct {
	reader  io.Reader
	timeout time.Duration
	expired chan struct{}

	mu       sync.Mutex
	timer    *time.Timer
	deadline time.Time
	enabled  bool
	reading  bool
	stopped  bool
}

func (r *streamIdleReader) armLocked() {
	r.deadline = time.Now().Add(r.timeout)
	if r.timer != nil {
		r.timer.Reset(r.timeout)
		return
	}
	r.timer = time.AfterFunc(r.timeout, r.expire)
}

func (r *streamIdleReader) expire() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped || !r.reading {
		return
	}
	// A callback queued before a newer read started has the old deadline.
	if remaining := time.Until(r.deadline); remaining > 0 {
		r.timer.Reset(remaining)
		return
	}
	r.stopped = true
	close(r.expired)
}

func (r *streamIdleReader) enable() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enabled = true
	if r.reading && !r.stopped {
		r.armLocked()
	}
}

func (r *streamIdleReader) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopped = true
	if r.timer != nil {
		r.timer.Stop()
	}
}

func (r *streamIdleReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return r.reader.Read(p)
	}
	r.mu.Lock()
	if !r.reading {
		r.reading = true
		if r.enabled && !r.stopped {
			r.armLocked()
		}
	}
	r.mu.Unlock()
	n, err := r.reader.Read(p)
	if n == 0 && err == nil {
		// An empty read is still waiting for data and must not renew the deadline.
		return n, err
	}
	r.mu.Lock()
	r.reading = false
	if r.timer != nil {
		r.timer.Stop()
	}
	r.mu.Unlock()
	return n, err
}

func StreamScannerHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo, dataHandler func(data string, sr *StreamResult)) {
	if c == nil || resp == nil || resp.Body == nil || info == nil || dataHandler == nil {
		return
	}

	info.StreamStatus = relaycommon.NewStreamStatusFromExisting(info.StreamStatus)
	c.Set(streamStatusContextKey, info.StreamStatus)
	streamingTimeout := time.Duration(constant.StreamingTimeout) * time.Second
	if streamingTimeout <= 0 {
		streamingTimeout = 30 * time.Second
	}
	if info.FirstSemanticTimeoutSeconds <= 0 {
		info.FirstSemanticTimeoutSeconds = common.GetRelayFirstByteTimeout()
	}
	firstByteTimeout := time.Duration(info.FirstSemanticTimeoutSeconds) * time.Second
	if firstByteTimeout <= 0 {
		firstByteTimeout = 15 * time.Second
	}

	ctx, cancel := context.WithCancel(context.Background())
	abortCh := make(chan struct{})
	handlerDone := make(chan struct{})
	dataChan := make(chan string, 10)
	upstream := &streamIdleReader{reader: resp.Body, timeout: streamingTimeout, expired: make(chan struct{})}
	firstByteTimer := time.NewTimer(firstByteTimeout)
	var pingTicker *time.Ticker
	var writeMutex sync.Mutex
	var wg sync.WaitGroup
	var cleanupOnce sync.Once
	var abortOnce sync.Once
	var firstResponseObserved atomic.Bool
	recordContextEnd := func() {
		if errors.Is(context.Cause(c.Request.Context()), errFirstSemanticTimeout) {
			info.StreamStatus.SetTransportEnd(relaycommon.StreamEndReasonFirstSemanticTimeout, errFirstSemanticTimeout)
		} else {
			info.StreamStatus.SetTransportEnd(relaycommon.StreamEndReasonClientGone, c.Request.Context().Err())
		}
	}
	pooledBuf := ssepool.Get()
	scanner := bufio.NewScanner(upstream)
	scanner.Buffer(pooledBuf[:], getScannerBufferSize())
	scanner.Split(bufio.ScanLines)

	abort := func() {
		abortOnce.Do(func() { close(abortCh) })
	}
	cleanup := func() {
		cleanupOnce.Do(func() {
			cancel()
			abort()
			upstream.stop()
			_ = resp.Body.Close()
			if !firstByteTimer.Stop() {
				select {
				case <-firstByteTimer.C:
				default:
				}
			}
			if pingTicker != nil {
				pingTicker.Stop()
			}
			wg.Wait()
			ssepool.Put(pooledBuf)
		})
	}
	defer cleanup()

	generalSettings := operation_setting.GetGeneralSetting()
	pingEnabled := generalSettings.PingIntervalEnabled && !info.DisablePing
	pingInterval := time.Duration(generalSettings.PingIntervalSeconds) * time.Second
	if pingInterval <= 0 {
		pingInterval = DefaultPingInterval
	}
	if pingEnabled {
		pingTicker = time.NewTicker(pingInterval)
	}

	logger.LogDebug(c, "streaming timeout seconds: %d", int64(streamingTimeout.Seconds()))
	logger.LogDebug(c, "首语义输出超时秒数: %d", int64(firstByteTimeout.Seconds()))
	logger.LogDebug(c, "ping interval seconds: %d", int64(pingInterval.Seconds()))
	SetEventStreamHeaders(c)
	ctx = context.WithValue(ctx, "stop_chan", abortCh)

	if pingTicker != nil {
		wg.Add(1)
		gopool.Go(func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					err := fmt.Errorf("ping panic: %v", recovered)
					logger.LogError(c, err.Error())
					info.StreamStatus.SetTransportEnd(relaycommon.StreamEndReasonPanic, err)
					abort()
				}
				logger.LogDebug(c, "ping goroutine exited")
				wg.Done()
			}()

			maxDuration := time.NewTimer(30 * time.Minute)
			defer maxDuration.Stop()
			for {
				select {
				case <-pingTicker.C:
					if !info.StreamStatus.IsClientCommitted() {
						continue
					}
					writeMutex.Lock()
					ExtendWriteDeadline(c)
					err := PingData(c)
					writeMutex.Unlock()
					if err != nil {
						info.StreamStatus.SetTransportEnd(relaycommon.StreamEndReasonPingFail, err)
						abort()
						return
					}
				case <-ctx.Done():
					return
				case <-abortCh:
					return
				case <-c.Request.Context().Done():
					return
				case <-maxDuration.C:
					err := fmt.Errorf("ping goroutine max duration reached")
					info.StreamStatus.SetTransportEnd(relaycommon.StreamEndReasonPingFail, err)
					abort()
					return
				}
			}
		})
	}

	wg.Add(1)
	gopool.Go(func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				err := fmt.Errorf("handler panic: %v", recovered)
				logger.LogError(c, err.Error())
				info.StreamStatus.SetTransportEnd(relaycommon.StreamEndReasonPanic, err)
				abort()
			}
			close(handlerDone)
			wg.Done()
		}()

		sr := newStreamResult(info.StreamStatus)
		for {
			select {
			case <-abortCh:
				return
			case data, ok := <-dataChan:
				if !ok {
					return
				}
				sr.reset()
				if _, staged := c.Writer.(*streamStagingWriter); staged && !gjson.Valid(data) {
					sr.Invalid(fmt.Errorf("malformed upstream SSE"))
					sr.Stop(fmt.Errorf("malformed upstream SSE"))
					abort()
					return
				}
				writeMutex.Lock()
				ExtendWriteDeadline(c)
				info.ObserveResponseModelJSON(data)
				dataHandler(data, sr)
				writeMutex.Unlock()
				var semantic bool
				if staged, ok := c.Writer.(*streamStagingWriter); ok {
					semantic = staged.state.Load() == 1
				} else {
					semantic = relaycommon.ClassifyStreamPayload(data).Semantic
				}
				if semantic && firstResponseObserved.CompareAndSwap(false, true) {
					firstByteTimer.Stop()
					upstream.enable()
					info.SetFirstResponseTime()
				}
				if sr.IsStopped() {
					abort()
					return
				}
			}
		}
	})

	wg.Add(1)
	common.RelayCtxGo(ctx, func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				err := fmt.Errorf("scanner panic: %v", recovered)
				logger.LogError(c, err.Error())
				info.StreamStatus.SetTransportEnd(relaycommon.StreamEndReasonPanic, err)
				abort()
			}
			close(dataChan)
			logger.LogDebug(c, "scanner goroutine exited")
			wg.Done()
		}()

		frames := newSSEScanner(scanner, func(line string) bool {
			select {
			case <-abortCh:
				return false
			case <-ctx.Done():
				return false
			case <-c.Request.Context().Done():
				recordContextEnd()
				abort()
				return false
			default:
			}
			logger.LogDebug(c, "stream scanner line received (%d bytes)", len(line))
			return true
		})
		for frames.Scan() {
			data := frames.Text()
			if data == "[DONE]" {
				info.StreamStatus.SetTransportEnd(relaycommon.StreamEndReasonDone, nil)
				return
			}
			info.StreamStatus.ObserveRawFrame()
			info.ReceivedResponseCount++
			select {
			case dataChan <- data:
			case <-abortCh:
				return
			case <-ctx.Done():
				return
			case <-c.Request.Context().Done():
				recordContextEnd()
				abort()
				return
			}
		}

		if err := frames.Err(); err != nil && err != io.EOF {
			if ctx.Err() != nil {
				return
			}
			select {
			case <-abortCh:
				return
			default:
			}
			if c.Request.Context().Err() == nil {
				logger.LogError(c, "scanner error: "+err.Error())
				info.StreamStatus.SetTransportEnd(relaycommon.StreamEndReasonScannerErr, err)
			}
			return
		}
		info.StreamStatus.SetTransportEnd(relaycommon.StreamEndReasonEOF, nil)
	})

	for {
		select {
		case <-handlerDone:
		case <-abortCh:
		case <-upstream.expired:
			info.StreamStatus.SetTransportEnd(relaycommon.StreamEndReasonTimeout, nil)
		case <-firstByteTimer.C:
			if firstResponseObserved.Load() {
				continue
			} else {
				info.StreamStatus.SetTransportEnd(relaycommon.StreamEndReasonFirstByteTimeout, nil)
			}
		case <-c.Request.Context().Done():
			recordContextEnd()
		}
		break
	}

	cleanup()
	info.StreamStatus.Finalize()
	if info.StreamStatus.IsNormalEnd() && !info.StreamStatus.HasErrors() {
		logger.LogInfo(c, fmt.Sprintf("stream ended: %s", info.StreamStatus.Summary()))
	} else {
		logger.LogError(c, fmt.Sprintf("stream ended: %s, received=%d", info.StreamStatus.Summary(), info.ReceivedResponseCount))
	}
}
