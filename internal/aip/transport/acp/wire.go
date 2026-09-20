package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

const maxMessageBytes = 32 << 20

type requestHandler func(context.Context, json.RawMessage) (any, error)
type notificationHandler func(context.Context, json.RawMessage)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type inbound struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

type outbound struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcResult struct {
	value json.RawMessage
	err   error
}

type connection struct {
	reader io.Reader
	writer *json.Encoder
	write  sync.Mutex
	nextID atomic.Int64

	mu      sync.Mutex
	pending map[int64]chan rpcResult
	request map[string]requestHandler
	notify  map[string]notificationHandler
	wg      sync.WaitGroup
}

func newConnection(reader io.Reader, writer io.Writer) *connection {
	encoder := json.NewEncoder(writer)
	encoder.SetEscapeHTML(false)
	return &connection{
		reader: reader, writer: encoder, pending: map[int64]chan rpcResult{},
		request: map[string]requestHandler{}, notify: map[string]notificationHandler{},
	}
}

func (conn *connection) handle(method string, handler requestHandler) {
	conn.request[method] = handler
}

func (conn *connection) handleNotification(method string, handler notificationHandler) {
	conn.notify[method] = handler
}

func (conn *connection) serve(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	scanner := bufio.NewScanner(conn.reader)
	scanner.Buffer(make([]byte, 64<<10), maxMessageBytes)
	for scanner.Scan() {
		line := append([]byte(nil), scanner.Bytes()...)
		var frame inbound
		if err := json.Unmarshal(line, &frame); err != nil {
			conn.writeError(json.RawMessage("null"), -32700, "parse error")
			continue
		}
		if frame.Method == "" && len(frame.ID) != 0 {
			conn.resolve(frame)
			continue
		}
		if frame.Method == "" {
			conn.writeError(json.RawMessage("null"), -32600, "invalid request")
			continue
		}
		conn.wg.Add(1)
		go func(frame inbound) {
			defer conn.wg.Done()
			if len(frame.ID) == 0 {
				if handler := conn.notify[frame.Method]; handler != nil {
					handler(ctx, frame.Params)
				}
				return
			}
			handler := conn.request[frame.Method]
			if handler == nil {
				conn.writeError(frame.ID, -32601, "method not found: "+frame.Method)
				return
			}
			result, err := handler(ctx, frame.Params)
			if err != nil {
				conn.writeError(frame.ID, -32603, err.Error())
				return
			}
			raw, err := json.Marshal(result)
			if err != nil {
				conn.writeError(frame.ID, -32603, "encode response")
				return
			}
			_ = conn.send(outbound{JSONRPC: "2.0", ID: frame.ID, Result: raw})
		}(frame)
	}
	cancel()
	conn.wg.Wait()
	if err := scanner.Err(); err != nil {
		return err
	}
	return nil
}

func (conn *connection) send(frame outbound) error {
	conn.write.Lock()
	defer conn.write.Unlock()
	return conn.writer.Encode(frame)
}

func (conn *connection) writeError(id json.RawMessage, code int, message string) {
	_ = conn.send(outbound{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}})
}

func (conn *connection) sendNotification(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return conn.send(outbound{JSONRPC: "2.0", Method: method, Params: raw})
}

func (conn *connection) sendRequest(ctx context.Context, method string, params any) (json.RawMessage, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	id := conn.nextID.Add(1)
	wait := make(chan rpcResult, 1)
	conn.mu.Lock()
	conn.pending[id] = wait
	conn.mu.Unlock()
	defer func() {
		conn.mu.Lock()
		delete(conn.pending, id)
		conn.mu.Unlock()
	}()
	idRaw := json.RawMessage(fmt.Sprintf("%d", id))
	if err := conn.send(outbound{JSONRPC: "2.0", ID: idRaw, Method: method, Params: raw}); err != nil {
		return nil, err
	}
	select {
	case result := <-wait:
		return result.value, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (conn *connection) resolve(frame inbound) {
	var id int64
	if err := json.Unmarshal(frame.ID, &id); err != nil {
		return
	}
	conn.mu.Lock()
	wait := conn.pending[id]
	delete(conn.pending, id)
	conn.mu.Unlock()
	if wait == nil {
		return
	}
	if frame.Error != nil {
		wait <- rpcResult{err: errors.New(frame.Error.Message)}
	} else {
		wait <- rpcResult{value: frame.Result}
	}
}
