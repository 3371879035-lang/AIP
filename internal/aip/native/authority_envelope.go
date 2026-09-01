package native

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
	"reasonix/internal/shellparse"
)

// authorityEnvelopeFromRequest freezes directory-level authorization before a
// model has selected individual implementation files. Request prose is never
// parsed for hidden permission directives; product posture and explicit input
// records are the only authority sources.
func authorityEnvelopeFromRequest(root, _ string) (contract.AuthorityEnvelope, error) {
	return authorityEnvelopeFromProfile(root, contract.AuthorityProfileAutomatic, nil)
}

func authorityEnvelopeFromProfile(root string, profile contract.AuthorityProfile, inputs []contract.AuthorityInput) (contract.AuthorityEnvelope, error) {
	absRoot, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil || absRoot == "" {
		return contract.AuthorityEnvelope{}, fmt.Errorf("invalid authority project root: %w", err)
	}
	if profile == "" {
		profile = contract.AuthorityProfileAutomatic
	}
	capabilities := []contract.AuthorityCapability{
		contract.AuthorityReadLocal,
		contract.AuthorityDiscloseModel,
		contract.AuthoritySendNetwork,
		contract.AuthorityWriteWorkspace,
		contract.AuthorityExecuteProcess,
		contract.AuthorityUseCredential,
		contract.AuthorityExternalEffect,
	}
	writeRoots := []string{"."}
	createRoots := []string{"."}
	if profile == contract.AuthorityProfileCustom {
		// A generated custom profile has no implied execution grant. A caller
		// that owns an actual custom policy supplies its explicit envelope.
		capabilities = []contract.AuthorityCapability{
			contract.AuthorityReadLocal,
			contract.AuthorityDiscloseModel,
		}
		writeRoots = nil
		createRoots = nil
	}
	envelope := contract.AuthorityEnvelope{
		Profile:      profile,
		Capabilities: capabilities,
		Inputs:       append([]contract.AuthorityInput(nil), inputs...),
		ProjectRoot:  absRoot,
		ReadRoots:    []string{"."},
		WriteRoots:   writeRoots,
		CreateRoots:  createRoots,
		DeniedRoots: []string{
			".git", ".env", ".aip",
		},
		Permissions: []string{
			"read-authorized-source", "write-authorized-scope", "create-authorized-scope",
			"run-host-approved-verification",
		},
		RiskBounds: []string{"no-global-install", "workspace-filesystem-boundary", "no-hidden-test-access"},
	}
	return normalizeAuthorityEnvelope(envelope)
}

func normalizeAuthorityEnvelope(envelope contract.AuthorityEnvelope) (contract.AuthorityEnvelope, error) {
	root, err := filepath.Abs(strings.TrimSpace(envelope.ProjectRoot))
	if err != nil || root == "" {
		return contract.AuthorityEnvelope{}, fmt.Errorf("invalid authority project root: %w", err)
	}
	envelope.ProjectRoot = root
	for _, roots := range []*[]string{&envelope.ReadRoots, &envelope.WriteRoots, &envelope.CreateRoots, &envelope.DeniedRoots} {
		normalized := make([]string, 0, len(*roots))
		for _, value := range *roots {
			path, normalizeErr := normalizeAuthorityRelativePath(value, true)
			if normalizeErr != nil {
				return contract.AuthorityEnvelope{}, normalizeErr
			}
			normalized = append(normalized, path)
		}
		*roots = contract.NormalizeStrings(normalized)
	}
	for index := range envelope.Inputs {
		input := &envelope.Inputs[index]
		if strings.TrimSpace(input.LocalPath) == "" {
			continue
		}
		path := input.LocalPath
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		path, err = filepath.Abs(path)
		if err != nil {
			return contract.AuthorityEnvelope{}, fmt.Errorf("resolve authority input %q: %w", input.DisplayName, err)
		}
		input.LocalPath = filepath.Clean(path)
	}
	if contract.HasAuthorityCapability(envelope.Capabilities, contract.AuthorityReadLocal) && len(envelope.ReadRoots) == 0 && len(envelope.Inputs) == 0 {
		return contract.AuthorityEnvelope{}, errors.New("local-read authority requires a read root or explicit input")
	}
	if contract.HasAuthorityCapability(envelope.Capabilities, contract.AuthorityWriteWorkspace) && len(envelope.WriteRoots)+len(envelope.CreateRoots) == 0 {
		return contract.AuthorityEnvelope{}, errors.New("workspace-write authority requires a write or create root")
	}
	return contract.NormalizeAuthorityEnvelope(envelope), nil
}

