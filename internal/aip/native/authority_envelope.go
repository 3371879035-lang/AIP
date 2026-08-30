package native

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
	"reasonix/internal/shellparse"
)

const (
	authorityReadRootsLabel   = "aip authority read roots:"
	authorityWriteRootsLabel  = "aip authority write roots:"
	authorityCreateRootsLabel = "aip authority create roots:"
	authorityDenyRootsLabel   = "aip authority deny roots:"
)

// authorityEnvelopeFromRequest freezes directory-level authorization before a
// model has selected individual implementation files. It accepts optional
// explicit root declarations but otherwise grants the task root while keeping
// credentials, runtime state and previous experiment artifacts out of reach.
func authorityEnvelopeFromRequest(root, request string) (contract.AuthorityEnvelope, error) {
	absRoot, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil || absRoot == "" {
		return contract.AuthorityEnvelope{}, fmt.Errorf("invalid authority project root: %w", err)
	}
	envelope := contract.AuthorityEnvelope{
		ProjectRoot: absRoot,
		ReadRoots:   []string{"."},
		WriteRoots:  []string{"."},
		CreateRoots: []string{"."},
		DeniedRoots: []string{
			".git", ".env", ".aip", "node_modules", "__pycache__", ".pytest_cache",
			"artifacts", "aip-runs", "aip-sessions", "archive",
		},
		Permissions: []string{
			"read-authorized-source", "write-authorized-scope", "create-authorized-scope",
			"run-host-approved-verification",
		},
		RiskBounds: []string{"no-global-install", "no-external-write", "no-hidden-test-access"},
	}
	for _, rawLine := range strings.Split(strings.ReplaceAll(request, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(strings.ReplaceAll(rawLine, "\uff1a", ":"))
		lower := strings.ToLower(line)
		for _, item := range []struct {
			label string
			dest  *[]string
		}{
			{authorityReadRootsLabel, &envelope.ReadRoots},
			{authorityWriteRootsLabel, &envelope.WriteRoots},
			{authorityCreateRootsLabel, &envelope.CreateRoots},
			{authorityDenyRootsLabel, &envelope.DeniedRoots},
		} {
			if !strings.HasPrefix(lower, item.label) {
				continue
			}
			roots, parseErr := parseAuthorityRoots(strings.TrimSpace(line[len(item.label):]))
			if parseErr != nil {
				return contract.AuthorityEnvelope{}, parseErr
			}
			*item.dest = roots
		}
	}
	if target := freshExperimentTarget(request); target != "" {
		// A from-zero experiment may read the platform, but it may only create
		// and modify files in its new task directory. Other experiment siblings
		// are rejected structurally below; do not enumerate their names just to
		// deny them, because that would itself leak old work into AIP evidence.
		envelope.WriteRoots = []string{target}
		envelope.CreateRoots = []string{target}
	}
	return normalizeAuthorityEnvelope(envelope)
}

func parseAuthorityRoots(value string) ([]string, error) {
	parts := strings.Split(value, ",")
	if len(parts) == 0 {
		return nil, errors.New("authority root declaration is empty")
	}
	roots := make([]string, 0, len(parts))
	for _, value := range parts {
		root, err := normalizeAuthorityRelativePath(value, true)
		if err != nil {
			return nil, err
		}
		roots = append(roots, root)
	}
	roots = contract.NormalizeStrings(roots)
	if len(roots) == 0 {
		return nil, errors.New("authority root declaration is empty")
	}
	return roots, nil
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
	if len(envelope.ReadRoots) == 0 || len(envelope.WriteRoots) == 0 || len(envelope.CreateRoots) == 0 {
		return contract.AuthorityEnvelope{}, errors.New("authority envelope requires read, write and create roots")
	}
	return contract.NormalizeAuthorityEnvelope(envelope), nil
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

func freshExperimentTarget(request string) string {
	lower := strings.ToLower(strings.ReplaceAll(request, "\\", "/"))
	fresh := strings.Contains(lower, "from zero") || strings.Contains(lower, "from scratch") ||
		strings.Contains(request, "从零") || strings.Contains(request, "只在 experiments/") || strings.Contains(lower, "only in experiments/")
	if !fresh {
		return ""
	}
	for _, field := range strings.FieldsFunc(lower, func(r rune) bool {
		return r == ' ' || r == '\n' || r == '\r' || r == '\t' || r == ',' || r == ';' || r == ':' || r == '"' || r == '\'' || r == '`' || r == '，' || r == '。' || r == '；'
	}) {
		start := strings.Index(field, "experiments/")
		if start < 0 {
			continue
		}
		candidate := strings.Trim(field[start:], ".,;:!?）)】]")
		parts := strings.Split(candidate, "/")
		if len(parts) < 2 || strings.TrimSpace(parts[1]) == "" {
			continue
		}
		root := strings.Join(parts[:2], "/")
		if normalized, err := normalizeAuthorityRelativePath(root, false); err == nil {
			return normalized
		}
	}
	return ""
}

func authorityAllowsPath(envelope contract.AuthorityEnvelope, path string, roots []string) bool {
	clean, err := normalizeAuthorityRelativePath(path, false)
	if err != nil {
		return false
	}
	if authorityExcludesOtherExperiments(envelope, clean) {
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

func authorityExcludesOtherExperiments(envelope contract.AuthorityEnvelope, path string) bool {
	target := authorityExperimentTarget(envelope)
	if target == "" || !pathInsideAuthorityRoot(path, "experiments") {
		return false
	}
	return !pathInsideAuthorityRoot(path, target)
}

func authorityExperimentTarget(envelope contract.AuthorityEnvelope) string {
	for _, root := range envelope.CreateRoots {
		parts := strings.Split(filepath.ToSlash(root), "/")
		if len(parts) == 2 && parts[0] == "experiments" && strings.TrimSpace(parts[1]) != "" {
			return root
		}
	}
	return ""
}

// authorityMetadataDeniedRoots keeps old experiment names and contents out of
// the very first metadata-only inspection. The new target need not be listed
// yet: it is a create root and later exact-path checks establish its files.
func authorityMetadataDeniedRoots(envelope contract.AuthorityEnvelope) []string {
	denied := append([]string(nil), envelope.DeniedRoots...)
	if authorityExperimentTarget(envelope) != "" {
		denied = append(denied, "experiments")
	}
	return contract.NormalizeStrings(denied)
}

func pathInsideAuthorityRoot(path, root string) bool {
	root = filepath.ToSlash(filepath.Clean(root))
	if root == "." {
		return true
	}
	return path == root || strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/")
}

// applyDirectoryAuthorityRisk keeps a task from being blocked solely because
// an explicit directory-level user authorization covers more than eight
// source files. It does not waive any other high-risk reason and each changed
// path must still fit its matching read/write/create root.
func applyDirectoryAuthorityRisk(proposal contract.ScopeProposal, envelope contract.AuthorityEnvelope) contract.ScopeProposal {
	if proposal.Risk != contract.ScopeHigh || len(proposal.BlockedReasons) != 1 || proposal.BlockedReasons[0] != "more_than_8_write_paths" {
		return proposal
	}
	for _, path := range proposal.WritePaths {
		if !authorityAllowsPath(envelope, path, envelope.WriteRoots) {
			return proposal
		}
	}
	for _, path := range proposal.CreatePaths {
		if !authorityAllowsPath(envelope, path, envelope.CreateRoots) {
			return proposal
		}
	}
	proposal.Risk = contract.ScopeMedium
	proposal.BlockedReasons = nil
	return proposal
}

func approveScopeWithinAuthority(
	proposal contract.ScopeProposal,
	envelope contract.AuthorityEnvelope,
	approvedBy string,
	nonce string,
) (contract.ScopeProposal, contract.ScopeApproval, error) {
	proposal = applyDirectoryAuthorityRisk(proposal, envelope)
	approval, err := scope.Approve(proposal, approvedBy, nonce)
	return proposal, approval, err
}

func authorityMetadataPaths(inspection aipruntime.ProjectInspection, envelope contract.AuthorityEnvelope) []string {
	paths := make([]string, 0, len(inspection.Snapshot.Files))
	for _, file := range inspection.Snapshot.Files {
		if authorityAllowsPath(envelope, file.Path, envelope.ReadRoots) {
			paths = append(paths, file.Path)
		}
	}
	return contract.NormalizeStrings(paths)
}

// prepareExecutionWorkspace preserves the exact approved task snapshot while
// materializing the full project context already visible through the task's
// directory-level read authority. The extra files are context only: exact
// write and create authority remains owned by the ScopeProposal.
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
	if len(materializedPaths) == 0 {
		return aipruntime.PrepareEmptyRestrictedIsolatedWorkspace(sourceRoot, destination)
	}
	return aipruntime.PrepareRestrictedIsolatedWorkspace(sourceRoot, destination, materializedPaths)
}

// discoveryFromAuthorityEnvelope creates the low-ceremony execution view for
// a clear A0/A1 task. The user authorized a directory boundary, so the parent
// Agent may inspect and choose existing source files inside that boundary. It
// is still materialized into an isolated workspace and translated to an exact
// compatibility ScopeProposal for verification and receipts.
func discoveryFromAuthorityEnvelope(root string, envelope contract.AuthorityEnvelope, metadata aipruntime.ProjectInspection) (aipruntime.Discovery, error) {
	reads := authorityMetadataPaths(metadata, envelope)
	if len(reads) == 0 {
		return aipruntime.Discovery{}, errors.New("authority envelope contains no readable project files")
	}
	writes := make([]string, 0, len(reads))
	for _, path := range reads {
		if isLikelyScopeCodePath(path) && authorityAllowsPath(envelope, path, envelope.WriteRoots) {
			writes = append(writes, path)
		}
	}
	writes = contract.NormalizeStrings(writes)
	if len(writes) == 0 {
		return aipruntime.Discovery{}, errors.New("authority envelope has no existing writable source path")
	}
	inspection, err := aipruntime.InspectProjectPaths(root, reads)
	if err != nil {
		return aipruntime.Discovery{}, err
	}
	commands := append([]aipruntime.CommandSpec(nil), metadata.Commands...)
	if len(commands) == 0 {
		return aipruntime.Discovery{}, errors.New("verification-unavailable")
	}
	trustedCommands := make([]scope.TrustedCommand, 0, len(commands))
	commandIDs := make([]string, 0, len(commands))
	for _, command := range commands {
		trustedCommands = append(trustedCommands, scope.TrustedCommand{ID: command.ID, Command: command.Command})
		commandIDs = append(commandIDs, command.ID)
	}
	trusted := scope.TrustedContract{
		ProjectRoot: root, SnapshotSHA256: inspection.Snapshot.SHA256,
		ReadPaths: reads, WritePaths: writes, Commands: trustedCommands, ProtectedPaths: envelope.DeniedRoots,
	}
	candidate := scope.Candidate{
		ID: "scope-authority-envelope", ReadPaths: reads, WritePaths: writes, CommandIDs: commandIDs,
		EvidenceRefs: contract.NormalizeStrings(append([]string{"authority-envelope", "snapshot:" + inspection.Snapshot.SHA256}, reads...)),
	}
	proposal, err := scope.Propose(trusted, candidate)
	if err != nil {
		return aipruntime.Discovery{}, err
	}
	return aipruntime.Discovery{Snapshot: inspection.Snapshot, Trusted: trusted, Candidate: candidate, Commands: commands, EvidencePaths: proposal.ReadPaths}, nil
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
		if !authorityAllowsPath(envelope, path, envelope.ReadRoots) {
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
		executable := strings.ToLower(filepath.Base(static.Argv[0]))
		if !isAllowedMethodScopeVerificationExecutable(executable) {
			return nil, fmt.Errorf("method scope verification executable is not allowed: %s", executable)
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
// in a Host-approved static verification command. For Python unittest discovery
// it may derive one deterministic verifier-only target from an explicit start
// directory and filename pattern. Neither form widens Builder scope.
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
		if len(commandPaths) == 0 {
			if path, ok := newVerifierTestPathFromUnittestDiscovery(root, envelope, static.Argv); ok {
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

// newVerifierTestPathFromUnittestDiscovery permits a single verifier-owned
// public test for the narrowly parsed form `python -m unittest discover -s
// directory -p pattern`. This makes a greenfield verification command useful
// before production code exists without granting a directory or glob write to
// the Builder.
func newVerifierTestPathFromUnittestDiscovery(root string, envelope contract.AuthorityEnvelope, argv []string) (string, bool) {
	startDirectory, pattern, ok := unittestDiscoveryArguments(argv)
	if !ok {
		return "", false
	}
	startDirectory, err := normalizeAuthorityRelativePath(startDirectory, false)
	if err != nil {
		return "", false
	}
	for _, name := range []string{"test_aip_acceptance.py", "aip_acceptance_test.py"} {
		matches, err := path.Match(pattern, name)
		if err != nil || !matches {
			continue
		}
		target := path.Join(startDirectory, name)
		if !isLikelyScopeTestPath(target) || !authorityAllowsPath(envelope, target, envelope.CreateRoots) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(target))); err == nil || !os.IsNotExist(err) {
			continue
		}
		return target, true
	}
	return "", false
}

func unittestDiscoveryArguments(argv []string) (startDirectory, pattern string, ok bool) {
	if len(argv) < 6 || !isPythonVerificationExecutable(argv[0]) || argv[1] != "-m" || strings.ToLower(argv[2]) != "unittest" || strings.ToLower(argv[3]) != "discover" {
		return "", "", false
	}
	for index := 4; index+1 < len(argv); index++ {
		switch argv[index] {
		case "-s", "--start-directory":
			startDirectory = argv[index+1]
			index++
		case "-p", "--pattern":
			pattern = argv[index+1]
			index++
		}
	}
	return startDirectory, pattern, startDirectory != "" && pattern != ""
}

func isPythonVerificationExecutable(executable string) bool {
	name := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(filepath.Base(strings.TrimSpace(executable))), ".exe"), ".com")
	if name == "python" || name == "python3" {
		return true
	}
	if !strings.HasPrefix(name, "python3.") {
		return false
	}
	version := strings.TrimPrefix(name, "python3.")
	for _, value := range version {
		if value < '0' || value > '9' {
			return false
		}
	}
	return version != ""
}

func isAllowedMethodScopeVerificationExecutable(executable string) bool {
	name := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(executable)), ".exe"), ".com")
	switch name {
	case "python", "python3", "go", "node", "npm", "pnpm", "powershell", "pwsh":
		return true
	}
	if !strings.HasPrefix(name, "python3.") {
		return false
	}
	version := strings.TrimPrefix(name, "python3.")
	if version == "" {
		return false
	}
	for _, value := range version {
		if value < '0' || value > '9' {
			return false
		}
	}
	return true
}

// directMethodScopeProposal keeps the low-cost A0/A1 path available when the
// frozen request names exactly one existing implementation target. It uses
// only metadata and path names; it never opens broad source files to guess a
// scope. Anything ambiguous is deliberately handed to the temporary L2 method
// planner instead of asking the user to name technical files.
func directMethodScopeProposal(inspection aipruntime.ProjectInspection, draft contract.IntentDraft, methodHints ...string) (contract.MethodScopeProposal, bool) {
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
	verificationCommands := make([]string, 0, 1)
	if len(commandIDs) == 0 {
		command, ok := directLiteralReplacementVerification(draft, writes[0], methodHints...)
		if !ok {
			return contract.MethodScopeProposal{}, false
		}
		verificationCommands = append(verificationCommands, command)
	}
	return contract.NormalizeMethodScopeProposal(contract.MethodScopeProposal{
		ReadPaths: reads, WritePaths: writes, CommandIDs: commandIDs, VerificationCommands: verificationCommands,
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

// directLiteralReplacementVerification turns an explicit two-literal text
// replacement into a static pre-change failure oracle. It is deliberately
// limited to an exact named file and two inline literals so it cannot infer a
// broader implementation strategy on behalf of the parent Agent Loop.
func directLiteralReplacementVerification(draft contract.IntentDraft, path string, methodHints ...string) (string, bool) {
	inputs := append([]string{explicitIntentText(draft)}, methodHints...)
	literals := make([]string, 0, 2)
	seen := make(map[string]struct{}, 2)
	for _, input := range inputs {
		for _, literal := range orderedQuotedLiteralSegments(input) {
			literal = strings.TrimSpace(literal)
			if literal == "" || len(literal) > 128 || strings.ContainsAny(literal, "\r\n") || pathNamedByRequest(strings.ToLower(literal), path) {
				continue
			}
			if _, ok := seen[literal]; ok {
				continue
			}
			seen[literal] = struct{}{}
			literals = append(literals, literal)
		}
	}
	if len(literals) != 2 || literals[0] == literals[1] {
		return "", false
	}
	script := fmt.Sprintf("from pathlib import Path; p=Path(%s); s=p.read_text(encoding='utf-8'); assert %s not in s, %s; assert %s in s, %s", strconv.Quote(path), strconv.Quote(literals[0]), strconv.Quote("expected original literal remains"), strconv.Quote(literals[1]), strconv.Quote("expected replacement literal is missing"))
	command := "python -c " + strconv.Quote(script)
	if _, err := shellparse.ParseStaticCommand(command, shellparse.StaticCommandPolicy{}); err != nil {
		return "", false
	}
	return command, true
}

func orderedQuotedLiteralSegments(input string) []string {
	runes := []rune(input)
	segments := make([]string, 0, 4)
	for index := 0; index < len(runes); index++ {
		close, ok := quotedLiteralCloser(runes[index])
		if !ok {
			continue
		}
		start := index + 1
		for index = start; index < len(runes) && runes[index] != close; index++ {
		}
		if index < len(runes) {
			segments = append(segments, string(runes[start:index]))
		}
	}
	return segments
}

func quotedLiteralCloser(open rune) (rune, bool) {
	switch open {
	case '`', '\'', '"':
		return open, true
	case '‘':
		return '’', true
	case '“':
		return '”', true
	default:
		return 0, false
	}
}

// directGreenfieldMethodScopeProposal handles the narrow low-ceremony case in
// which the user has already named every new artifact and a static verification
// command. It is a compatibility projection, not part of FrozenTask: the
// parent Agent still receives directory-root authority and decides how to
// implement the task. Vague or broader new-project requests remain eligible
// for optional L2 method support.
func directGreenfieldMethodScopeProposal(draft contract.IntentDraft) (contract.MethodScopeProposal, []aipruntime.CommandSpec, bool) {
	input := explicitIntentText(draft)
	paths := explicitProjectFilePaths(input)
	if len(paths) == 0 || len(paths) > 4 {
		return contract.MethodScopeProposal{}, nil, false
	}
	hasCode, hasTest := false, false
	for _, path := range paths {
		hasCode = hasCode || isLikelyScopeCodePath(path)
		hasTest = hasTest || isLikelyScopeTestPath(path)
	}
	if !hasCode || !hasTest {
		return contract.MethodScopeProposal{}, nil, false
	}
	for _, candidate := range inlineCodeSegments(input) {
		proposal := contract.MethodScopeProposal{
			CreatePaths:          paths,
			VerificationCommands: []string{candidate},
			Reason:               "user named the complete create-only artifact set and a static verification command",
		}
		commands, err := methodScopeCommands(proposal, nil)
		if err == nil && len(commands) == 1 {
			return contract.NormalizeMethodScopeProposal(proposal), commands, true
		}
	}
	return contract.MethodScopeProposal{}, nil, false
}

func explicitIntentText(draft contract.IntentDraft) string {
	parts := []string{draft.RawRequest, draft.Goal}
	for _, requirement := range draft.Requirements {
		parts = append(parts, requirement.Description)
	}
	parts = append(parts, draft.ObservableOutcomes...)
	return strings.Join(parts, "\n")
}

func explicitProjectFilePaths(input string) []string {
	paths := make([]string, 0, 4)
	for _, value := range strings.FieldsFunc(input, explicitIntentTokenBoundary) {
		value = strings.TrimSpace(value)
		if !looksLikeExplicitProjectFile(value) {
			continue
		}
		path, err := normalizeAuthorityRelativePath(value, false)
		if err != nil {
			continue
		}
		paths = append(paths, path)
	}
	return contract.NormalizeStrings(paths)
}

func explicitIntentTokenBoundary(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("`'\"\u201c\u201d\u2018\u2019,;:!?\uff0c\u3002\uff1b\uff1a\uff01\uff1f()[]{}<>()\uff08\uff09\u3010\u3011\u300a\u300b", r)
}

func looksLikeExplicitProjectFile(value string) bool {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\\", "/"))
	if value == "" || strings.Contains(value, ":") || strings.HasPrefix(value, "/") || strings.Contains(value, "../") || value == ".." {
		return false
	}
	switch strings.ToLower(filepath.Ext(value)) {
	case ".go", ".py", ".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsx", ".rs", ".java", ".cs", ".cpp", ".c", ".h", ".md", ".txt", ".json", ".yaml", ".yml", ".toml", ".ini", ".html", ".css", ".sh", ".ps1":
		return true
	default:
		return false
	}
}

func inlineCodeSegments(input string) []string {
	parts := strings.Split(input, "`")
	segments := make([]string, 0, len(parts)/2)
	for i := 1; i < len(parts); i += 2 {
		if value := strings.TrimSpace(parts[i]); value != "" {
			segments = append(segments, value)
		}
	}
	return contract.NormalizeStrings(segments)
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
