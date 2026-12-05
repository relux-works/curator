package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/relux-works/curator/internal/config"
	"github.com/relux-works/curator/internal/envprofile"
	"github.com/relux-works/curator/internal/envregistry"
)

// profileUseUsage prints the two defined profile-use forms with the
// environment alias rule.
func (c cli) profileUseUsage() {
	_, _ = fmt.Fprintln(c.stderr, "curator: profile use <name> [--env <env-id>] [--target <target-id>] [--takeover] | profile use --clear --env <env-id>|--target <target-id> [--takeover]")
	_, _ = fmt.Fprintln(c.stderr, envAliasUsage)
}

// cmdProfile dispatches the profile family (cli/curator.md): install,
// import, list, use, update, remove, sync, compose, mcp, exec.
func (c cli) cmdProfile(args []string) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(c.stderr, "curator: profile needs a subcommand: install | import | list | use | update | remove | sync | compose | mcp | graph | exec")
		return exitUsage
	}
	if args[0] == "graph" {
		return c.cmdProfileGraph(args[1:])
	}
	if wantsHelp(args) {
		_, _ = fmt.Fprint(c.stdout, "usage: curator profile <install|import|list|use|update|remove|sync|compose|mcp|graph|exec> [flags]\n\nUses built-in defaults when no config file exists ("+configNotFoundHint+").\n")
		return exitOK
	}
	cfg, code := c.loadConfig()
	if code != exitOK {
		return code
	}
	switch args[0] {
	case "mcp":
		return c.cmdProfileMCP(cfg, args[1:])
	case "install":
		return c.cmdProfileInstall(cfg, args[1:])
	case "import":
		return c.cmdProfileImport(cfg, args[1:])
	case "list":
		return c.cmdProfileList(cfg, args[1:])
	case "use":
		return c.cmdProfileUse(cfg, args[1:])
	case "update":
		return c.cmdProfileUpdate(cfg, args[1:])
	case "remove":
		return c.cmdProfileRemove(cfg, args[1:])
	case "sync":
		return c.cmdProfileSync(cfg, args[1:])
	case "compose":
		return c.cmdProfileCompose(cfg, args[1:])
	case "exec":
		return c.cmdProfileExec(cfg, args[1:])
	}
	_, _ = fmt.Fprintf(c.stderr, "curator: unknown profile subcommand %q\n", args[0])
	return exitUsage
}

// cmdProfileImport implements `profile import [--as <name>] [--allow-lossy]
// [--use]` (cli/curator.md, environments §9.6): it reassembles the section
// 9.5 inventory into a context-package-shaped directory and installs it
// through the ordinary path pipeline. Machine configuration never
// pre-records consent: only the per-operation flag proceeds past a lossy
// classification.
func (c cli) cmdProfileImport(cfg *config.Config, args []string) int {
	flags := c.newFlagSet("profile import")
	as := flags.String("as", "", "profile name (default: imported)")
	allowLossy := flags.Bool("allow-lossy", false, "proceed past a lossy classification, re-reporting the loss list as warnings")
	use := flags.Bool("use", false, "activate the installed profile")
	positional, err := parseInterspersed(flags, args)
	if err != nil || len(positional) != 0 {
		_, _ = fmt.Fprintln(c.stderr, "curator: profile import [--as <name>] [--allow-lossy] [--use]")
		return exitUsage
	}
	policy := envprofile.PolicyFromConfig(cfg)
	// The §2.3 surfacing rows print to stdout during the operation —
	// after the audit gate passes, before the lock is published — so
	// Info.Surfacing stays empty and nothing prints twice.
	info, activated, updated, err := envprofile.Import(cfg.Home(), envprofile.ImportOptions{
		As: *as, AllowLossy: *allowLossy, Use: *use, Policy: policy,
		SurfacingSink: c.stdout,
	})
	for _, warning := range info.Warnings {
		_, _ = fmt.Fprintln(c.stderr, "warning:", warning)
	}
	for _, result := range info.Activation {
		printEntryResult(c, result)
	}
	if err != nil {
		if info.ActivationAttempted && info.Name != "" {
			_, _ = fmt.Fprintf(c.stdout, "installed profile %s (lock %s), not activated; fix and run 'curator profile use %s'\n", info.Name, info.LockHash, info.Name)
		}
		_, _ = fmt.Fprintln(c.stderr, "curator:", err)
		return exitFail
	}
	activeRoot, rootErr := envprofile.MaterializeCommandRoot(context.Background(), cfg.Home(), info.Name, policy, envprofile.CommandRootOptions{})
	if rootErr != nil {
		_, _ = fmt.Fprintln(c.stderr, "curator:", rootErr)
		return exitFail
	}
	if activeRoot != nil {
		_, _ = fmt.Fprintf(c.stdout, "materialized command root for %s at %s\n", info.Name, activeRoot.Root)
	}
	root, _ := info.Lock.RootMember()
	switch {
	case updated:
		_, _ = fmt.Fprintf(c.stdout, "updated profile %s (lock %s)\n", info.Name, info.LockHash)
	case activated:
		_, _ = fmt.Fprintf(c.stdout, "installed and activated profile %s (root %s %s, lock %s)\n", info.Name, root.Name, root.Version, info.LockHash)
	default:
		_, _ = fmt.Fprintf(c.stdout, "installed profile %s (root %s %s, lock %s); activate with 'curator profile use %s'\n", info.Name, root.Name, root.Version, info.LockHash, info.Name)
	}
	if !updated {
		_, _ = fmt.Fprintln(c.stdout, "Next: run with this profile:")
		_, _ = fmt.Fprintf(c.stdout, "  curator profile exec %s --env <env-id> -- <command>\n", info.Name)
		_, _ = fmt.Fprintf(c.stdout, "  curator run <env-id> --profile %s   (with curator-run installed)\n", info.Name)
		if activeRoot != nil {
			_, _ = fmt.Fprintf(c.stdout, "  curator profile exec %s -- <tool>   (run profile tools directly)\n", info.Name)
		}
	}
	return exitOK
}