// authorityForIdeaBrief narrows the one product Authority after user meaning
// is frozen. A durable read-only Run may inspect and execute commands that the
// existing Reasonix classifier marks read-only, but it cannot acquire project
// writes or external side effects merely because its profile is permissive.
func authorityForIdeaBrief(envelope contract.AuthorityEnvelope, brief contract.IdeaBrief) (contract.AuthorityEnvelope, error) {
	brief = contract.NormalizeBrief(brief)
	envelope = contract.NormalizeAuthorityEnvelope(envelope)
	if brief.StateChangeRequired == nil || *brief.StateChangeRequired {
		return normalizeAuthorityEnvelope(envelope)
	}
	capabilities := make([]contract.AuthorityCapability, 0, len(envelope.Capabilities))
	for _, capability := range envelope.Capabilities {
		if capability == contract.AuthorityWriteWorkspace || capability == contract.AuthorityExternalEffect {
			continue
		}
		capabilities = append(capabilities, capability)
	}
	envelope.Capabilities = capabilities
	envelope.WriteRoots = nil
	envelope.CreateRoots = nil
	permissions := make([]string, 0, len(envelope.Permissions))
	for _, permission := range envelope.Permissions {
		if permission == "write-authorized-scope" || permission == "create-authorized-scope" {
			continue
		}
		permissions = append(permissions, permission)
	}
	envelope.Permissions = permissions
	return normalizeAuthorityEnvelope(envelope)
}

func normalizeAuthorityRelativePath(value string, allowDot bool) (string, error) {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\\", "/"))
	if value == "" || strings.ContainsAny(value, "*?[]{}") || filepath.IsAbs(value) {
		return "", fmt.Errorf("authority root must be a project-relative directory: %q", value)
	}
	clean := filepath.ToSlash(filepath.Clean(value))
	if clean == "." && allowDot {
		return clean, nil
	}
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("authority root escapes project: %q", value)
	}
	return clean, nil
}

func authorityAllowsPath(envelope contract.AuthorityEnvelope, path string, roots []string) bool {
	clean, err := normalizeAuthorityRelativePath(path, false)
	if err != nil {
		return false
	}
	for _, denied := range envelope.DeniedRoots {
		if pathInsideAuthorityRoot(clean, denied) {
			return false
		}
	}
	for _, root := range roots {
		if pathInsideAuthorityRoot(clean, root) {
			return true
		}
	}
	return false
}

func authorityAllowsReadPath(envelope contract.AuthorityEnvelope, path string) bool {
	if !contract.HasAuthorityCapability(envelope.Capabilities, contract.AuthorityReadLocal) {
		return false
	}
	if authorityInputAllows(envelope, path, contract.AuthorityReadLocal) {
		return true
	}
	return authorityAllowsPath(envelope, path, envelope.ReadRoots)
}

func authorityInputAllows(envelope contract.AuthorityEnvelope, path string, capability contract.AuthorityCapability) bool {
	target := strings.TrimSpace(path)
	if target == "" {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(envelope.ProjectRoot, target)
	}
	target, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	target = filepath.Clean(target)
	for _, input := range envelope.Inputs {
		if !contract.HasAuthorityCapability(input.Capabilities, capability) || strings.TrimSpace(input.LocalPath) == "" {
			continue
		}
		root := filepath.Clean(input.LocalPath)
		if target == root {
			return true
		}
		if input.Kind == contract.AuthorityInputDirectory {
			rel, relErr := filepath.Rel(root, target)
			if relErr == nil && filepath.IsLocal(rel) {
				return true
			}
		}
	}
	return false
}

