package coordinator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/0cv/herdr-mobile-relay/internal/herdr"
	"github.com/0cv/herdr-mobile-relay/internal/hermesprofiles"
	"github.com/0cv/herdr-mobile-relay/internal/pathidentity"
	"github.com/0cv/herdr-mobile-relay/internal/profiles"
)

const (
	// agentStartProcessTimeoutMS caps the --timeout handed to a single
	// `herdr agent start`. The effective value is the caller's remaining
	// budget, so a retry can never ask Herdr to outlive the request.
	agentStartProcessTimeoutMS = 30000
	// agentStartResponseReserve keeps the startup work ahead of the command
	// deadline, so a failure is classified precisely instead of surfacing as a
	// context timeout the phone cannot act on.
	agentStartResponseReserve = 5 * time.Second
	customAgentPollInterval   = 250 * time.Millisecond
	// agentStartRetryInitial and agentStartRetryMax bound the wait between
	// start attempts while Herdr refuses the freshly created pane: its shell
	// has not reached a prompt yet. Herdr answers agent_pane_busy in about a
	// millisecond, before its own --timeout applies, and every attempt forks a
	// subprocess through an 8-slot semaphore shared with every other pane
	// command. The interval therefore grows instead of polling flat out.
	agentStartRetryInitial = 50 * time.Millisecond
	agentStartRetryMax     = 1500 * time.Millisecond
)

var agentNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

const maxPanelNameRunes = 128

func validatePanelName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || utf8.RuneCountInString(name) > maxPanelNameRunes || strings.ContainsFunc(name, unicode.IsControl) {
		return "", errors.New("name must be 1 to 128 characters without control characters")
	}
	return name, nil
}

func slugifyAgentHandlePart(value string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(value)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
			prevDash = false
		case r == '-':
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		default:
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-_")
}

// deriveHerdrAgentHandle maps a user-facing panel label (which may contain
// Unicode, uppercase letters, spaces, or leading digits) to a unique live
// Herdr agent handle matching `[a-z][a-z0-9_-]{0,31}`. Existing valid ASCII
// handles are kept verbatim when unused so callers remain backward-compatible.
func deriveHerdrAgentHandle(displayName, profileID string, panes []herdr.Pane) string {
	used := make(map[string]bool, len(panes))
	for _, pane := range panes {
		if pane.Name != "" {
			used[pane.Name] = true
		}
	}
	if agentNamePattern.MatchString(displayName) && !used[displayName] {
		return displayName
	}
	prefix := slugifyAgentHandlePart(profileID)
	if prefix == "" || prefix[0] < 'a' || prefix[0] > 'z' {
		prefix = "agent"
	}
	if len(prefix) > 12 {
		prefix = strings.TrimRight(prefix[:12], "-_")
		if prefix == "" || prefix[0] < 'a' || prefix[0] > 'z' {
			prefix = "agent"
		}
	}
	slug := slugifyAgentHandlePart(displayName)
	var base string
	switch {
	case slug == "":
		sum := sha256.Sum256([]byte(displayName))
		base = prefix + "-" + hex.EncodeToString(sum[:])[:6]
	case slug[0] >= 'a' && slug[0] <= 'z':
		base = slug
	default:
		base = prefix + "-" + slug
	}
	if len(base) > 32 {
		base = strings.TrimRight(base[:32], "-_")
		if base == "" || base[0] < 'a' || base[0] > 'z' {
			base = prefix
		}
	}
	if !used[base] && agentNamePattern.MatchString(base) {
		return base
	}
	for suffixNum := 2; ; suffixNum++ {
		suffix := "-" + strconv.Itoa(suffixNum)
		maxBase := 32 - len(suffix)
		trimmed := base
		if len(trimmed) > maxBase {
			trimmed = strings.TrimRight(trimmed[:maxBase], "-_")
			if trimmed == "" || trimmed[0] < 'a' || trimmed[0] > 'z' {
				trimmed = prefix
				if len(trimmed) > maxBase {
					trimmed = trimmed[:maxBase]
				}
			}
		}
		candidate := trimmed + suffix
		if !used[candidate] && agentNamePattern.MatchString(candidate) {
			return candidate
		}
	}
}