func (c cli) cmdProfileInstall(cfg *config.Config, args []string) int {
	flags := c.newFlagSet("profile install")
	directory := flags.String("directory", "", "directory within a git snapshot")
	rng := flags.String("range", "", "version range over tags")
	tag := flags.String("tag", "", "exact version tag")
	revision := flags.String("revision", "", "exact commit")
	as := flags.String("as", "", "profile name (default: the root package name)")
	use := flags.Bool("use", false, "activate the installed profile")
	takeover := flags.Bool("takeover", false, "take over the unmanaged files the install would write")
	confirmSystemDelta := flags.Bool("confirm-system-delta", false, "confirm system-module or MCP declaration changes on reinstall")
	positional, err := parseInterspersed(flags, args)
	if err != nil || len(positional) != 1 {
		_, _ = fmt.Fprintln(c.stderr, "curator: profile install <git-url|path> [--directory <dir>] [--range <range>|--tag <tag>|--revision <commit>] [--as <name>] [--use] [--takeover] [--confirm-system-delta]")
		return exitUsage
	}
	policy := envprofile.PolicyFromConfig(cfg)
	policy.Takeover = *takeover
	// The §2.3 surfacing rows print to stdout during the operation —
	// after the audit gate passes, before the lock is published or any
	// surface is (re-)materialized — so Info.Surfacing stays empty and
	// nothing prints twice.
	info, activated, updated, err := envprofile.Install(cfg.Home(), envprofile.InstallOptions{
		Operand: positional[0], Directory: *directory,
		Range: *rng, Tag: *tag, Revision: *revision, As: *as, Use: *use,
		Policy: policy, SurfacingSink: c.stdout, WarningSink: c.stderr, ConfirmSystemDelta: *confirmSystemDelta,
	})
	for _, result := range info.Activation {
		printEntryResult(c, result)
	}
	if err != nil {
		// Activation can fail before materializeScope returns per-adapter
		// results (for example, a locked current-profile refusal). Report
		// durable registration only when activation was actually attempted.
		if info.Name != "" && info.ActivationAttempted {
			verb := "installed"
			if updated {
				verb = "updated"
			}
			_, _ = fmt.Fprintf(c.stdout, "%s profile %s (lock %s), not activated; fix and run 'curator profile use %s'\n", verb, info.Name, info.LockHash, info.Name)
		}
		_, _ = fmt.Fprintln(c.stderr, "curator:", err)
		return exitFail
	}
	activeRoot, rootErr := envprofile.MaterializeCommandRoot(context.Background(), cfg.Home(), info.Name, policy, envprofile.CommandRootOptions{})
	if rootErr != nil {
		_, _ = fmt.Fprintln(c.stderr, "curator:", rootErr)
		return exitFail
	}
	if activeRoot != nil {
		_, _ = fmt.Fprintf(c.stdout, "materialized command root for %s at %s\n", info.Name, activeRoot.Root)
	}
	root, _ := info.Lock.RootMember()
	switch {
	case updated:
		_, _ = fmt.Fprintf(c.stdout, "updated profile %s (lock %s)\n", info.Name, info.LockHash)
	case activated:
		_, _ = fmt.Fprintf(c.stdout, "installed and activated profile %s (root %s %s, lock %s)\n", info.Name, root.Name, root.Version, info.LockHash)
	default:
		_, _ = fmt.Fprintf(c.stdout, "installed profile %s (root %s %s, lock %s); activate with 'curator profile use %s'\n", info.Name, root.Name, root.Version, info.LockHash, info.Name)
	}
	if !updated {
		_, _ = fmt.Fprintln(c.stdout, "Next: run with this profile:")
		_, _ = fmt.Fprintf(c.stdout, "  curator profile exec %s --env <env-id> -- <command>\n", info.Name)
		_, _ = fmt.Fprintf(c.stdout, "  curator run <env-id> --profile %s   (with curator-run installed)\n", info.Name)
		if activeRoot != nil {
			_, _ = fmt.Fprintf(c.stdout, "  curator profile exec %s -- <tool>   (run profile tools directly)\n", info.Name)
		}
	}
	return exitOK
}

