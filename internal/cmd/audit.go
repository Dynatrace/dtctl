package cmd

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Dynatrace/dtctl/internal/aidetect"
	"github.com/Dynatrace/dtctl/internal/audit"
	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/safety"
	"github.com/Dynatrace/dtctl/internal/version"
	"github.com/Dynatrace/dtctl/sdk/urls"
)

// envAuditLog turns the audit log on or off for this process, overriding the
// config either way.
const envAuditLog = "DTCTL_AUDIT_LOG"

// auditOperationApply stands for the create-or-update an applier decides per
// document after it has looked the resource up.
const auditOperationApply safety.Operation = "apply"

// auditRedacted replaces a flag value that is not known to be safe to record.
const auditRedacted = "***"

// auditMaxArgLen caps a recorded positional argument.
const auditMaxArgLen = 256

// auditSafeValueFlags are the flags whose values are recorded as typed. Any
// other value-taking flag is recorded by name only, except a flag declared to
// name a file path (markFileFlag with fileValuePath).
var auditSafeValueFlags = map[string]bool{
	"context": true,
	"output":  true,
	"id":      true,
	"name":    true,
	"type":    true,
}

// auditRecord is what the safety gate saw during one invocation: the config it
// judged and every operation it was asked about.
type auditRecord struct {
	mu  sync.Mutex
	cfg *config.Config
	ops []string
}

func (r *auditRecord) note(cfg *config.Config, op string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cfg == nil {
		r.cfg = cfg
	}
	if !slices.Contains(r.ops, op) {
		r.ops = append(r.ops, op)
	}
}

func (r *auditRecord) snapshot() (*config.Config, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg, slices.Clone(r.ops)
}

// noteMutation records that this invocation reached the safety gate for op.
func noteMutation(ctx context.Context, cfg *config.Config, op safety.Operation) {
	if cfg == nil || op == safety.OperationRead {
		return
	}
	if inv := current(ctx); inv != nil && inv.audit != nil {
		inv.audit.note(cfg, string(op))
	}
}

// auditEnabled resolves whether the log is on and where it goes. The env var
// wins over the config in both directions.
func auditEnabled(ctx context.Context, cfg *config.Config) (bool, string) {
	settings := cfg.EffectiveAuditLog()
	on := settings.Enabled
	if v := getenv(ctx, envAuditLog); v != "" {
		if parsed, err := parseOnOff(v); err == nil {
			on = parsed
		}
	}
	path := settings.Path
	if path == "" {
		path = audit.DefaultPath()
	}
	return on, path
}

// writeAuditEntry appends the invocation's entry to the audit log when it
// reached the safety gate and the log is on. A failure to write warns once and
// never changes the command's outcome.
func writeAuditEntry(ctx context.Context, executed *cobra.Command, argv []string, runErr error, code int) {
	inv := current(ctx)
	if inv == nil || inv.audit == nil || executed == nil {
		return
	}
	if currentSession(ctx) != nil || !currentCaps(ctx).HostDiskAudit {
		return
	}
	cfg, ops := inv.audit.snapshot()
	if cfg == nil {
		return
	}
	on, path := auditEnabled(ctx, cfg)
	if !on {
		return
	}

	entry := audit.Entry{
		Time:        time.Now().UTC().Format(time.RFC3339),
		Version:     version.Version,
		Context:     cfg.CurrentContext,
		SafetyLevel: string(cfg.GetEffectiveSafetyLevel()),
		Operations:  ops,
		Command:     strings.TrimPrefix(executed.CommandPath(), executed.Root().Name()+" "),
		DryRun:      dryRun(ctx) || flagIsTrue(executed, "dry-run"),
		AgentMode:   agentMode(ctx),
		Outcome:     auditOutcome(ctx, runErr, code),
		ExitCode:    code,
	}
	if c, err := cfg.CurrentContextObj(); err == nil {
		entry.Host = urls.Host(c.Environment)
	}
	if info := aidetect.Detect(); info.Detected {
		entry.DetectedAgent = info.Name
	}
	if !executed.DisableFlagParsing {
		entry.Args = auditArgs(executed, argv)
	}

	if err := audit.Append(path, entry); err != nil {
		fmt.Fprintf(currentStderr(ctx), "warning: audit log not written: %v\n", err)
	}
}

func flagIsTrue(c *cobra.Command, name string) bool {
	f := c.Flags().Lookup(name)
	return f != nil && f.Value.String() == "true"
}

func auditOutcome(ctx context.Context, err error, code int) string {
	if code == 0 {
		return "ok"
	}
	var silent *silentExitError
	if err == nil || errors.As(err, &silent) {
		return "error"
	}
	if d := errorToDetail(ctx, err); d != nil && d.Code != "" {
		return d.Code
	}
	return "error"
}

// auditArgs returns argv with every flag value that is not known to be safe
// replaced, so secrets, inline bodies and code never reach the log.
func auditArgs(c *cobra.Command, argv []string) []string {
	flags := c.Flags()
	out := make([]string, 0, len(argv))
	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		switch {
		case tok == "--":
			for _, rest := range argv[i+1:] {
				out = append(out, auditPositional(rest))
			}
			return out
		case strings.HasPrefix(tok, "--"):
			name, value, hasValue := strings.Cut(tok[2:], "=")
			f := flags.Lookup(name)
			switch {
			case f == nil:
				if hasValue {
					out = append(out, "--"+name+"="+auditRedacted)
				} else {
					out = append(out, "--"+name)
				}
			case f.NoOptDefVal != "":
				out = append(out, tok)
			default:
				if !hasValue && i+1 < len(argv) {
					i++
					value = argv[i]
				}
				out = append(out, "--"+name+"="+auditFlagValue(f, value))
			}
		case strings.HasPrefix(tok, "-") && len(tok) > 1:
			shorts := tok[1:]
			for j := 0; j < len(shorts); j++ {
				f := flags.ShorthandLookup(shorts[j : j+1])
				if f == nil {
					out = append(out, "-"+shorts[j:j+1])
					break
				}
				if f.NoOptDefVal != "" {
					out = append(out, "-"+shorts[j:j+1])
					continue
				}
				value := strings.TrimPrefix(shorts[j+1:], "=")
				if value == "" && i+1 < len(argv) {
					i++
					value = argv[i]
				}
				out = append(out, "-"+shorts[j:j+1], auditFlagValue(f, value))
				break
			}
		default:
			out = append(out, auditPositional(tok))
		}
	}
	return out
}

func auditFlagValue(f *pflag.Flag, value string) string {
	if auditSafeValueFlags[f.Name] || slices.Contains(f.Annotations[annotationFile], fileValuePath) {
		return value
	}
	return auditRedacted
}

func auditPositional(s string) string {
	if len(s) > auditMaxArgLen {
		return s[:auditMaxArgLen] + "..."
	}
	return s
}

// setAuditLogKey handles `dtctl config set audit-log on|off` and
// `dtctl config set audit-log.path <file>`.
func setAuditLogKey(cfg *config.Config, key, value string) error {
	if key == "audit-log.path" {
		cfg.AuditLog.Path = value
		return nil
	}
	on, err := parseOnOff(value)
	if err != nil {
		return fmt.Errorf("audit-log: %w", err)
	}
	cfg.AuditLog.Enabled = on
	return nil
}
