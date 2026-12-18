package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Dynatrace/dtctl/internal/output"
)

// The agent-mode output rule (contrib breaking-changes/agent-output-envelope.md):
//
//  1. In agent mode, stdout contains exactly one JSON envelope, written by
//     output.EncodeEnvelope.
//  2. result holds only data from the server or data dtctl computed. Text for
//     people goes to context.warnings, context.suggestions, or stderr.
//  3. "No data" is an empty value ("", []), not a sentence.
//
// The helpers in this file are how a command keeps it without each one
// re-deciding the envelope. TestAgentModeEveryCommandEmitsOneEnvelope runs the
// whole catalog against it.

// annotationAgentRawOutput marks a command whose stdout is a byte stream meant
// for a program other than the caller, such as a shell completion script, so
// it is exempt from the envelope. ensureAgentEnvelope never adds one to its
// output. Use it only where an envelope would break the one consumer the
// output exists for.
const annotationAgentRawOutput = "dtctl/agent-raw-output"

// markAgentRawOutput exempts c from the agent envelope; see
// annotationAgentRawOutput.
func markAgentRawOutput(c *cobra.Command) {
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[annotationAgentRawOutput] = "true"
}

func isAgentRawOutput(c *cobra.Command) bool {
	if c == nil {
		return false
	}
	if c.Name() == cobra.ShellCompRequestCmd || c.Name() == cobra.ShellCompNoDescRequestCmd {
		return true
	}
	return c.Annotations[annotationAgentRawOutput] == "true"
}

// annotationAgentStream marks a flag that turns a command's output into a
// stream (--follow, --watch, --live, --stream). The value is the hint for
// getting the same data without it.
const annotationAgentStream = "dtctl/agent-stream"

// annotationLongRunningStream marks a stream flag the LongRunningStreams
// capability gates. Where an embedding host withholds that capability, its
// capability_disabled refusal is the answer, not the agent-mode usage error.
const annotationLongRunningStream = "dtctl/long-running-stream"

// markLongRunningStreamFlag is markAgentStreamFlag for a flag the command
// also refuses without the LongRunningStreams capability.
func markLongRunningStreamFlag(c *cobra.Command, name, hint string) {
	markAgentStreamFlag(c, name, hint)
	c.Flags().Lookup(name).Annotations[annotationLongRunningStream] = []string{"true"}
}

// markAgentStreamFlag declares that flag name streams c's output. A stream is
// many documents over time and cannot be one envelope, so agent mode rejects
// the flag before the command runs (rejectAgentStream); hint tells the agent
// how to get the data instead.
func markAgentStreamFlag(c *cobra.Command, name, hint string) {
	f := c.Flags().Lookup(name)
	if f == nil {
		panic(fmt.Sprintf("markAgentStreamFlag: %s has no flag --%s", c.CommandPath(), name))
	}
	if f.Annotations == nil {
		f.Annotations = map[string][]string{}
	}
	f.Annotations[annotationAgentStream] = []string{hint}
}

// rejectAgentStream returns a usage error (validation_error, exit 2) when c
// runs in agent mode with a stream flag set, before anything is requested.
func rejectAgentStream(c *cobra.Command) error {
	if !agentMode(cmdContext(c)) {
		return nil
	}
	var err error
	c.Flags().Visit(func(f *pflag.Flag) {
		hint, ok := f.Annotations[annotationAgentStream]
		if !ok || err != nil || f.Value.String() == "false" {
			return
		}
		if _, gated := f.Annotations[annotationLongRunningStream]; gated && !currentCaps(cmdContext(c)).LongRunningStreams {
			return
		}
		err = &invalidInputError{err: fmt.Errorf(
			"--%s streams output and cannot be used in agent mode, where stdout is one JSON envelope; %s",
			f.Name, hint[0])}
	})
	return err
}

// partialResultError is a failure that comes with part of the command's
// result. In agent mode the central error handler puts result into the error
// envelope's result, so the data obtained and the error that cut it short
// arrive in one envelope instead of two documents.
type partialResultError struct {
	err    error
	result interface{}
}

func (e *partialResultError) Error() string { return e.err.Error() }
func (e *partialResultError) Unwrap() error { return e.err }

