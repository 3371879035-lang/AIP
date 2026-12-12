package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
)

// Transport replaces Wails binding only; App and the AIP Host still own all work.
var desktopMethods = strings.Fields("Version CreateSession UpdateSession Submit Continue QueueInput History Inspect PendingApprovals AnswerApproval Stop Cancel ApplyDelivery ExportBackups Models ModelSettings SaveModelSettings")

type desktopRequest struct {
	ID     uint64            `json:"id"`
	Method string            `json:"method"`
	Args   []json.RawMessage `json:"args"`
}

type desktopMessage struct {
	ID      uint64 `json:"id,omitempty"`
	Result  any    `json:"result,omitempty"`
	Error   string `json:"error,omitempty"`
	Event   string `json:"event,omitempty"`
	Payload any    `json:"payload,omitempty"`
}

func serveDesktop(parent context.Context, app *App, input io.Reader, output io.Writer) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	app.startup(ctx)
	encoder := json.NewEncoder(output)
	var outputMu sync.Mutex
	write := func(message desktopMessage) {
		outputMu.Lock()
		defer outputMu.Unlock()
		if encoder.Encode(message) != nil {
			cancel()
		}
	}
	app.emit = func(name string, payload any) { write(desktopMessage{Event: name, Payload: payload}) }
	methods := make(map[string]reflect.Value, len(desktopMethods))
	for _, name := range desktopMethods {
		methods[name] = reflect.ValueOf(app).MethodByName(name)
	}
	var calls sync.WaitGroup
	defer calls.Wait()
	defer cancel()
	decoder := json.NewDecoder(input)
	decoder.DisallowUnknownFields()
	for {
		var request desktopRequest
		if err := decoder.Decode(&request); err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("desktop request: %w", err)
		}
		if request.ID == 0 {
			return fmt.Errorf("desktop request ID is required")
		}
		method, ok := methods[request.Method]
		if !ok {
			write(desktopMessage{ID: request.ID, Error: "unknown desktop method"})
			continue
		}
		calls.Add(1)
		go func() {
			defer calls.Done()
			response := desktopMessage{ID: request.ID}
			response.Result, response.Error = invokeDesktop(method, request.Args)
			write(response)
		}()
	}
}

func invokeDesktop(method reflect.Value, args []json.RawMessage) (any, string) {
	if len(args) != method.Type().NumIn() {
		return nil, "invalid desktop arguments"
	}
	values := make([]reflect.Value, len(args))
	for index, argument := range args {
		value := reflect.New(method.Type().In(index))
		if err := json.Unmarshal(argument, value.Interface()); err != nil {
			return nil, err.Error()
		}
		values[index] = value.Elem()
	}
	results := method.Call(values)
	var result any
	for _, value := range results {
		if value.Type().Implements(reflect.TypeFor[error]()) {
			if !value.IsNil() {
				return nil, value.Interface().(error).Error()
			}
		} else {
			result = value.Interface()
		}
	}
	return result, ""
}