func (c cli) cmdProfileList(cfg *config.Config, args []string) int {
	if len(args) != 0 {
		_, _ = fmt.Fprintln(c.stderr, "curator: profile list takes no arguments")
		return exitUsage
	}
	profiles, err := envprofile.ListWithPolicy(cfg.Home(), envprofile.PolicyFromConfig(cfg))
	if err != nil {
		_, _ = fmt.Fprintln(c.stderr, "curator:", err)
		return exitFail
	}
	machine, err := envprofile.Current(cfg.Home())
	if err != nil {
		_, _ = fmt.Fprintln(c.stderr, "curator:", err)
		return exitFail
	}
	for _, info := range profiles {
		root, _ := info.Lock.RootMember()
		requirement := info.Source.Req.Range
		form := "range"
		if info.Source.Req.Tag != "" {
			requirement, form = info.Source.Req.Tag, "tag"
		} else if info.Source.Req.Revision != "" {
			requirement, form = info.Source.Req.Revision, "revision"
		}
		source := info.Source.Git
		switch info.Source.Kind {
		case envprofile.KindPath:
			source, form, requirement = info.Source.Path, "path", info.Source.Path
		case envprofile.KindLocal:
			source, form, requirement = "-", "local", "-"
		}
		markers := []string{}
		if machine == info.Name {
			markers = append(markers, "current")
		}
		for _, scope := range info.ScopedFor {
			markers = append(markers, scope+"="+info.Name)
		}
		// A path root reports whether it is imported-from-native
		// (environments §12).
		if info.Source.ImportedFromNative {
			markers = append(markers, "imported")
		}
		sort.Strings(markers)
		_, _ = fmt.Fprintf(c.stdout, "%s\t%s\t%s\t%s\t%s %s\t%s\t%s\t%s\n",
			info.Name, root.Name, info.Source.Kind, source, form, requirement,
			root.Version, info.LockHash, strings.Join(markers, ","))
	}
	return exitOK
}