// ensureAgentEnvelope gives a finished agent-mode invocation the envelope its
// command did not print. Many commands report a mutation only as an "OK ..."
// line on stderr, and the verdict commands exit with a code and print nothing
// more; without this, agent mode received an empty stdout for them. A command
// that succeeded gets {"ok": true, "result": null} with its verb and resource;
// one that exited non-zero (silent) gets the error envelope for its cause.
//
// It only ever fills an empty stdout: a command that already wrote an
// envelope is left alone, which is why every envelope must go through
// output.EncodeEnvelope (the writer it tracks).
func ensureAgentEnvelope(ctx context.Context, executed *cobra.Command, silent *silentExitError) {
	warnings := takeAgentWarnings(ctx)
	if !agentMode(ctx) || isAgentRawOutput(executed) {
		return
	}
	w := currentStdout(ctx)
	if output.EnvelopeWritten(w) {
		return
	}
	verb, resource := commandVerbResource(executed)
	if silent != nil && silent.code != 0 {
		cause := silent.cause
		if cause == nil {
			reason := silent.reason
			if reason == "" {
				reason = fmt.Sprintf("exit status %d", silent.code)
			}
			cause = errors.New(reason)
		}
		_ = output.PrintError(w, errorToDetail(ctx, cause))
		return
	}
	_ = output.EncodeEnvelope(w, output.Response{
		OK:      true,
		Context: &output.ResponseContext{Verb: verb, Resource: resource, Warnings: warnings},
	})
}

// commandVerbResource splits a command's path into the verb and the resource
// the envelope context names: "describe aws connection" is verb "describe",
// resource "aws connection".
func commandVerbResource(c *cobra.Command) (verb, resource string) {
	if c == nil {
		return "", ""
	}
	parts := strings.Fields(c.CommandPath())
	if len(parts) < 2 {
		return "", ""
	}
	return parts[1], strings.Join(parts[2:], " ")
}

// statusWriter is where a command writes progress and status lines: stdout
// for the human views (table, wide), where they always went, and stderr when
// stdout carries machine-readable output (agent mode, -o json/yaml/csv/...),
// which a status line would corrupt.
func statusWriter(ctx context.Context) io.Writer {
	if !agentMode(ctx) {
		switch outputFormat(ctx) {
		case "", "table", "wide":
			return currentStdout(ctx)
		}
	}
	return currentStderr(ctx)
}

// agentVerdict prints a verify command's verdict in agent mode and reports
// true with the error to return, or reports false outside agent mode so the
// caller renders its own output. A passing verdict is an ok:true envelope with
// the verification result; a failing one (exitCode non-zero) is one ok:false
// envelope, error code verification_failed, carrying the same result, and the
// command still exits with exitCode.
func agentVerdict(ctx context.Context, resource string, result interface{}, exitCode int, reason string) (bool, error) {
	if !agentMode(ctx) {
		return false, nil
	}
	if exitCode == 0 {
		return printAgentResult(ctx, "verify", resource, result)
	}
	printer := newPrinterCtx(ctx)
	ap := enrichAgent(printer, "verify", resource)
	if ap == nil {
		return true, fmt.Errorf("verify %s: no agent printer in agent mode", resource)
	}
	detail := errorToDetail(ctx, errors.New(reason))
	detail.Code = "verification_failed"
	if err := ap.PrintFailure(detail, result); err != nil {
		return true, err
	}
	// The envelope is out; the code still reports the failure class.
	return true, &silentExitError{code: exitCode, reason: reason}
}

// humanView reports whether to render a command's human text view: the
// default table format outside agent mode. Agent mode leaves the output format
// at its "table" default, so a bare format check would print prose into the
// envelope's stream.
func humanView(ctx context.Context) bool {
	if agentMode(ctx) {
		return false
	}
	f := outputFormat(ctx)
	return f == "" || f == "table"
}

// printAgentResult prints result in the agent envelope with the given verb and
// resource and reports true, or reports false outside agent mode so the
// caller renders its human view.
func printAgentResult(ctx context.Context, verb, resource string, result interface{}) (bool, error) {
	if !agentMode(ctx) {
		return false, nil
	}
	printer := newPrinterCtx(ctx)
	enrichAgent(printer, verb, resource)
	return true, printer.Print(result)
}
