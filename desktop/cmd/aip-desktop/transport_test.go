package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

type desktopTestTransport struct {
	send     *json.Encoder
	receive  *json.Decoder
	sequence uint64
}

func startDesktopTestTransport(t *testing.T, app *App) *desktopTestTransport {
	t.Helper()
	input, writer := io.Pipe()
	reader, output := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- serveDesktop(context.Background(), app, input, output); output.Close() }()
	t.Cleanup(func() {
		writer.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
		reader.Close()
	})
	return &desktopTestTransport{send: json.NewEncoder(writer), receive: json.NewDecoder(reader)}
}

func desktopCall[T any](rpc *desktopTestTransport, method string, args ...any) (T, error) {
	var value T
	rpc.sequence++
	if err := rpc.send.Encode(map[string]any{"id": rpc.sequence, "method": method, "args": args}); err != nil {
		return value, err
	}
	for {
		var response struct {
			ID     uint64          `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  string          `json:"error"`
		}
		if err := rpc.receive.Decode(&response); err != nil {
			return value, err
		}
		if response.ID == 0 {
			continue
		}
		if response.ID != rpc.sequence {
			return value, errors.New("uncorrelated desktop response")
		}
		if response.Error != "" {
			return value, errors.New(response.Error)
		}
		if len(response.Result) == 0 {
			return value, nil
		}
		return value, json.Unmarshal(response.Result, &value)
	}
}

func TestDesktopTransportAcceptsViewFieldsWithoutGrantingAuthority(t *testing.T) {
	var received SessionRequest
	app := newAppForTest(func(_ context.Context, request SessionRequest) (sessionAPI, error) {
		received = request
		return &blockingSession{conversationID: "c"}, nil
	})
	request, err := json.Marshal(map[string]any{"session_id": "s", "workspace": t.TempDir(), "authority": "auto", "title": "Display title", "approved": true, "run_status": "completed"})
	if err != nil {
		t.Fatal(err)
	}
	result, failure := invokeDesktop(reflect.ValueOf(app).MethodByName("CreateSession"), []json.RawMessage{request})
	if failure != "" {
		t.Fatal(failure)
	}
	if received.Authority != "auto" || result.(SessionView).Authority != "auto" || len(app.sessions) != 1 {
		t.Fatalf("view fields changed authority: %+v, %+v", received, result)
	}
}

func TestDesktopTransportRejectsUnknownMethodsAndInvalidArguments(t *testing.T) {
	app := newAppForTest(nil)
	input := strings.NewReader(`{"id":1,"method":"startup","args":[]}
{"id":2,"method":"Version","args":["extra"]}
{"id":3,"method":"Version","args":[]}`)
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- serveDesktop(context.Background(), app, input, writer); writer.Close() }()
	decoder := json.NewDecoder(reader)
	seen := map[uint64]desktopMessage{}
	for range 3 {
		var response desktopMessage
		if err := decoder.Decode(&response); err != nil {
			t.Fatal(err)
		}
		seen[response.ID] = response
	}
	if seen[1].Error != "unknown desktop method" || seen[2].Error == "" || seen[3].Result != version {
		t.Fatalf("responses: %#v", seen)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestDesktopTransportDoesNotSerializeIndependentSessionsOrStop(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	sessions := map[string]*blockingSession{}
	app := newAppForTest(func(_ context.Context, request SessionRequest) (sessionAPI, error) {
		s := &blockingSession{conversationID: request.SessionID, started: make(chan struct{}), release: release}
		sessions[request.SessionID] = s
		return s, nil
	})
	for _, id := range []string{"a", "b"} {
		if _, err := app.CreateSession(SessionRequest{SessionID: id, Workspace: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
	}
	input, send := io.Pipe()
	output, receive := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- serveDesktop(context.Background(), app, input, receive); receive.Close() }()
	responses := make(chan desktopMessage, 8)
	go func() {
		decoder := json.NewDecoder(output)
		for {
			var r desktopMessage
			if decoder.Decode(&r) != nil {
				return
			}
			if r.ID != 0 {
				responses <- r
			}
		}
	}()
	encoder := json.NewEncoder(send)
	write := func(id uint64, method string, args ...any) {
		t.Helper()
		if err := encoder.Encode(map[string]any{"id": id, "method": method, "args": args}); err != nil {
			t.Fatal(err)
		}
	}
	for index, id := range []string{"a", "b"} {
		write(uint64(index+1), "Submit", id, SubmitRequest{Text: "work"})
		select {
		case <-sessions[id].started:
		case <-time.After(2 * time.Second):
			t.Fatal("transport serialized independent work")
		}
	}
	write(3, "Stop", "a", "")
	seen := map[uint64]desktopMessage{}
	for len(seen) < 2 {
		select {
		case r := <-responses:
			seen[r.ID] = r
		case <-time.After(2 * time.Second):
			t.Fatal("Stop waited for the active Submit")
		}
	}
	if seen[1].Error != context.Canceled.Error() || seen[3].Error != "" {
		t.Fatalf("stop responses: %#v", seen)
	}
	select {
	case r := <-responses:
		t.Fatalf("other session terminated: %#v", r)
	default:
	}
	// Closing the desktop cancels outstanding operations, not just the UI messages.
	send.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("desktop shutdown did not cancel outstanding work")
	}
	select {
	case r := <-responses:
		if r.ID != 2 || r.Error != context.Canceled.Error() {
			t.Fatalf("shutdown response: %#v", r)
		}
	case <-time.After(time.Second):
		t.Fatal("missing shutdown response")
	}
	output.Close()
}