type StartRequest struct {
	ProfileID   string
	WorkspaceID string
	Name        string
	Cwd         string
	Prompt      string
	AgentArgs   []string
	// HermesProfile is the Hermes Agent profile (`hermes -p <name>`) the launch
	// should select. It is empty for every other agent kind, and for a Hermes
	// launch that did not pick one at all; both start the default profile.
	HermesProfile string
}

type StartResult struct {
	Identity    LaunchIdentity `json:"-"`
	PaneID      string         `json:"pane_id"`
	Name        string         `json:"name"`
	Cwd         string         `json:"cwd"`
	WorkspaceID string         `json:"workspace_id,omitempty"`
}

type Lifecycle struct {
	state        *State
	herdr        *herdr.Client
	profiles     *profiles.Resolver
	home         string
	waitForRetry func(context.Context, time.Duration) bool
}

func NewLifecycle(client *herdr.Client, resolver *profiles.Resolver) *Lifecycle {
	home, _ := os.UserHomeDir()
	return &Lifecycle{herdr: client, profiles: resolver, home: home}
}

func (l *Lifecycle) ValidateStart(request StartRequest) (profiles.Profile, StartRequest, error) {
	profile, ok := l.profiles.Profile(request.ProfileID)
	if !ok {
		return profiles.Profile{}, request, errors.New("profile_id is not available")
	}
	// A Hermes profile is a property of the Hermes launcher, not of the pane:
	// `hermes -p x` is the only thing the relay can do with it, so any other
	// kind that carried the field would have its value silently ignored.
	// Rejecting here keeps the phone honest instead of starting a different
	// agent than the form showed.
	if request.HermesProfile != "" {
		if profile.Kind != "hermes" {
			return profiles.Profile{}, request, errors.New("hermes_profile is only valid for Hermes agents")
		}
		if !hermesprofiles.Valid(request.HermesProfile) {
			return profiles.Profile{}, request, fmt.Errorf("hermes_profile must match %s", hermesprofiles.NamePattern)
		}
		// Existence is checked before any pane is created: `hermes` would
		// otherwise fail inside the new terminal, leaving the user a dead
		// pane to clean up and no obvious cause.
		if !hermesprofiles.Exists(l.home, request.HermesProfile) {
			return profiles.Profile{}, request, fmt.Errorf("hermes profile %q is not installed on this computer", request.HermesProfile)
		}
	}
	name, err := validatePanelName(request.Name)
	if err != nil {
		return profiles.Profile{}, request, err
	}
	request.Name = name
	if len([]rune(request.Prompt)) > promptMaxChars {
		return profiles.Profile{}, request, errors.New("prompt exceeds maximum length")
	}
	if _, err := request.launchArgs(profile.Kind); err != nil {
		return profiles.Profile{}, request, err
	}
	request.AgentArgs = append([]string(nil), request.AgentArgs...)
	cwd, err := resolveProjectCwd(request.Cwd)
	if err != nil {
		return profiles.Profile{}, request, err
	}
	request.Cwd = cwd
	return profile, request, nil
}