func (c cli) cmdProfileUse(cfg *config.Config, args []string) int {
	flags := c.newFlagSet("profile use")
	env := flags.String("env", "", "narrow the switch to one environment (claude and codex alias claude_code and codex_cli)")
	target := flags.String("target", "", "narrow the switch to one target")
	clearScope := flags.Bool("clear", false, "drop the scoped current profile")
	takeover := flags.Bool("takeover", false, "take over the unmanaged files the switch would write")
	positional, err := parseInterspersed(flags, args)
	if err != nil {
		c.profileUseUsage()
		return exitUsage
	}
	// cli/curator.md defines exactly two profile-use forms: a named
	// switch, and a scope clear with no operand. A positional beside
	// --clear is neither: it once reached the seam and switched the
	// machine scope while ignoring the operand, so it is a usage error
	// here and a refused operand at the seam.
	name := ""
	if *clearScope {
		if len(positional) != 0 || (*env == "" && *target == "") {
			c.profileUseUsage()
			return exitUsage
		}
	} else if len(positional) != 1 {
		c.profileUseUsage()
		return exitUsage
	} else {
		name = positional[0]
	}
	// The locked require_current_profile gate lives at the §9.2
	// machine-scope switch itself (useLocked via UseWithPolicy), not at
	// this row: install --use and import --use reach the same seam. A
	// scoped switch is unaffected.
	policy := envprofile.PolicyFromConfig(cfg)
	policy.Takeover = *takeover
	results, err := envprofile.UseWithPolicy(cfg.Home(), name, envregistry.NormalizeEnvID(*env), *target, *clearScope, policy)
	for _, result := range results {
		printEntryResult(c, result)
	}
	if err != nil {
		_, _ = fmt.Fprintln(c.stderr, "curator:", err)
		return exitFail
	}
	if len(results) == 0 && *env == "" && *target == "" && !*clearScope {
		_, _ = fmt.Fprintln(c.stdout, "No adapter homes were switched; every registered adapter had a scoped current.")
	}
	return exitOK
}

// printEntryResult reports one per-adapter switch outcome with its section
// 9.5 takeover notice and onboarding warnings.
func printEntryResult(c cli, result envprofile.EntryResult) {
	if result.OK {
		_, _ = fmt.Fprintf(c.stdout, "%s: switched (%s)\n", result.Adapter, result.Home)
	} else {
		_, _ = fmt.Fprintf(c.stderr, "%s: %s\n", result.Adapter, result.Detail)
		return
	}
	if result.Notice != "" {
		_, _ = fmt.Fprintln(c.stderr, "notice:", result.Notice)
	}
	for _, warning := range result.Warnings {
		_, _ = fmt.Fprintln(c.stderr, "warning:", warning)
	}
}

func (c cli) cmdProfileUpdate(cfg *config.Config, args []string) int {
	flags := c.newFlagSet("profile update")
	rng := flags.String("range", "", "replace the Git root requirement with a version range")
	tag := flags.String("tag", "", "replace the Git root requirement with a tag")
	revision := flags.String("revision", "", "replace the Git root requirement with a revision")
	all := flags.Bool("all", false, "update every installed profile")
	takeover := flags.Bool("takeover", false, "take over the unmanaged files the update would write")
	confirmSystemDelta := flags.Bool("confirm-system-delta", false, "confirm system-module or MCP declaration changes")
	positional, err := parseInterspersed(flags, args)
	if err != nil || (*all && len(positional) != 0) || (!*all && len(positional) > 1) {
		_, _ = fmt.Fprintln(c.stderr, "curator: profile update [<name>|--all] [--range <range>|--tag <tag>|--revision <ref>] [--takeover] [--confirm-system-delta]")
		return exitUsage
	}
	var requirement *envprofile.Requirement
	forms := 0
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "range" || f.Name == "tag" || f.Name == "revision" {
			forms++
		}
	})
	if forms > 0 {
		if forms != 1 || (*rng == "" && *tag == "" && *revision == "") || *all || len(positional) != 1 {
			_, _ = fmt.Fprintf(c.stderr, "curator: %s: requirement flags need one named Git profile and at most one of --range, --tag, --revision; --all is not allowed\n", envprofile.DiagRefConflict)
			return exitUsage
		}
		requirement = &envprofile.Requirement{Range: *rng, Tag: *tag, Revision: *revision}
	}
	policy := envprofile.PolicyFromConfig(cfg)
	policy.Takeover = *takeover
	var names []string
	if *all {
		// Initialization is an explicit update effect, never a listing effect.
		if err := envprofile.EnsureDefaultWithPolicy(cfg.Home(), policy); err != nil {
			_, _ = fmt.Fprintln(c.stderr, "curator:", err)
			return exitFail
		}
		profiles, err := envprofile.ListWithPolicy(cfg.Home(), policy)
		if err != nil {
			_, _ = fmt.Fprintln(c.stderr, "curator:", err)
			return exitFail
		}
		for _, info := range profiles {
			if info.Name == envprofile.DefaultProfile {
				continue
			}
			names = append(names, info.Name)
		}
	} else if len(positional) == 1 {
		names = []string{positional[0]}
	} else {
		machine, err := envprofile.Current(cfg.Home())
		if err != nil {
			_, _ = fmt.Fprintln(c.stderr, "curator:", err)
			return exitFail
		}
		if machine == "" {
			_, _ = fmt.Fprintln(c.stderr, "curator: no current profile")
			return exitFail
		}
		names = []string{machine}
	}
	failed := false
	for _, name := range names {
		// The §2.3 surfacing rows print to stdout during the operation —
		// after the audit gate passes, before the lock is published or
		// any scope is resynced — so Info.Surfacing stays empty and
		// nothing prints twice. The closed columns carry no per-profile
		// prefix.
		info, moved, err := envprofile.UpdateWithOptions(cfg.Home(), name, envprofile.UpdateOptions{
			Policy: policy, SurfacingSink: c.stdout, WarningSink: c.stderr, ConfirmSystemDelta: *confirmSystemDelta, RootRequirement: requirement,
		})
		if err != nil {
			_, _ = fmt.Fprintf(c.stderr, "%s: %v\n", name, err)
			if strings.Contains(err.Error(), envprofile.DiagRefConflict) {
				return exitUsage
			}
			failed = true
			if strings.Contains(err.Error(), envprofile.DiagSystemDeltaConfirmationRequired) {
				break
			}
			continue
		}
		if activeRoot, rootErr := envprofile.MaterializeCommandRoot(context.Background(), cfg.Home(), info.Name, policy, envprofile.CommandRootOptions{}); rootErr != nil {
			_, _ = fmt.Fprintf(c.stderr, "%s: %v\n", info.Name, rootErr)
			failed = true
			continue
		} else if activeRoot != nil {
			_, _ = fmt.Fprintf(c.stdout, "%s: command root ready (%s)\n", info.Name, activeRoot.Root)
		}
		if moved {
			_, _ = fmt.Fprintf(c.stdout, "%s: updated (lock %s)\n", info.Name, info.LockHash)
		} else {
			_, _ = fmt.Fprintf(c.stdout, "%s: unchanged\n", info.Name)
		}
	}
	if failed {
		return exitFail
	}
	return exitOK
}