// authorityMetadataDeniedRoots projects only explicit, normalized deny roots
// into metadata inspection. Directory names and task prose never create an
// implicit product-specific exclusion rule.
func authorityMetadataDeniedRoots(envelope contract.AuthorityEnvelope) []string {
	return contract.NormalizeStrings(envelope.DeniedRoots)
}

func pathInsideAuthorityRoot(path, root string) bool {
	root = filepath.ToSlash(filepath.Clean(root))
	if root == "." {
		return true
	}
	return path == root || strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/")
}

func approveScopeWithinAuthority(
	proposal contract.ScopeProposal,
	envelope contract.AuthorityEnvelope,
	approvedBy string,
	nonce string,
) (contract.ScopeProposal, contract.ScopeApproval, error) {
	if err := validateScopeRiskAgainstAuthority(proposal, envelope); err != nil {
		return proposal, contract.ScopeApproval{}, err
	}
	approval, err := scope.Approve(proposal, approvedBy, nonce)
	return proposal, approval, err
}

func authorityRequiresScopeDecision(profile contract.AuthorityProfile, proposal contract.ScopeProposal) bool {
	hasAction := len(proposal.WritePaths)+len(proposal.CreatePaths)+len(proposal.CommandIDs) > 0 ||
		proposal.RiskFacts.DeleteOrMove || proposal.RiskFacts.DataLeavesMachine ||
		proposal.RiskFacts.UsesCredentials || len(proposal.RiskFacts.ExternalSideEffects) > 0
	switch profile {
	case contract.AuthorityProfileFull, contract.AuthorityProfileCustom:
		return false
	case contract.AuthorityProfileAutomatic:
		return proposal.Risk == contract.ScopeHigh
	default:
		return hasAction
	}
}

func validateScopeRiskAgainstAuthority(proposal contract.ScopeProposal, envelope contract.AuthorityEnvelope) error {
	if len(proposal.WritePaths)+len(proposal.CreatePaths) > 0 && !contract.HasAuthorityCapability(envelope.Capabilities, contract.AuthorityWriteWorkspace) {
		return errors.New("AIP Authority does not grant workspace writes")
	}
	if len(proposal.CommandIDs) > 0 && !contract.HasAuthorityCapability(envelope.Capabilities, contract.AuthorityExecuteProcess) {
		return errors.New("AIP Authority does not grant process execution")
	}
	if proposal.RiskFacts.DataLeavesMachine && !contract.HasAuthorityCapability(envelope.Capabilities, contract.AuthoritySendNetwork) {
		return errors.New("AIP Authority does not grant data transfer from this machine")
	}
	if proposal.RiskFacts.UsesCredentials && !contract.HasAuthorityCapability(envelope.Capabilities, contract.AuthorityUseCredential) {
		return errors.New("AIP Authority does not grant credential use")
	}
	if len(proposal.RiskFacts.ExternalSideEffects) > 0 && !contract.HasAuthorityCapability(envelope.Capabilities, contract.AuthorityExternalEffect) {
		return errors.New("AIP Authority does not grant external side effects")
	}
	return nil
}

func authorityVersionControl(root string) string {
	if _, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
		return "repository-present"
	}
	return "not-detected"
}

func authorityMetadataPaths(inspection aipruntime.ProjectInspection, envelope contract.AuthorityEnvelope) []string {
	paths := make([]string, 0, len(inspection.Snapshot.Files))
	for _, file := range inspection.Snapshot.Files {
		if authorityAllowsReadPath(envelope, file.Path) {
			paths = append(paths, file.Path)
		}
	}
	return contract.NormalizeStrings(paths)
}

