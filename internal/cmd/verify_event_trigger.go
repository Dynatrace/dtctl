package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/internal/resources/workflow"
	"github.com/Dynatrace/dtctl/internal/stability"
	sdkworkflow "github.com/Dynatrace/dtctl/sdk/api/workflow"
)

// verifyEventTriggerCmd validates a workflow event trigger configuration.
var verifyEventTriggerCmd = newVerifyEventTriggerCmd()

func newVerifyEventTriggerCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "event-trigger [trigger-configuration]",
		Args:  maximumNArgs(1),
		Short: "Verify a workflow event trigger configuration",
		Long: `Verify the event trigger configuration of a workflow without applying it.

The configuration is validated by the Automation API: the event filter, the
matcher and its length. An invalid trigger is a successful check with a false
verdict: the errors are listed and the command exits 1. With -o json/yaml or in
agent mode the full API response is printed.

Provide exactly one of the trigger configuration as a positional YAML/JSON
argument, --file, or --workflow (the configuration is read from the workflow's
trigger.eventTrigger.triggerConfiguration).

Exit codes:
  0 - The trigger is valid
  1 - The trigger is invalid, or the command failed

Examples:
  # Verify the event trigger of a workflow file
  dtctl verify event-trigger --workflow workflow.yaml

  # Verify a configuration file
  dtctl verify event-trigger -f trigger.yaml

  # Verify inline
  dtctl verify event-trigger '{"type":"event","value":{"eventType":"events","query":"event.type == \"x\""}}'`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !isSupportedVerifyOutputFormat(outputFormat(cmdContext(cmd))) {
				return fmt.Errorf("unsupported output format %q for verify event-trigger (supported: json, yaml, toon)", outputFormat(cmdContext(cmd)))
			}
			cfg, err := resolveTriggerInput(cmd, args, "eventTrigger", "trigger configuration")
			if err != nil {
				return err
			}

			_, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}

			result, err := workflow.NewHandler(c).ValidateEventTrigger(cfg)
			if err != nil {
				return err
			}

			exitCode := 0
			if !result.Valid {
				exitCode = client.ExitError
			}
			if handled, err := agentVerdict(cmdContext(cmd), "event-trigger", result, exitCode, eventTriggerFailureReason(result)); handled {
				return err
			}

			if cmd.Root().PersistentFlags().Lookup("output").Changed || jqFilter(cmdContext(cmd)) != "" {
				if err := printer.Print(result); err != nil {
					return err
				}
			} else {
				printEventTriggerVerdict(cmdContext(cmd), result)
			}

			if !result.Valid {
				return &silentExitError{code: client.ExitError, reason: "verification failed"}
			}
			return nil
		},
	}
	addTriggerInputFlags(c, "trigger configuration", "trigger.eventTrigger.triggerConfiguration")
	stability.Mark(c, stability.Experimental, "0.50.0")
	return c
}

// printEventTriggerVerdict prints the verdict with the error code, matcher
// errors, field errors and the matcher length, to stderr like the other verify
// commands.
func printEventTriggerVerdict(ctx context.Context, r *sdkworkflow.EventTriggerValidation) {
	out := currentStderr(ctx)
	if r.Valid {
		fmt.Fprintln(out, "✔ Valid")
	} else {
		fmt.Fprintln(out, "✖ Invalid")
	}

	keys := make([]string, 0, len(r.Details))
	for k := range r.Details {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch v := r.Details[k].(type) {
		case string:
			fmt.Fprintf(out, "  %s: %s\n", k, v)
		case []interface{}:
			fmt.Fprintf(out, "  %s:\n", k)
			for _, item := range v {
				fmt.Fprintf(out, "    - %s\n", compactJSON(item))
			}
		default:
			fmt.Fprintf(out, "  %s: %s\n", k, compactJSON(v))
		}
	}
	if len(r.MatcherLength) > 0 {
		fmt.Fprintf(out, "  matcherLength: %s\n", compactJSON(r.MatcherLength))
	}
}

// eventTriggerFailureReason names the error code and the first finding, so the
// agent envelope's error message says why; the full response stays in result.
func eventTriggerFailureReason(r *sdkworkflow.EventTriggerValidation) string {
	reason := "verification failed"
	if code, _ := r.Details["errorCode"].(string); code != "" {
		reason += ": " + code
	}
	var findings []string
	if errs, ok := r.Details["matcherErrors"].([]interface{}); ok {
		for _, e := range errs {
			m, _ := e.(map[string]interface{})
			msg, _ := m["message"].(string)
			if field, _ := m["field"].(string); field != "" && msg != "" {
				msg = field + ": " + msg
			}
			if msg != "" {
				findings = append(findings, msg)
			}
		}
	}
	if len(findings) == 0 {
		if errs, ok := r.Details["triggerConfiguration"].([]interface{}); ok {
			for _, e := range errs {
				if s, ok := e.(string); ok && s != "" {
					findings = append(findings, s)
				}
			}
		}
	}
	switch len(findings) {
	case 0:
	case 1:
		reason += " - " + findings[0]
	default:
		reason += fmt.Sprintf(" - %s (and %d more)", findings[0], len(findings)-1)
	}
	return reason
}

func compactJSON(v interface{}) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}