func (l *Lifecycle) Start(ctx context.Context, profile profiles.Profile, request StartRequest) (result StartResult, resultErr error) {
	agentArgs, err := request.launchArgs(profile.Kind)
	if err != nil {
		return StartResult{}, err
	}
	expectedTerminal := ""
	if l.state != nil {
		snapshot := l.state.beginLaunch()
		defer func() {
			if resultErr == nil && result.PaneID != "" {
				result.Identity = l.state.finishLaunch(snapshot, result.PaneID)
				if expectedTerminal != "" {
					if result.Identity.TerminalID != "" && result.Identity.TerminalID != expectedTerminal {
						result.Identity.Valid = false
					}
					result.Identity.TerminalID = expectedTerminal
				}
			}
		}()
	}

	deadline, ok := ctx.Deadline()
	if !ok {
		return StartResult{}, errors.New("agent start requires an absolute deadline")
	}
	startupDeadline := deadline.Add(-agentStartResponseReserve)
	if !time.Now().Before(startupDeadline) {
		return StartResult{}, herdr.ErrNotStarted
	}
	startupCtx, cancel := context.WithDeadline(ctx, startupDeadline)
	defer cancel()

	inventory, err := l.herdr.GetInventory(startupCtx)
	if err != nil {
		return StartResult{}, err
	}
	workspaces, err := l.herdr.WorkspaceList(startupCtx)
	if err != nil {
		return StartResult{}, err
	}
	workspaceID := request.WorkspaceID
	if workspaceID != "" {
		if err := l.checkLaunchWorkspace(startupCtx, workspaces, workspaceID, request.Cwd); err != nil {
			return StartResult{}, err
		}
	}
	preferredHandle := deriveHerdrAgentHandle(request.Name, profile.ID, nil)
	agentHandle := deriveHerdrAgentHandle(request.Name, profile.ID, inventory.Panes)
	if existing := l.reconcileExisting(inventory.Panes, profile.ID, request, preferredHandle, agentArgs); existing.PaneID != "" {
		expectedTerminal = existing.TerminalID
		return StartResult{PaneID: existing.PaneID, Name: request.Name, Cwd: request.Cwd, WorkspaceID: request.WorkspaceID}, nil
	}
	if workspaceID == "" {
		workspaceID = SelectWorkspaceForCwd(request.Cwd, inventory.Panes, workspaces, l.home)
	}

	target, err := l.createTarget(startupCtx, workspaceID, request.Name, request.Cwd)
	if err != nil {
		return StartResult{}, err
	}

	result = StartResult{PaneID: target.PaneID, Name: request.Name, Cwd: request.Cwd, WorkspaceID: target.WorkspaceID}
	panes, err := l.herdr.PaneList(startupCtx)
	if err != nil {
		return result, fmt.Errorf("verify new terminal: %w", err)
	}
	var ownership profiles.PaneIdentity
	for _, pane := range panes {
		if pane.ID == target.PaneID {
			ownership = profiles.PaneIdentity{PaneID: pane.ID, TerminalID: pane.TerminalID, TabID: pane.TabID, WorkspaceID: pane.WorkspaceID}
			break
		}
	}
	expectedTerminal = ownership.TerminalID
	if ownership.TerminalID == "" {
		return result, errors.New("cannot verify the new terminal; agent was not started")
	}
	if err := l.profiles.BeginLaunchOwnership(ownership, profile.ID, agentArgs...); err != nil {
		return result, err
	}
	startErr := l.startInTargetWithHandle(startupCtx, profile, request, agentHandle, target.PaneID)
	if startErr != nil {
		// The target stays open. Herdr created it, so closing it would destroy
		// the workspace the user asked for and leave nothing to retry into. An
		// uncertain dispatch may also have left an agent running in it, and
		// the phone is told to review that agent before retrying.
		return result, startErr
	}

	if err := l.profiles.RememberVerified(ownership, profile.ID, agentArgs...); err != nil {
		return result, partiallyApplied("agent started but profile ownership could not be saved", err)
	}
	return result, nil
}

func (l *Lifecycle) createTarget(ctx context.Context, workspaceID, label, cwd string) (*herdr.CreateResult, error) {
	if workspaceID != "" {
		return l.herdr.TabCreate(ctx, workspaceID, cwd, label)
	}
	workspaceLabel := filepath.Base(cwd)
	if workspaceLabel == "." || workspaceLabel == string(filepath.Separator) || workspaceLabel == "" {
		workspaceLabel = "workspace"
	}
	result, err := l.herdr.WorkspaceCreate(ctx, cwd, workspaceLabel)
	if err != nil {
		return nil, err
	}
	if result.TabID == "" {
		return result, nil
	}
	if err := l.herdr.TabRename(ctx, result.TabID, label); err != nil {
		_ = l.herdr.StopPane(ctx, result.PaneID)
		return nil, fmt.Errorf("label new tab: %w", err)
	}
	return result, nil
}

func (l *Lifecycle) startInTarget(ctx context.Context, profile profiles.Profile, request StartRequest, paneID string) error {
	return l.startInTargetWithHandle(ctx, profile, request, deriveHerdrAgentHandle(request.Name, profile.ID, nil), paneID)
}