// prepareExecutionWorkspace preserves the exact approved task snapshot while
// materializing the full project context already visible through the task's
// directory-level read authority. The extra files are context only; write and
// create authority remains owned by the same AIP AuthorityEnvelope.
func prepareExecutionWorkspace(
	sourceRoot string,
	destination string,
	envelope contract.AuthorityEnvelope,
	metadata aipruntime.ProjectInspection,
	discovery aipruntime.Discovery,
) (aipruntime.Workspace, error) {
	exactPaths := make([]string, 0, len(discovery.Snapshot.Files))
	for _, file := range discovery.Snapshot.Files {
		exactPaths = append(exactPaths, file.Path)
	}
	exactSnapshot, err := aipruntime.SnapshotProject(sourceRoot, contract.NormalizeStrings(exactPaths))
	if err != nil {
		return aipruntime.Workspace{}, err
	}
	if exactSnapshot.SHA256 != discovery.Snapshot.SHA256 {
		return aipruntime.Workspace{}, errors.New("project-snapshot-changed")
	}

	materializedPaths := authorityMetadataPaths(metadata, envelope)
	var workspace aipruntime.Workspace
	if len(materializedPaths) == 0 {
		workspace, err = aipruntime.PrepareEmptyRestrictedIsolatedWorkspace(sourceRoot, destination)
	} else {
		workspace, err = aipruntime.PrepareRestrictedIsolatedWorkspace(sourceRoot, destination, materializedPaths)
	}
	if err != nil {
		return aipruntime.Workspace{}, err
	}
	return aipruntime.MaterializeAuthorizedInputs(workspace, envelope)
}

// authorityEnvelopeForWorkspace is an execution projection of the same AIP
// Authority. It rewrites only input locations to their isolated copies; it
// does not grant capabilities, widen roots, or create a second policy.
func authorityEnvelopeForWorkspace(envelope contract.AuthorityEnvelope, workspace aipruntime.Workspace) contract.AuthorityEnvelope {
	projected := contract.NormalizeAuthorityEnvelope(envelope)
	projected.ProjectRoot = workspace.Root
	projected.Inputs = append([]contract.AuthorityInput(nil), projected.Inputs...)
	for index := range projected.Inputs {
		path := strings.TrimSpace(workspace.InputPaths[projected.Inputs[index].ID])
		if path == "" {
			continue
		}
		projected.Inputs[index].LocalPath = path
		if rel, err := filepath.Rel(workspace.Root, path); err == nil && strings.HasPrefix(filepath.ToSlash(rel), ".aip-inputs/") {
			projected.DeniedRoots = append(projected.DeniedRoots, filepath.ToSlash(rel))
		}
	}
	return contract.NormalizeAuthorityEnvelope(projected)
}

// discoveryFromAuthorityEnvelope creates the low-ceremony execution view for
// a clear task. Authority roots are the permission boundary; exact files and
// commands remain Worker choices and are recorded after execution. The legacy
// ScopeProposal is retained only as an audit projection, not as a second policy.
func discoveryFromAuthorityEnvelope(root string, envelope contract.AuthorityEnvelope, metadata aipruntime.ProjectInspection) (aipruntime.Discovery, error) {
	reads := authorityMetadataPaths(metadata, envelope)
	var inspection aipruntime.ProjectInspection
	var err error
	if len(reads) == 0 {
		var snapshot aipruntime.ProjectSnapshot
		snapshot, err = aipruntime.SnapshotProject(root, []string{})
		inspection = aipruntime.ProjectInspection{Root: root, Snapshot: snapshot}
	} else {
		inspection, err = aipruntime.InspectProjectPaths(root, reads)
	}
	if err != nil {
		return aipruntime.Discovery{}, err
	}
	trusted := scope.TrustedContract{
		ProjectRoot: root, SnapshotSHA256: inspection.Snapshot.SHA256,
		ReadPaths: reads, ProtectedPaths: envelope.DeniedRoots,
		VersionControl: authorityVersionControl(root), CheckpointAvailable: true,
	}
	candidate := scope.Candidate{
		ID: "scope-authority-envelope", ReadPaths: reads,
		EvidenceRefs: contract.NormalizeStrings(append([]string{"authority-envelope", "snapshot:" + inspection.Snapshot.SHA256}, reads...)),
	}
	proposal, err := scope.Propose(trusted, candidate)
	if err != nil {
		return aipruntime.Discovery{}, err
	}
	return aipruntime.Discovery{Snapshot: inspection.Snapshot, Trusted: trusted, Candidate: candidate, EvidencePaths: proposal.ReadPaths}, nil
}

