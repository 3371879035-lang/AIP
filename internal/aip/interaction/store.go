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
		if _, sessionErr := os.Stat(sessionPath); sessionErr == nil {
			return nil, conversationState{}, fmt.Errorf("conversation transcript exists without committed metadata")
		}
		return agent.NewSession(initialSystemPrompt), state, nil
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
	if err != nil {
		return nil, conversationState{}, fmt.Errorf("load conversation transcript: %w", err)
	}
	if !session.HasSystemMessage() {
		return nil, conversationState{}, fmt.Errorf("conversation transcript has no AIP system contract")
	}
	if session.Len() != state.MessageCount {
		return nil, conversationState{}, fmt.Errorf("conversation transcript does not match committed metadata")
	}
	return session, state, nil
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
