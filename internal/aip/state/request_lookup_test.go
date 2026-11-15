package state_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

const lookupDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestFindRunRequestKeepsOriginalCorrelationAndCurrentState(t *testing.T) {
	s := state.NewStore(t.TempDir())
	g := work.NewGovernor()
	run, attempt := correlatedWork(t, s, g, "run-1", "conversation-1", "initial")
	run, attempt = resumeCorrelatedWork(t, s, g, run, attempt, "resume-1")
	run, _ = resumeCorrelatedWork(t, s, g, run, attempt, "resume-2")
	for _, request := range []string{"initial", "resume-1", "resume-2"} {
		t.Run(request, func(t *testing.T) {
			match, found, err := s.FindRunRequest(context.Background(), g, "conversation-1", request)
			if err != nil || !found || match.Run.Version() != run.Version() || match.Hash != lookupDigest ||
				match.TurnID != "turn-"+request || match.Continuation != (request != "initial") {
				t.Fatalf("lookup = %+v, %v, %v", match, found, err)
			}
		})
	}
	for _, query := range [][2]string{{"conversation-1", "absent"}, {"other", "initial"}, {"", "initial"}, {"conversation-1", ""}} {
		if _, found, err := s.FindRunRequest(context.Background(), g, query[0], query[1]); err != nil || found {
			t.Fatalf("absent lookup %v = %v, %v", query, found, err)
		}
	}
	loaded, err := s.LoadRun(g, run.ID())
	if err != nil || loaded.Version() != run.Version() || len(loaded.AttemptIDs()) != 3 {
		t.Fatalf("lookup changed work state: %+v, %v", loaded, err)
	}
}

func TestFindRunRequestRejectsConflictingCorrelations(t *testing.T) {
	for _, mode := range []string{"initial-initial", "action-action", "initial-action", "same-run", "changed-action"} {
		t.Run(mode, func(t *testing.T) {
			s, g := state.NewStore(t.TempDir()), work.NewGovernor()
			initial := "shared"
			if mode == "action-action" || mode == "changed-action" {
				initial = "initial-a"
			}
			a, aa := correlatedWork(t, s, g, "run-a", "conversation-1", initial)
			switch mode {
			case "same-run":
				resumeCorrelatedWork(t, s, g, a, aa, "shared")
			case "changed-action":
				a, aa = resumeCorrelatedWork(t, s, g, a, aa, "shared")
				blocked, err := g.BlockRun(a, "retry", a.UpdatedAt().Add(time.Second))
				if err != nil {
					t.Fatal(err)
				}
				if err := s.SaveRun(context.Background(), a, blocked); err != nil {
					t.Fatal(err)
				}
				resumed, next, err := g.ResumeRunForRequest(blocked, "shared", lookupDigest, "different-turn", blocked.UpdatedAt().Add(time.Second))
				if err != nil {
					t.Fatal(err)
				}
				if err := s.SaveResumption(context.Background(), blocked, resumed, next); err != nil {
					t.Fatal(err)
				}
			default:
				other := "initial-b"
				if mode == "initial-initial" {
					other = "shared"
				}
				b, ba := correlatedWork(t, s, g, "run-z", "conversation-1", other)
				if mode == "action-action" {
					resumeCorrelatedWork(t, s, g, a, aa, "shared")
				}
				if mode != "initial-initial" {
					resumeCorrelatedWork(t, s, g, b, ba, "shared")
				}
			}
			if _, _, err := s.FindRunRequest(context.Background(), g, "conversation-1", "shared"); err == nil {
				t.Fatal("conflicting request was accepted")
			}
		})
	}
}

func TestFindRunRequestDoesNotStopValidationAfterMatch(t *testing.T) {
	for _, file := range []string{"run-v00000000000000000001.json", "attempt-0001-v00000000000000000001.json", "task-contract-0001.json"} {
		t.Run(file, func(t *testing.T) {
			root := t.TempDir()
			s, g := state.NewStore(root), work.NewGovernor()
			a, aa := correlatedWork(t, s, g, "run-a", "conversation-1", "initial")
			resumeCorrelatedWork(t, s, g, a, aa, "resume")
			correlatedWork(t, s, g, "run-z", "other-conversation", "initial")
			if err := os.WriteFile(filepath.Join(root, "runs", "run-z", file), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, request := range []string{"initial", "resume", "absent"} {
				if _, _, err := s.FindRunRequest(context.Background(), g, "conversation-1", request); err == nil {
					t.Fatalf("%s lookup ignored corrupt %s after matching Run", request, file)
				}
			}
		})
	}
}

func TestFindRunRequestSeparatesConversationsAndHonorsCancellation(t *testing.T) {
	s, g := state.NewStore(t.TempDir()), work.NewGovernor()
	if _, found, err := s.FindRunRequest(context.Background(), g, "conversation-a", "shared"); err != nil || found {
		t.Fatalf("empty store = %v, %v", found, err)
	}
	for _, suffix := range []string{"a", "z"} {
		correlatedWork(t, s, g, "run-"+suffix, "conversation-"+suffix, "shared")
	}
	for _, suffix := range []string{"a", "z"} {
		match, found, err := s.FindRunRequest(context.Background(), g, "conversation-"+suffix, "shared")
		if err != nil || !found || match.Run.ID() != "run-"+suffix {
			t.Fatalf("cross-conversation lookup = %+v, %v, %v", match, found, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := s.FindRunRequest(ctx, g, "conversation-a", "shared"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled lookup = %v", err)
	}
}

func correlatedWork(t testing.TB, s *state.Store, g *work.Governor, id, conversation, request string) (work.RunRecord, work.AttemptRecord) {
	t.Helper()
	now := time.Unix(100, 0).UTC()
	contract, err := g.NewTaskContractRevision(id, 1, work.ContractDraft{Goal: "produce a report", ObservableResults: []string{"report exists"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	run, err := g.NewRun(work.NewRunParams{ID: id, ConversationID: conversation, RequestID: request, RequestHash: lookupDigest, TurnID: "turn-" + request,
		ContractRevision: contract, AuthorityGrantID: "authority-0001", CandidateWorkspaceRoot: t.TempDir(), CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := g.NewAttempt(run, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := newRunGrant(t, authority.NewGovernor(), run, run.CandidateWorkspaceRoot())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveInitialWork(context.Background(), contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	return run, attempt
}

func resumeCorrelatedWork(t testing.TB, s *state.Store, g *work.Governor, run work.RunRecord, attempt work.AttemptRecord, request string) (work.RunRecord, work.AttemptRecord) {
	t.Helper()
	now := run.UpdatedAt().Add(time.Second)
	failed, err := g.FailAttempt(run, attempt, "retry", now)
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := g.BlockRun(run, "retry", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveFailureAndBlock(context.Background(), run, attempt, failed, blocked); err != nil {
		t.Fatal(err)
	}
	resumed, next, err := g.ResumeRunForRequest(blocked, request, lookupDigest, "turn-"+strings.TrimSpace(request), now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveResumption(context.Background(), blocked, resumed, next); err != nil {
		t.Fatal(err)
	}
	return resumed, next
}