// discoveryFromMethodScope converts L2's proposed exact scope into a normal
// scope.Discovery. This is the only point where directory authorization turns
// into file authority, and it never treats a model proposal as permission.
func discoveryFromMethodScope(root string, envelope contract.AuthorityEnvelope, proposed contract.MethodScopeProposal, metadata aipruntime.ProjectInspection) (aipruntime.Discovery, error) {
	proposed = contract.NormalizeMethodScopeProposal(proposed)
	if proposed.Reason == "" {
		return aipruntime.Discovery{}, errors.New("method scope proposal requires a reason")
	}
	if len(proposed.WritePaths)+len(proposed.CreatePaths) == 0 && len(proposed.ReadPaths) == 0 {
		return aipruntime.Discovery{}, errors.New("read-only method scope proposal requires at least one exact read path")
	}
	for _, path := range proposed.ReadPaths {
		if !authorityAllowsReadPath(envelope, path) {
			return aipruntime.Discovery{}, fmt.Errorf("method scope read path exceeds authority envelope: %s", path)
		}
	}
	for _, path := range proposed.WritePaths {
		if !authorityAllowsPath(envelope, path, envelope.WriteRoots) {
			return aipruntime.Discovery{}, fmt.Errorf("method scope write path exceeds authority envelope: %s", path)
		}
	}
	for _, path := range proposed.CreatePaths {
		if !authorityAllowsPath(envelope, path, envelope.CreateRoots) {
			return aipruntime.Discovery{}, fmt.Errorf("method scope create path exceeds authority envelope: %s", path)
		}
	}
	existing := contract.NormalizeStrings(append(append([]string{}, proposed.ReadPaths...), proposed.WritePaths...))
	for _, path := range existing {
		full := filepath.Join(root, filepath.FromSlash(path))
		info, err := os.Lstat(full)
		if err != nil {
			return aipruntime.Discovery{}, fmt.Errorf("method scope existing path unavailable %q: %w", path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return aipruntime.Discovery{}, fmt.Errorf("method scope path must be a regular file: %s", path)
		}
	}
	for _, path := range proposed.CreatePaths {
		full := filepath.Join(root, filepath.FromSlash(path))
		if _, err := os.Lstat(full); err == nil {
			return aipruntime.Discovery{}, fmt.Errorf("method scope create path already exists: %s", path)
		} else if !os.IsNotExist(err) {
			return aipruntime.Discovery{}, err
		}
	}
	// A create-only scope intentionally has no existing file to inspect. An
	// empty, explicitly supplied path list produces a content-free baseline
	// hash; it does not enumerate the project like a nil list would.
	snapshot, err := aipruntime.SnapshotProject(root, existing)
	if err != nil {
		return aipruntime.Discovery{}, err
	}
	commands, err := methodScopeCommands(proposed, metadata.Commands)
	if err != nil {
		return aipruntime.Discovery{}, err
	}
	trustedCommands := make([]scope.TrustedCommand, 0, len(commands))
	commandIDs := make([]string, 0, len(commands))
	for _, command := range commands {
		trustedCommands = append(trustedCommands, scope.TrustedCommand{ID: command.ID, Command: command.Command})
		commandIDs = append(commandIDs, command.ID)
	}
	trusted := scope.TrustedContract{
		ProjectRoot: root, SnapshotSHA256: snapshot.SHA256,
		ReadPaths: proposed.ReadPaths, WritePaths: proposed.WritePaths, CreatePaths: proposed.CreatePaths,
		Commands: trustedCommands, ProtectedPaths: envelope.DeniedRoots,
		VersionControl: authorityVersionControl(root), CheckpointAvailable: true,
	}
	candidate := scope.Candidate{
		ID: "scope-l2-method", ReadPaths: proposed.ReadPaths, WritePaths: proposed.WritePaths,
		CreatePaths: proposed.CreatePaths, CommandIDs: commandIDs,
		EvidenceRefs: contract.NormalizeStrings(append([]string{"authority-envelope", "method-graph-proposal", "snapshot:" + snapshot.SHA256}, existing...)),
	}
	proposal, err := scope.Propose(trusted, candidate)
	if err != nil {
		return aipruntime.Discovery{}, err
	}
	return aipruntime.Discovery{Snapshot: snapshot, Trusted: trusted, Candidate: candidate, Commands: commands, EvidencePaths: proposal.ReadPaths}, nil
}

func methodScopeCommands(proposed contract.MethodScopeProposal, known []aipruntime.CommandSpec) ([]aipruntime.CommandSpec, error) {
	knownByID := make(map[string]aipruntime.CommandSpec, len(known))
	for _, command := range known {
		knownByID[command.ID] = command
	}
	commands := make([]aipruntime.CommandSpec, 0, len(proposed.CommandIDs)+len(proposed.VerificationCommands))
	for _, id := range proposed.CommandIDs {
		command, ok := knownByID[id]
		if !ok {
			return nil, fmt.Errorf("method scope requested unknown verification command %q", id)
		}
		commands = append(commands, command)
	}
	for i, raw := range proposed.VerificationCommands {
		static, err := shellparse.ParseStaticCommand(raw, shellparse.StaticCommandPolicy{})
		if err != nil || len(static.Argv) == 0 {
			return nil, fmt.Errorf("method scope verification command must be one static argv: %q", raw)
		}
		commands = append(commands, aipruntime.CommandSpec{
			ID: fmt.Sprintf("method-verify-%02d", i+1), Command: strings.TrimSpace(raw), Timeout: 15 * time.Minute, EnforceSandbox: true,
		})
	}
	if len(commands) == 0 {
		return nil, errors.New("method scope proposal requires a trusted or static verification command")
	}
	sort.Slice(commands, func(i, j int) bool { return commands[i].ID < commands[j].ID })
	return commands, nil
}

// verifierTestPathsFromStaticCommands admits only a new, exact test path named
// in a Host-approved static verification command. The Host never invents a
// framework-specific test filename or widens Builder scope from a directory or
// glob; method selection must make the revocable verification path explicit.
func verifierTestPathsFromStaticCommands(root string, envelope contract.AuthorityEnvelope, commands []aipruntime.CommandSpec) []string {
	paths := make([]string, 0)
	for _, command := range commands {
		static, err := shellparse.ParseStaticCommand(command.Command, shellparse.StaticCommandPolicy{})
		if err != nil || len(static.Argv) < 2 {
			continue
		}
		commandPaths := make([]string, 0, 1)
		for _, argument := range static.Argv[1:] {
			path, ok := newVerifierTestPathFromCommandArgument(root, envelope, argument)
			if ok {
				commandPaths = append(commandPaths, path)
			}
		}
		paths = append(paths, commandPaths...)
	}
	return contract.NormalizeStrings(paths)
}

func newVerifierTestPathFromCommandArgument(root string, envelope contract.AuthorityEnvelope, argument string) (string, bool) {
	argument = strings.TrimSpace(argument)
	if argument == "" || strings.HasPrefix(argument, "-") {
		return "", false
	}
	path, err := normalizeAuthorityRelativePath(argument, false)
	if err != nil || !isLikelyScopeTestPath(path) || !authorityAllowsPath(envelope, path, envelope.CreateRoots) {
		return "", false
	}
	if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(path))); err == nil || !os.IsNotExist(err) {
		return "", false
	}
	return path, true
}

