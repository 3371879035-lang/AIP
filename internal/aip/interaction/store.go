package interaction

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"reasonix/internal/agent"
	"reasonix/internal/fileutil"
	"reasonix/internal/provider"
)

type conversationStore struct {
	root string
}

func newConversationStore(root string) (*conversationStore, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, fmt.Errorf("conversation store root is required")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve conversation store root: %w", err)
	}
	return &conversationStore{root: filepath.Clean(absolute)}, nil
}

func (store *conversationStore) load(conversationID string) (*agent.Session, conversationState, error) {
	state := newConversationState(conversationID)
	sessionPath, metadataPath := store.paths(conversationID)
	metadata, metadataErr := os.ReadFile(metadataPath)
	if errors.Is(metadataErr, os.ErrNotExist) {
		if _, sessionErr := os.Stat(sessionPath); errors.Is(sessionErr, os.ErrNotExist) {
			return agent.NewSession(initialSystemPrompt), state, nil
		} else if sessionErr != nil {
			return nil, conversationState{}, fmt.Errorf("inspect conversation transcript: %w", sessionErr)
		}
		// Metadata is the commit record. A transcript without metadata is an
		// interrupted first save and therefore contains no committed turn.
		session, err := agent.LoadSession(sessionPath)
		if err != nil {
			return nil, conversationState{}, fmt.Errorf("load uncommitted conversation transcript: %w", err)
		}
		return store.rebuild(sessionPath, session, state)
	}
	if metadataErr != nil {
		return nil, conversationState{}, fmt.Errorf("read conversation metadata: %w", metadataErr)
	}
	decoder := json.NewDecoder(strings.NewReader(string(metadata)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return nil, conversationState{}, fmt.Errorf("decode conversation metadata: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, conversationState{}, fmt.Errorf("decode conversation metadata: trailing JSON value")
		}
		return nil, conversationState{}, fmt.Errorf("decode conversation metadata: %w", err)
	}
	if err := state.validate(conversationID); err != nil {
		return nil, conversationState{}, err
	}
	session, err := agent.LoadSession(sessionPath)
	if errors.Is(err, os.ErrNotExist) {
		return store.rebuild(sessionPath, nil, state)
	}
	if err != nil {
		return nil, conversationState{}, fmt.Errorf("load conversation transcript: %w", err)
	}
	if !session.HasSystemMessage() {
		return nil, conversationState{}, fmt.Errorf("conversation transcript has no AIP system contract")
	}
	if session.Len() != state.MessageCount {
		return store.rebuild(sessionPath, session, state)
	}
	return session, state, nil
}

func (store *conversationStore) rebuild(path string, current *agent.Session, state conversationState) (*agent.Session, conversationState, error) {
	messages := []provider.Message{{Role: provider.RoleSystem, Content: initialSystemPrompt}}
	for _, turn := range state.Turns {
		modelInput := strings.TrimSpace(turn.ModelInput)
		if modelInput == "" {
			modelInput = turn.UserInput
		}
		messages = append(messages, provider.Message{Role: provider.RoleUser, Content: modelInput})
		encoded, err := json.Marshal(turn.result())
		if err != nil {
			return nil, conversationState{}, fmt.Errorf("rebuild conversation result: %w", err)
		}
		messages = append(messages, provider.Message{Role: provider.RoleAssistant, Content: "Prior AIP turn result: " + string(encoded)})
	}
	var rebuilt *agent.Session
	if current == nil {
		rebuilt = agent.NewSession("")
		rebuilt.Replace(messages)
	} else {
		rebuilt = current.CloneWithMessages(messages)
	}
	if err := rebuilt.SaveSnapshot(path); err != nil {
		return nil, conversationState{}, fmt.Errorf("repair conversation transcript from committed turns: %w", err)
	}
	state.MessageCount = rebuilt.Len()
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return nil, conversationState{}, fmt.Errorf("encode repaired conversation metadata: %w", err)
	}
	data = append(data, '\n')
	_, metadataPath := store.paths(state.ConversationID)
	if err := fileutil.AtomicWriteFileStrict(metadataPath, data, 0o600); err != nil {
		return nil, conversationState{}, fmt.Errorf("save repaired conversation metadata: %w", err)
	}
	return rebuilt, state, nil
}

func (store *conversationStore) save(session *agent.Session, state conversationState) error {
	if session == nil {
		return fmt.Errorf("conversation session is required")
	}
	state.MessageCount = session.Len()
	if err := state.validate(state.ConversationID); err != nil {
		return err
	}
	sessionPath, metadataPath := store.paths(state.ConversationID)
	if err := os.MkdirAll(store.root, 0o700); err != nil {
		return fmt.Errorf("create conversation store: %w", err)
	}
	if err := session.SaveSnapshot(sessionPath); err != nil {
		return fmt.Errorf("save conversation transcript: %w", err)
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("encode conversation metadata: %w", err)
	}
	data = append(data, '\n')
	if err := fileutil.AtomicWriteFileStrict(metadataPath, data, 0o600); err != nil {
		return fmt.Errorf("save conversation metadata: %w", err)
	}
	return nil
}

func (store *conversationStore) paths(conversationID string) (string, string) {
	digest := sha256.Sum256([]byte(conversationID))
	base := hex.EncodeToString(digest[:])
	return filepath.Join(store.root, base+".jsonl"), filepath.Join(store.root, base+".meta.json")
}