func (c cli) cmdProfileRemove(cfg *config.Config, args []string) int {
	flags := c.newFlagSet("profile remove")
	purge := flags.Bool("purge", false, "remove managed homes with markers and backups")
	managedOnly := flags.Bool("managed-only", false, "purge only the enumerated managed homes; retain native homes")
	var native nativeHomeFlags
	flags.Var(&native, "native-home", "explicit native target <adapter>=<absolute-directory> (repeat for every native adapter)")
	positional, err := parseInterspersed(flags, args)
	if err != nil || len(positional) != 1 {
		_, _ = fmt.Fprintln(c.stderr, "curator: profile remove <name> [--purge [--managed-only | --native-home <adapter>=<absolute-directory> ...]]")
		return exitUsage
	}
	if (*managedOnly || len(native.homes) != 0) && !*purge {
		_, _ = fmt.Fprintln(c.stderr, "curator: --managed-only and --native-home require --purge")
		return exitUsage
	}
	if *managedOnly && len(native.homes) != 0 {
		_, _ = fmt.Fprintln(c.stderr, "curator: --managed-only cannot select native homes")
		return exitUsage
	}
	bindings := native.homes
	if *purge && !*managedOnly {
		persisted, _, err := envprofile.ReadNativeHomeBindings(cfg.Path)
		if err != nil {
			_, _ = fmt.Fprintln(c.stderr, "curator:", err)
			return exitFail
		}
		selected := envprofile.NativeHomeBindings{}
		for _, adapter := range envprofile.Adapters {
			if home, present := persisted[adapter.ID]; present {
				selected[adapter.ID] = home
			}
		}
		bindings = envprofile.MergeNativeHomeBindings(selected, native.homes)
	}
	if err := envprofile.RemoveWithOptions(cfg.Home(), positional[0], envprofile.RemoveOptions{Purge: *purge, ManagedOnly: *managedOnly, NativeHomes: bindings}); err != nil {
		_, _ = fmt.Fprintln(c.stderr, "curator:", err)
		return exitFail
	}
	_, _ = fmt.Fprintf(c.stdout, "removed profile %s\n", positional[0])
	return exitOK
}