// directMethodScopeProposal keeps the low-cost A0/A1 path available when the
// frozen request names exactly one existing implementation target. It uses
// only metadata and path names; it never opens broad source files to guess a
// scope. Anything ambiguous is deliberately handed to the temporary L2 method
// planner instead of asking the user to name technical files.
func directMethodScopeProposal(inspection aipruntime.ProjectInspection, draft contract.IntentDraft) (contract.MethodScopeProposal, bool) {
	query := strings.ToLower(strings.Join(append([]string{draft.RawRequest, draft.Goal}, intentRequirementText(draft)...), "\n"))
	writes := directNamedEditablePaths(inspection, query)
	if len(writes) == 0 {
		writes = make([]string, 0, 1)
	}
	for _, file := range inspection.Snapshot.Files {
		if len(writes) != 0 {
			break
		}
		path := filepath.ToSlash(file.Path)
		lower := strings.ToLower(path)
		base := strings.ToLower(filepath.Base(path))
		if isLikelyScopeTestPath(path) || !isLikelyScopeCodePath(path) {
			continue
		}
		if strings.Contains(query, lower) || strings.Contains(query, base) {
			writes = append(writes, path)
		}
	}
	writes = contract.NormalizeStrings(writes)
	if len(writes) == 0 {
		var candidates []string
		for _, file := range inspection.Snapshot.Files {
			path := filepath.ToSlash(file.Path)
			if !isLikelyScopeTestPath(path) && isLikelyScopeCodePath(path) {
				candidates = append(candidates, path)
			}
		}
		candidates = contract.NormalizeStrings(candidates)
		if len(candidates) == 1 {
			writes = candidates
		}
	}
	if len(writes) != 1 {
		return contract.MethodScopeProposal{}, false
	}
	reads := append([]string{}, writes...)
	for _, file := range inspection.Snapshot.Files {
		path := filepath.ToSlash(file.Path)
		if isLikelyScopeTestPath(path) && filepath.Dir(path) == filepath.Dir(writes[0]) {
			reads = append(reads, path)
		}
	}
	commandIDs := make([]string, 0, len(inspection.Commands))
	for _, command := range inspection.Commands {
		commandIDs = append(commandIDs, command.ID)
	}
	if len(commandIDs) == 0 {
		return contract.MethodScopeProposal{}, false
	}
	return contract.NormalizeMethodScopeProposal(contract.MethodScopeProposal{
		ReadPaths: reads, WritePaths: writes, CommandIDs: commandIDs,
		Reason: "one exact existing implementation target is named or mechanically unique",
	}), true
}