func (l *Lifecycle) startInTargetWithHandle(ctx context.Context, profile profiles.Profile, request StartRequest, handle, paneID string) error {
	name := handle
	if !agentNamePattern.MatchString(name) {
		name = deriveHerdrAgentHandle(request.Name, profile.ID, nil)
	}
	agentArgs, err := request.launchArgs(profile.Kind)
	if err != nil {
		return err
	}
	if profile.Kind != "" {
		return l.startKindAgent(ctx, profile.Kind, name, paneID, agentArgs)
	}
	if len(profile.Argv) == 0 {
		return errors.New("profile has no executable argv")
	}
	argv := append(append([]string(nil), profile.Argv...), agentArgs...)
	if err := l.herdr.PaneRun(ctx, paneID, argv); err != nil {
		return err
	}
	ticker := time.NewTicker(customAgentPollInterval)
	defer ticker.Stop()
	for {
		info, err := l.herdr.AgentGet(ctx, paneID)
		if err == nil && (info.Running || info.Status != "") {
			if err := l.herdr.RenameAgent(ctx, paneID, name); err != nil {
				return partiallyApplied("custom agent was already started", err)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			// PaneRun completed successfully, so the profile command was
			// dispatched even though its eventual agent state is unknown.
			return fmt.Errorf("%w: wait for custom agent: %v", herdr.ErrDispatchedUnknown, ctx.Err())
		case <-ticker.C:
		}
	}
}

func (request StartRequest) launchArgs(kind string) ([]string, error) {
	args, err := hermesProfileArgs(request.HermesProfile)
	if err != nil {
		return nil, err
	}
	user := request.AgentArgs
	if kind == "codex" {
		user = codexLaunchArgs(user, runtime.GOOS)
	}
	args = append(args, user...)
	if err := profiles.ValidateLaunchArgs(args); err != nil {
		return nil, err
	}
	return args, nil
}

// startKindAgent retries while Herdr refuses the target pane. A pane created
// milliseconds earlier is still running shell startup, and Herdr rejects the
// start with agent_pane_busy before its own --timeout window opens, so the
// timeout the relay passes cannot cover it. The refusal proves nothing ran,
// which makes the retry safe.
func (l *Lifecycle) startKindAgent(ctx context.Context, kind, name, paneID string, agentArgs []string) error {
	wait := l.waitForRetry
	if wait == nil {
		wait = waitForAgentRetry
	}
	return retryAgentStart(ctx, func() error {
		_, err := l.herdr.StartAgent(ctx, name, kind, paneID, remainingTimeoutMS(ctx), agentArgs...)
		return err
	}, wait)
}

// hermesProfileArgs is the agent-side argv that selects a Hermes profile.
// `-p default` is passed when the phone names default explicitly: hermes
// resolves it to the root home, and sending the choice unchanged keeps the
// start command identical to what the user picked. An empty value means the
// launch never chose, so no -p is sent and hermes applies its own default.
//
// The name is re-checked here even though ValidateStart already did: this is
// the last frame before it becomes argv, and a name that cannot be a profile
// must never reach the command line. A name that fails the check is an error
// rather than a silent nil: dropping -p would start Hermes on whatever profile
// is sticky on the host, which is a different agent than the user asked for.
func hermesProfileArgs(name string) ([]string, error) {
	if name == "" {
		return nil, nil
	}
	if !hermesprofiles.Valid(name) {
		return nil, fmt.Errorf("hermes_profile %q must match %s", name, hermesprofiles.NamePattern)
	}
	return []string{"-p", name}, nil
}

func retryAgentStart(ctx context.Context, start func() error, wait func(context.Context, time.Duration) bool) error {
	delay := agentStartRetryInitial
	for {
		err := start()
		if err == nil || !herdr.IsTransientRefused(err) {
			return err
		}
		if !wait(ctx, delay) {
			return err
		}
		delay = min(delay*2, agentStartRetryMax)
	}
}

func waitForAgentRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// remainingTimeoutMS is the budget the caller still holds. Handing Herdr a
// fixed timeout would let one attempt outlive the request, so a retry could
// never run; it would also outlive the phone's own deadline.
func remainingTimeoutMS(ctx context.Context) int {
	deadline, ok := ctx.Deadline()
	if !ok {
		return agentStartProcessTimeoutMS
	}
	remaining := time.Until(deadline).Milliseconds()
	if remaining <= 0 {
		return 0
	}
	return int(min(remaining, agentStartProcessTimeoutMS))
}

func (l *Lifecycle) reconcileExisting(panes []herdr.Pane, profileID string, request StartRequest, handle string, agentArgs []string) profiles.PaneIdentity {
	for _, pane := range panes {
		if pane.Name != request.Name && pane.TabLabel != request.Name && (handle == "" || pane.Name != handle) {
			continue
		}
		cwd, err := filepath.EvalSymlinks(pane.Cwd)
		if err != nil || !pathidentity.SameDirectory(cwd, request.Cwd) {
			continue
		}
		if request.WorkspaceID != "" && pane.WorkspaceID != request.WorkspaceID {
			continue
		}
		target := profiles.PaneIdentity{PaneID: pane.ID, TerminalID: pane.TerminalID, TabID: pane.TabID, WorkspaceID: pane.WorkspaceID}
		if l.profiles.OwnsTarget(target, profileID, agentArgs...) {
			return target
		}
	}
	return profiles.PaneIdentity{}
}

// Use the same directory source as the workspace list shown to clients. An ID
// alone is not proof that the project still points to the selected directory.
func (l *Lifecycle) checkLaunchWorkspace(ctx context.Context, workspaces []herdr.Workspace, id, cwd string) error {
	w, ok := workspaceByID(workspaces, id)
	if !ok {
		return errors.New("workspace is unavailable")
	}
	dir := workspaceDirectory(w)
	if dir == "" {
		// Tab inventory is optional in the poller as well; pane evidence is required.
		tabs, _ := l.herdr.TabList(ctx)
		panes, err := l.herdr.PaneList(ctx)
		if err != nil {
			return err
		}
		selected := []herdr.Workspace{w}
		hydrateWorkspaceCwds(selected, tabs, panes)
		dir = selected[0].Cwd
	}
	resolved, err := resolveProjectCwd(dir)
	if err != nil || !pathidentity.SameDirectory(resolved, cwd) {
		return errors.New("workspace directory has changed or is unavailable; refresh the workspace list")
	}
	return nil
}

func resolveProjectCwd(raw string) (string, error) {
	if !filepath.IsAbs(raw) || strings.HasPrefix(filepath.ToSlash(raw), "//") || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", errors.New("cwd must be an absolute local directory on the Relay computer")
	}
	resolved, err := filepath.EvalSymlinks(raw)
	if err != nil || strings.HasPrefix(filepath.ToSlash(resolved), "//") {
		return "", errors.New("cwd is not an accessible local directory")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", errors.New("cwd is not an accessible directory")
	}
	return resolved, nil
}