func (c cli) cmdProfileSync(cfg *config.Config, args []string) int {
	flags := c.newFlagSet("profile sync")
	takeover := flags.Bool("takeover", false, "take over the unmanaged files the sync would write")
	positional, err := parseInterspersed(flags, args)
	if err != nil || len(positional) != 0 {
		_, _ = fmt.Fprintln(c.stderr, "curator: profile sync [--takeover]")
		return exitUsage
	}
	policy := envprofile.PolicyFromConfig(cfg)
	policy.Takeover = *takeover
	managed, managedErr := envprofile.SyncManagedHomesWithPolicy(cfg.Home(), policy, machineFromConfig(cfg))
	for _, result := range managed {
		if result.OK {
			_, _ = fmt.Fprintf(c.stdout, "%s: synced (%s)\n", result.Adapter, result.Home)
		} else {
			_, _ = fmt.Fprintf(c.stderr, "%s: %s\n", result.Adapter, result.Detail)
		}
	}
	if managedErr != nil {
		_, _ = fmt.Fprintln(c.stderr, "curator:", managedErr)
		return exitFail
	}
	results, err := envprofile.SyncWithPolicy(cfg.Home(), policy)
	for _, result := range results {
		if result.OK {
			_, _ = fmt.Fprintf(c.stdout, "%s: synced (%s)\n", result.Adapter, result.Home)
		} else {
			_, _ = fmt.Fprintf(c.stderr, "%s: %s\n", result.Adapter, result.Detail)
			continue
		}
		if result.Notice != "" {
			_, _ = fmt.Fprintln(c.stderr, "notice:", result.Notice)
		}
		for _, warning := range result.Warnings {
			_, _ = fmt.Fprintln(c.stderr, "warning:", warning)
		}
	}
	if err != nil {
		_, _ = fmt.Fprintln(c.stderr, "curator:", err)
		return exitFail
	}
	if profiles, listErr := envprofile.ListWithPolicy(cfg.Home(), policy); listErr == nil {
		for _, p := range profiles {
			if _, rootErr := envprofile.MaterializeCommandRoot(context.Background(), cfg.Home(), p.Name, policy, envprofile.CommandRootOptions{}); rootErr != nil {
				_, _ = fmt.Fprintf(c.stderr, "curator: command root sync for %s: %v\n", p.Name, rootErr)
				return exitFail
			}
		}
	}
	return exitOK
}