// directNamedEditablePaths permits a clear A0/A1 request to name one existing
// text asset such as README.md without widening the ordinary directory-wide
// source projection. Broader direct authority remains code-only; this narrow
// path is exact because the user named the target.
func directNamedEditablePaths(inspection aipruntime.ProjectInspection, query string) []string {
	paths := make([]string, 0, 1)
	for _, file := range inspection.Snapshot.Files {
		path := filepath.ToSlash(file.Path)
		if isLikelyScopeTestPath(path) || !isLikelyDirectEditablePath(path) || !pathNamedByRequest(query, path) {
			continue
		}
		paths = append(paths, path)
	}
	return contract.NormalizeStrings(paths)
}

func isLikelyDirectEditablePath(path string) bool {
	if isLikelyScopeCodePath(path) {
		return true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".txt", ".json", ".yaml", ".yml", ".toml", ".ini", ".html", ".css", ".sh", ".ps1":
		return true
	default:
		return false
	}
}

func pathNamedByRequest(query, path string) bool {
	path = strings.ToLower(filepath.ToSlash(path))
	base := strings.ToLower(filepath.Base(path))
	stem := strings.TrimSuffix(base, strings.ToLower(filepath.Ext(base)))
	return strings.Contains(query, path) || strings.Contains(query, base) || (stem != "" && strings.Contains(query, stem))
}

func isLikelyScopeTestPath(path string) bool {
	lower := strings.ToLower(filepath.ToSlash(path))
	base := filepath.Base(lower)
	return strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.go") || strings.Contains(base, ".test.") || strings.Contains(lower, "/test/") || strings.Contains(lower, "/tests/")
}

func isLikelyScopeCodePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go", ".py", ".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsx", ".rs", ".java", ".cs", ".cpp", ".c", ".h":
		return true
	default:
		return false
	}
}