// SelectWorkspaceForCwd freezes the label/exclusive/majority heuristic used by
// the Python reference. Ambiguous candidates deliberately return no match.
func SelectWorkspaceForCwd(cwd string, panes []herdr.Pane, workspaces []herdr.Workspace, home string) string {
	target, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return ""
	}
	type counts struct{ matching, total int }
	byWorkspace := make(map[string]counts)
	for _, pane := range panes {
		if pane.WorkspaceID == "" {
			continue
		}
		count := byWorkspace[pane.WorkspaceID]
		count.total++
		paneCwd, err := filepath.EvalSymlinks(pane.Cwd)
		if err == nil && pathidentity.SameDirectory(paneCwd, target) {
			count.matching++
		}
		byWorkspace[pane.WorkspaceID] = count
	}
	candidates := make(map[string]bool)
	for workspaceID, count := range byWorkspace {
		if count.matching > 0 {
			candidates[workspaceID] = true
		}
	}
	if len(candidates) == 0 {
		return ""
	}

	labels := map[string]bool{filepath.Base(target): true}
	if resolvedHome, err := filepath.EvalSymlinks(home); err == nil && target == resolvedHome {
		labels["~"] = true
	}
	var labelled []string
	for _, workspace := range workspaces {
		if candidates[workspace.ID] && labels[workspace.Label] {
			labelled = append(labelled, workspace.ID)
		}
	}
	if len(labelled) == 1 {
		return labelled[0]
	}

	var exclusive []string
	for workspaceID := range candidates {
		count := byWorkspace[workspaceID]
		if count.matching == count.total {
			exclusive = append(exclusive, workspaceID)
		}
	}
	if len(exclusive) == 1 {
		return exclusive[0]
	}

	var majority []string
	for workspaceID := range candidates {
		count := byWorkspace[workspaceID]
		if count.matching*2 > count.total {
			majority = append(majority, workspaceID)
		}
	}
	if len(majority) == 1 {
		return majority[0]
	}
	return ""
}
