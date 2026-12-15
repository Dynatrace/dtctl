package cmd

import (
	"encoding/json"
	"errors"
	"net"
	"strings"
	"syscall"

	"gopkg.in/yaml.v3"

	"github.com/Dynatrace/dtctl/internal/config"
)

// The agent error code of an error that carries no more specific type is
// decided here, by the type of the error or of the error it wraps. Each type
// is set where the failure happens, by the code that knows what failed. The
// message is not consulted (apart from the one prefix rule in
// classifyGenericError): it quotes names and values that come from the caller
// or the environment, so a dashboard named "timeout-overview" would otherwise
// report a timeout.

// configError marks a failure to read or write the config file itself, so
// agent mode reports it as config_error. A resource whose name merely contains
// "config" (a monitoring config, a file named config.yaml) is not one.
type configError struct {
	err error
}

func (e *configError) Error() string { return e.err.Error() }
func (e *configError) Unwrap() error { return e.err }

// configFile tags the error of a config load as a configError.
func configFile(cfg *config.Config, err error) (*config.Config, error) {
	return cfg, configFileErr(err)
}

// configFileErr tags the error of a config load or save as a configError.
func configFileErr(err error) error {
	if err == nil {
		return nil
	}
	var already *configError
	if errors.As(err, &already) {
		return err
	}
	return &configError{err: err}
}

// isConfigError reports whether err is a failure of the config file.
func isConfigError(err error) bool {
	var cfgErr *configError
	var unusable *config.ConfigError
	return errors.As(err, &cfgErr) || errors.As(err, &unusable) || errors.Is(err, config.ErrConfigNotFound)
}

// isContextError reports whether err says that no context is selected or that
// the context asked for does not exist.
func isContextError(err error) bool {
	var notFound *config.ContextNotFoundError
	return errors.Is(err, config.ErrNoCurrentContext) || errors.As(err, &notFound)
}

// isTimeoutError reports whether err, or any error it wraps, is a timeout: a
// deadline that expired, a network timeout, or a wait that gave up
// (httpclient.TimeoutError). All of them, context.DeadlineExceeded included,
// say so through a Timeout method. Every error in the chain is asked, not only
// the first one that has the method: *url.Error has one and answers for its
// own cause only.
func isTimeoutError(err error) bool {
	timedOut := false
	walkErrors(err, func(e error) bool {
		if t, ok := e.(interface{ Timeout() bool }); ok && t.Timeout() {
			timedOut = true
			return false
		}
		return true
	})
	return timedOut
}

// isConnectivityError reports whether err is a failure to reach the
// environment at all: its host name does not resolve, or nothing accepts the
// connection. A wrong environment URL fails this way.
func isConnectivityError(err error) bool {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	return errors.Is(err, syscall.ECONNREFUSED)
}

// isMalformedInput reports whether err, or an error it wraps, is a JSON or YAML
// decoder refusing a document: input the caller passed that does not parse, or
// does not fit the shape it was decoded into. dtctl wraps these ("failed to
// parse input JSON: %w"), so the type is found anywhere in the chain.
//
// yaml.v3 types only its shape errors (*yaml.TypeError); a syntax error is a
// plain error whose text the library itself starts with "yaml: ". That prefix
// is matched only on an error that wraps nothing, i.e. the one the decoder
// created, never on a message dtctl or a server composed around a value.
func isMalformedInput(err error) bool {
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	var yamlTypeErr *yaml.TypeError
	if errors.As(err, &syntaxErr) || errors.As(err, &typeErr) || errors.As(err, &yamlTypeErr) {
		return true
	}
	found := false
	walkErrors(err, func(e error) bool {
		if errors.Unwrap(e) == nil && strings.HasPrefix(e.Error(), "yaml: ") {
			found = true
			return false
		}
		return true
	})
	return found
}

// isDtctlValidationMessage reports whether a message dtctl wrote itself says
// that a value is invalid. Only the start of the outermost message is read:
// dtctl words such errors "invalid --flag ...", "invalid duration ...",
// "validation failed: ...", and any name or value they quote comes later, so a
// resource named "invalid-hosts" cannot make an unrelated failure read as one.
// It is the one rule that reads a message, for the many input checks that
// predate invalidInputError and keep their own exit code.
func isDtctlValidationMessage(err error) bool {
	msg := err.Error()
	return strings.HasPrefix(msg, "invalid ") || strings.HasPrefix(msg, "validation failed")
}

// walkErrors visits err and every error it wraps, depth first, until visit
// returns false.
func walkErrors(err error, visit func(error) bool) bool {
	if err == nil {
		return true
	}
	if !visit(err) {
		return false
	}
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		return walkErrors(u.Unwrap(), visit)
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			if !walkErrors(e, visit) {
				return false
			}
		}
	}
	return true
}
