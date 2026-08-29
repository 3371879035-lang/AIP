//go:build aipdev

package aipcli

import (
	"context"
	"testing"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/control"
	"reasonix/internal/event"
)

type recordingControllerFactory struct {
	roles []control.AIPRole
}

func (f *recordingControllerFactory) NewAIPController(_ context.Context, _ string, _ adapter.ReasonixOptions, role control.AIPRole, _ control.AIPPolicySpec, _ event.Sink) (*control.Controller, error) {
	f.roles = append(f.roles, role)
	return nil, nil
}

func TestPairedCorpusFactoryFreezesSupportRolesButKeepsBuilderAndCheckerReal(t *testing.T) {
	semantic := &recordingControllerFactory{}
	runtime := &recordingControllerFactory{}
	factory := pairedCorpusFactory{semantic: semantic, runtime: runtime}

	for _, role := range []control.AIPRole{
		control.AIPRoleReflector,
		control.AIPRoleAligner,
		control.AIPRolePlanner,
		control.AIPRoleSpecChecker,
		control.AIPRoleVerifier,
		control.AIPRoleCritic,
		control.AIPRoleBuilder,
		control.AIPRoleChecker,
	} {
		_, _ = factory.NewAIPController(context.Background(), "root", adapter.ReasonixOptions{}, role, control.AIPPolicySpec{}, nil)
	}

	if len(semantic.roles) != 6 {
		t.Fatalf("semantic roles = %v", semantic.roles)
	}
	if len(runtime.roles) != 2 || runtime.roles[0] != control.AIPRoleBuilder || runtime.roles[1] != control.AIPRoleChecker {
		t.Fatalf("runtime roles = %v", runtime.roles)
	}
}