// cmdProfileExec implements `curator profile exec <profile> [--env <env-id>] -- <command> [args...]`.
// Without --env it verifies (or materializes) the profile's Slice B-a command
// root, prepends its bin directory to PATH, and runs <command> interactively
// with inherited stdio so operator workflows (such as tool OAuth login) work
// without installing profile tools onto global PATH. With --env <env-id> it
// also resolves (with repair) the profile's managed environment home and
// overlays the fragment's environment variables before executing <command>.
func (c cli) cmdProfileExec(cfg *config.Config, args []string) int {
	sep := -1
	for i, arg := range args {
		if arg == "--" {
			sep = i
			break
		}
	}
	if sep < 1 || sep+1 >= len(args) {
		_, _ = fmt.Fprintln(c.stderr, "curator: profile exec <profile> [--env <env-id>] -- <command> [args...]")
		return exitUsage
	}
	flags := c.newFlagSet("profile exec")
	envFlag := flags.String("env", "", "optional environment id; resolves and applies managed home environment variables")
	positional, err := parseInterspersed(flags, args[:sep])
	if err != nil || len(positional) != 1 {
		_, _ = fmt.Fprintln(c.stderr, "curator: profile exec <profile> [--env <env-id>] -- <command> [args...]")
		return exitUsage
	}
	profileName := positional[0]
	cmdName := args[sep+1]
	cmdArgs := args[sep+2:]
	if strings.HasPrefix(profileName, "-") || cmdName == "" {
		_, _ = fmt.Fprintln(c.stderr, "curator: profile exec <profile> [--env <env-id>] -- <command> [args...]")
		return exitUsage
	}

	policy := envprofile.PolicyFromConfig(cfg)
	env := os.Environ()
	var pathPrepend string

	if *envFlag != "" {
		if hasExports, checkErr := envprofile.ProfileHasExecutableExports(cfg.Home(), profileName, policy); checkErr == nil && hasExports {
			if _, rootErr := envprofile.MaterializeCommandRoot(context.Background(), cfg.Home(), profileName, policy, envprofile.CommandRootOptions{}); rootErr != nil {
				_, _ = fmt.Fprintln(c.stderr, "curator:", rootErr)
				return exitFail
			}
		}
		launchDir, wdErr := os.Getwd()
		if wdErr != nil {
			_, _ = fmt.Fprintln(c.stderr, "curator:", wdErr)
			return exitFail
		}
		envID := envregistry.NormalizeEnvID(*envFlag)
		result, resolveErr := envprofile.Resolve(envprofile.ResolveRequest{
			Home:      cfg.Home(),
			Profile:   profileName,
			EnvID:     envID,
			LaunchDir: launchDir,
			Machine:   machineFromConfig(cfg),
			Repair:    true,
			Format:    "json",
			Policy:    policy,
		})
		if result != nil {
			for _, warning := range result.Warnings {
				_, _ = fmt.Fprintln(c.stderr, "warning:", warning)
			}
			if result.Notice != "" {
				_, _ = fmt.Fprintln(c.stderr, result.Notice)
			}
		}
		if resolveErr != nil {
			_, _ = fmt.Fprintln(c.stderr, "curator:", resolveErr)
			return exitFail
		}
		var frag struct {
			Env  map[string]string `json:"env"`
			Home *struct {
				Path      string `json:"path"`
				Transport string `json:"transport"`
			} `json:"home"`
			PathPrepend string `json:"path_prepend"`
		}
		if unmarshalErr := json.Unmarshal(result.Document, &frag); unmarshalErr != nil {
			_, _ = fmt.Fprintln(c.stderr, "curator:", unmarshalErr)
			return exitFail
		}
		if frag.Home != nil {
			_, _ = fmt.Fprintf(c.stderr, "curator: %s: %s relocates its managed home via a CLI flag and cannot be applied by profile exec --env; use curator run or curator env resolve --format json\n", envregistry.DiagFlagHomeUnsupported, envID)
			return exitFail
		}
		// Python imports in a managed skill projection must not write caches
		// into that projection. This is a child-process setting, not a
		// registered fragment variable. exec.Cmd uses the last matching key.
		env = append(overlayEnv(env, frag.Env), "PYTHONDONTWRITEBYTECODE=1")
		pathPrepend = frag.PathPrepend
	} else {
		active, rootErr := envprofile.MaterializeCommandRoot(context.Background(), cfg.Home(), profileName, policy, envprofile.CommandRootOptions{})
		if rootErr != nil {
			_, _ = fmt.Fprintln(c.stderr, "curator:", rootErr)
			return exitFail
		}
		if active == nil {
			_, _ = fmt.Fprintf(c.stderr, "curator: profile %q declares no exported commands or tools\n", profileName)
			return exitFail
		}
		pathPrepend = active.Root
	}

	if pathPrepend != "" {
		env = prependPathEnv(env, pathPrepend)
	}
	resolvedBin := cmdName
	if pathPrepend != "" && !strings.ContainsRune(cmdName, os.PathSeparator) {
		candidate := filepath.Join(pathPrepend, cmdName)
		if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
			resolvedBin = candidate
		}
	}
	proc := exec.Command(resolvedBin, cmdArgs...) // #nosec G204 G702 -- profile exec runs the operator's own argv without a shell; a bare name found in the verified command root runs from there, anything else resolves through curator's own PATH
	proc.Env = env
	proc.Stdin = os.Stdin
	proc.Stdout = c.stdout
	proc.Stderr = c.stderr
	if err := proc.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		_, _ = fmt.Fprintln(c.stderr, "curator:", err)
		return exitFail
	}
	return exitOK
}

func overlayEnv(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok {
			if _, replaced := overrides[k]; replaced {
				continue
			}
		}
		out = append(out, kv)
	}
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+overrides[k])
	}
	return out
}

func prependPathEnv(base []string, dir string) []string {
	out := make([]string, 0, len(base)+1)
	found := false
	for _, kv := range base {
		k, v, ok := strings.Cut(kv, "=")
		if ok && k == "PATH" {
			found = true
			if v == "" {
				out = append(out, "PATH="+dir)
			} else {
				out = append(out, "PATH="+dir+string(os.PathListSeparator)+v)
			}
			continue
		}
		out = append(out, kv)
	}
	if !found {
		out = append(out, "PATH="+dir)
	}
	return out
}
