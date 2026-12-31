package apply

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/internal/hook"
	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/resources/anomalydetector"
	"github.com/Dynatrace/dtctl/internal/resources/awsconnection"
	"github.com/Dynatrace/dtctl/internal/resources/azureconnection"
	"github.com/Dynatrace/dtctl/internal/resources/document"
	"github.com/Dynatrace/dtctl/internal/resources/gcpconnection"
	resiam "github.com/Dynatrace/dtctl/internal/resources/iam"
	"github.com/Dynatrace/dtctl/internal/safety"
	"github.com/Dynatrace/dtctl/internal/util/format"
	"github.com/Dynatrace/dtctl/internal/util/template"
	"github.com/Dynatrace/dtctl/internal/vfs"
)

// uuidRegex matches UUID-formatted strings (the Documents API rejects these for ID during creation)
var uuidRegex = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// stderrWarn writes a note to stderr and appends it to the warnings slice.
func (a *Applier) stderrWarn(warnings *[]string, format string, args ...interface{}) {
	msg := fmt.Sprintf(format, args...)
	fmt.Fprintf(a.stderrW(), "Note: %s\n", msg)
	if warnings != nil {
		*warnings = append(*warnings, msg)
	}
}

// warn prints msg as a warning on stderr and adds it to warnings, the
// result's, where agent mode reports it.
func (a *Applier) warn(warnings *[]string, msg string) {
	output.FprintWarning(a.stderrW(), "%s", msg)
	*warnings = append(*warnings, msg)
}

// warnStale says that an update went over changes made since its file's
// version (stale.Warning), with the diff of what it replaced under it.
func (a *Applier) warnStale(warnings *[]string, stale *StaleDocumentError) {
	msg := stale.Warning(false)
	output.FprintWarning(a.stderrW(), "%s", msg)
	if stale.Diff != "" {
		fmt.Fprintln(a.stderrW())
		output.FprintDiff(a.stderrW(), stale.Diff)
		msg += "\n\n" + stale.Diff
	}
	*warnings = append(*warnings, msg)
}

// isUUID checks if a string is a UUID format
func isUUID(s string) bool {
	return uuidRegex.MatchString(s)
}

// IsUUID reports whether s is a UUID: the form of a system-generated document
// id, which the Documents API refuses as a user-chosen id on create, and of a
// user id.
func IsUUID(s string) bool {
	return isUUID(s)
}

// Applier handles resource apply operations
type Applier struct {
	client        *client.Client
	baseURL       string
	safetyChecker *safety.Checker
	// currentUserID is the caller's user id once known. resolveUser, when set,
	// looks it up the first time userID is asked for it, so that a run that
	// checks no ownership, such as a dry run or a create, makes no call for it.
	currentUserID string
	resolveUser   func() string
	userOnce      sync.Once
	preApplyHook  string    // hook command (empty = no hook)
	postApplyHook string    // post-apply hook command (empty = no hook)
	sourceFile    string    // original filename for hook context
	hookStdout    io.Writer // where hook stdout is forwarded (nil = os.Stdout)
	hookStderr    io.Writer // where hook stderr is forwarded (nil = os.Stderr)
	stderr        io.Writer // where notes, diffs and instructions go (nil = os.Stderr)
	vfsEnv        vfs.Env   // file access for the id write-back (zero value = the process's)
	// userLabel names a user, by id, in a warning: who last modified a
	// document an update replaced changes of (see UserLabel). nil leaves the
	// id.
	userLabel func(id string) string
}

// NewApplier creates a new applier
func NewApplier(c *client.Client) *Applier {
	return &Applier{
		client:  c,
		baseURL: c.BaseURL(),
		resolveUser: func() string {
			id, _ := c.CurrentUserID() // Ignore error - will be empty string
			return id
		},
		userLabel: func(id string) string {
			return UserLabel(id, resiam.NewHandler(c).GetUser)
		},
	}
}

// nameUser is how an error names the user with the given id (see userLabel).
func (a *Applier) nameUser(id string) string {
	if a.userLabel == nil {
		return id
	}
	return a.userLabel(id)
}

// userID is the caller's user id, looked up the first time it is needed.
func (a *Applier) userID() string {
	a.userOnce.Do(func() {
		if a.resolveUser != nil {
			a.currentUserID = a.resolveUser()
		}
	})
	return a.currentUserID
}

// detected is the object detection decoded from data, handed on to the
// handler of those bytes so that it need not decode them again. It belongs to
// one Apply call, which passes it only to a handler that uses it.
type detected struct {
	data []byte
	doc  map[string]interface{}
}

// object returns data decoded as an object: detection's object when data are
// the very bytes it decoded, and a fresh decode of data otherwise.
func (d detected) object(data []byte) (map[string]interface{}, error) {
	if d.doc != nil && len(data) > 0 && len(data) == len(d.data) && &data[0] == &d.data[0] {
		return d.doc, nil
	}
	var doc map[string]interface{}
	err := json.Unmarshal(data, &doc)
	return doc, err
}

// WithStderr sets where the applier writes its notes, diffs and setup
// instructions. nil keeps os.Stderr.
func (a *Applier) WithStderr(w io.Writer) *Applier {
	a.stderr = w
	return a
}

// WithVFS sets the filesystem and stdin the applier's id write-back uses. The
// zero Env keeps the process's.
func (a *Applier) WithVFS(env vfs.Env) *Applier {
	a.vfsEnv = env
	return a
}

// stderrW returns the writer for notes, diffs and instructions.
func (a *Applier) stderrW() io.Writer {
	if a.stderr == nil {
		return os.Stderr
	}
	return a.stderr
}

// WithSafetyChecker sets the safety checker for the applier
func (a *Applier) WithSafetyChecker(checker *safety.Checker) *Applier {
	a.safetyChecker = checker
	return a
}

// WithPreApplyHook sets the pre-apply hook command.
// The command is parsed with POSIX-style shell quoting and executed
// directly (no `sh -c`); the resource type and source file are appended as
// the final two arguments. The processed JSON is piped on stdin.
func (a *Applier) WithPreApplyHook(command string) *Applier {
	a.preApplyHook = command
	return a
}

// WithPostApplyHook sets the post-apply hook command.
// Invocation is identical to the pre-apply hook (direct exec, resource type
// and source file appended as args). Stdin is the apply result JSON. The
// hook runs after a successful apply; a non-zero exit is treated as a
// warning (the resource is already persisted), not an error.
func (a *Applier) WithPostApplyHook(command string) *Applier {
	a.postApplyHook = command
	return a
}

// WithSourceFile sets the original filename (passed to hook as context).
// This is the file path from "dtctl apply -f <file>" — informational only.
func (a *Applier) WithSourceFile(filename string) *Applier {
	a.sourceFile = filename
	return a
}

// WithHookOutputs overrides where hook stdout and stderr are forwarded.
// Pass nil to keep the default (os.Stdout / os.Stderr).
//
// In agent mode, callers should route both to os.Stderr so that hook output
// does not corrupt the JSON envelope written to os.Stdout by the printer.
func (a *Applier) WithHookOutputs(stdout, stderr io.Writer) *Applier {
	a.hookStdout = stdout
	a.hookStderr = stderr
	return a
}

// hookStdoutWriter returns the configured writer for hook stdout (defaults to os.Stdout).
func (a *Applier) hookStdoutWriter() io.Writer {
	if a.hookStdout == nil {
		return os.Stdout
	}
	return a.hookStdout
}

// hookStderrWriter returns the configured writer for hook stderr (defaults to os.Stderr).
func (a *Applier) hookStderrWriter() io.Writer {
	if a.hookStderr == nil {
		return os.Stderr
	}
	return a.hookStderr
}

// checkSafety performs a safety check if a checker is configured
func (a *Applier) checkSafety(op safety.Operation, ownership safety.ResourceOwnership) error {
	if a.safetyChecker == nil {
		return nil // No checker configured, allow operation
	}
	return a.safetyChecker.CheckError(op, ownership)
}

// determineOwnership determines resource ownership given an owner ID
func (a *Applier) determineOwnership(resourceOwnerID string) safety.ResourceOwnership {
	return safety.DetermineOwnership(resourceOwnerID, a.userID())
}

// ApplyOptions holds options for apply operation
type ApplyOptions struct {
	TemplateVars    map[string]interface{}
	DryRun          bool
	Force           bool
	ShowDiff        bool
	NoHooks         bool     // skip pre-apply hooks
	OverrideID      string   // override or inject resource ID (from --id flag)
	WriteID         bool     // write created resource ID back into the source file (from --write-id flag)
	Type            string   // document type override (from --type flag); forces generic document handling
	RequireExisting bool     // fail instead of creating when a document ID is missing (update semantics)
	Labels          []string // document labels (from --label flags); when non-empty, overrides labels in the payload

	// CreateSnapshot snapshots a document's current state before overwriting it
	// (from --create-snapshot). Documents only, and only on the update path:
	// there is nothing to snapshot when the document is being created.
	CreateSnapshot bool
	// SnapshotDescription describes the snapshot created by CreateSnapshot
	// (from --snapshot-description); ignored without CreateSnapshot.
	SnapshotDescription string

	// Overwrite updates a document over the changes made since the file's
	// version without a warning (from --overwrite). Without it such an update
	// goes ahead with a warning (StaleDocumentError.Warning), which a future
	// release will turn into a refusal. Documents only.
	Overwrite bool

	// WriteVersion writes a document's new version into the source file's root
	// "version" after a successful write, so that the file can be applied again
	// (from --write-version). Documents only, from a file that wraps the
	// content under "content"; never on a dry run or a failed write.
	WriteVersion bool

	// AdminAccess sends adminAccess=true on every API call a workflow or
	// settings apply makes (from --admin-access), so it can look up and update
	// a workflow or settings object the caller does not own. Workflows and
	// settings objects only.
	AdminAccess bool

	// inputFormat is the format the file is written in, set by Apply: the
	// warning of an update over changes made since shows the file's content
	// in it (see StaleDocumentError.Diff).
	inputFormat format.Format

	// Draft applies a workflow to its draft instead of the live workflow
	// (from `apply workflow --draft`). Workflows only.
	Draft bool

	// Resource is the resource type the caller named (`apply <type> -f`). When
	// set, it replaces content-based detection: the caller has declared what
	// the file is, so a heuristic must not override it. Empty keeps detection
	// (`apply -f`). Only the types in ExplicitResourceTypes are accepted.
	Resource ResourceType
}

// ExplicitResourceTypes are the resource types `apply <type> -f` accepts, in
// the order they are listed to the user.
var ExplicitResourceTypes = []ResourceType{
	ResourceAnomalyDetector,
	ResourceBucket,
	ResourceDashboard,
	ResourceDocument,
	ResourceNotebook,
	ResourceSegment,
	ResourceSettings,
	ResourceSLO,
	ResourceWorkflow,
}

// isExplicitResourceType reports whether t may be named with `apply <type>`.
func isExplicitResourceType(t ResourceType) bool {
	return slices.Contains(ExplicitResourceTypes, t)
}

// fileFormat is the format data, an apply's file, is written in: JSON when
// it opens as a JSON object or array, YAML otherwise.
func fileFormat(data []byte) format.Format {
	data = bytes.TrimLeft(bytes.TrimPrefix(data, utf8BOM), " \t\r\n")
	if len(data) > 0 && (data[0] == '{' || data[0] == '[') {
		return format.FormatJSON
	}
	return format.FormatYAML
}

// documentInput reports whether the input must be one document: --type, or
// update document (RequireExisting). apply without --type still takes lists.
func (o ApplyOptions) documentInput() bool {
	return o.Type != "" || o.RequireExisting
}

// ResourceType represents the type of resource
type ResourceType string

const (
	ResourceWorkflow              ResourceType = "workflow"
	ResourceSchedulingRule        ResourceType = "scheduling-rule"
	ResourceDashboard             ResourceType = "dashboard"
	ResourceNotebook              ResourceType = "notebook"
	ResourceSLO                   ResourceType = "slo"
	ResourceBucket                ResourceType = "bucket"
	ResourceSettings              ResourceType = "settings"
	ResourceAWSMonitoringConfig   ResourceType = "aws_monitoring_config"
	ResourceAzureConnection       ResourceType = "azure_connection"
	ResourceAzureMonitoringConfig ResourceType = "azure_monitoring_config"
	ResourceGCPConnection         ResourceType = "gcp_connection"
	ResourceGCPMonitoringConfig   ResourceType = "gcp_monitoring_config"
	ResourceExtensionConfig       ResourceType = "extension_config"
	ResourceSegment               ResourceType = "segment"
	ResourceAnomalyDetector       ResourceType = "anomaly_detector"
	ResourceDocument              ResourceType = "document"
	ResourceUnknown               ResourceType = "unknown"
)

// Apply applies a resource configuration from file.
// Returns a slice of results (most resource types return a single-element slice;
// connection resources may return multiple results when applying a list).
func (a *Applier) Apply(fileData []byte, opts ApplyOptions) ([]ApplyResult, error) {
	// A Feature Management file says what it is in its kind, and none of
	// its kinds is applied here: refuse it before --type or any field
	// sniffing can route it elsewhere.
	if err := DetectFeatureManagementFile(fileData, a.sourceFile); err != nil {
		return nil, err
	}
	opts.inputFormat = fileFormat(fileData)

	if opts.Resource != "" {
		if !isExplicitResourceType(opts.Resource) {
			return nil, fmt.Errorf("unsupported resource type: %s", opts.Resource)
		}
		// --type names a document type, so it fits only `apply document`.
		if opts.Type != "" && opts.Resource != ResourceDocument {
			return nil, fmt.Errorf("--type cannot be used with apply %s: it names a document type; use 'dtctl apply document --type %s'", opts.Resource, opts.Type)
		}
	}

	// Plain-text document types (markdown) are uploaded as written, so skip the
	// JSON/YAML conversion below. A file can also name the type itself (an
	// export from 'get document -o yaml', or a {"type":"markdown","content":...}
	// wrapper): the generic document path would upload that object as the body.
	// A named resource other than document has said what the file is, so it
	// is never read as a raw document.
	rawDocumentAllowed := opts.Resource == "" || opts.Resource == ResourceDocument
	if rawDocumentAllowed && opts.Type == "" && !document.HasMarkdownExtension(a.sourceFile) {
		opts.Type = document.RawTypeOf(fileData)
	}
	if rawDocumentAllowed && document.IsRawType(opts.Type) {
		return a.applyRawDocument(fileData, opts)
	}

	// Convert to JSON. Document input must be one object.
	var jsonData []byte
	var err error
	if opts.documentInput() {
		jsonData, err = format.ConvertObject(fileData)
		if err != nil {
			// --type names one document, so say which flag asked for an object.
			var inputErr *format.InputError
			if opts.Type != "" && errors.As(err, &inputErr) {
				return nil, &format.InputError{Message: "--type " + opts.Type + " takes one document: " + inputErr.Message, Hint: inputErr.Hint}
			}
			return nil, err
		}
	} else {
		jsonData, err = format.ValidateAndConvert(fileData)
		if err != nil {
			return nil, fmt.Errorf("invalid file format: %w", err)
		}
		// One resource or a list of them; a scalar is neither.
		if !bytes.HasPrefix(bytes.TrimSpace(jsonData), []byte("[")) {
			if err := format.RequireObject(jsonData); err != nil {
				return nil, err
			}
		}
	}

	// Apply template rendering if variables provided
	if len(opts.TemplateVars) > 0 {
		rendered, err := template.RenderTemplate(string(jsonData), opts.TemplateVars)
		if err != nil {
			return nil, fmt.Errorf("template rendering failed: %w", err)
		}
		jsonData = []byte(rendered)
	}

	// Determine resource type. An explicit --type (opts.Type) forces generic
	// document handling and bypasses content-based detection: the user has
	// declared the type, so we must not let a heuristic override it (e.g. a
	// custom document whose content happens to carry a "tasks" field).
	// Template rendering may have changed the shape, so check again.
	if opts.documentInput() {
		if err := format.RequireObject(jsonData); err != nil {
			return nil, err
		}
	}
	var resourceType ResourceType
	var isArray bool
	var det detected
	switch {
	case opts.Type != "":
		resourceType = ResourceDocument
	case opts.Resource != "":
		// The caller named the type: no detection, only the shape check
		// detection would otherwise have done.
		resourceType = opts.Resource
		isArray = bytes.HasPrefix(bytes.TrimSpace(jsonData), []byte("["))
		if err := checkExplicitResource(resourceType, jsonData, isArray, opts); err != nil {
			return nil, err
		}
	default:
		var doc map[string]interface{}
		resourceType, isArray, doc, err = detectResourceTypeDecoded(jsonData)
		if err != nil {
			return nil, err
		}
		det = detected{data: jsonData, doc: doc}
	}

	// Refuse --admin-access for a non-workflow before anything runs, the
	// pre-apply hook included: the file can only fail, so the hook would run
	// for nothing.
	if err := checkAdminAccess(resourceType, opts); err != nil {
		return nil, err
	}

	if err := checkWriteVersion(resourceType, isArray, opts); err != nil {
		return nil, err
	}

	// Array input: split into individual elements and apply each one
	if isArray {
		return a.applyList(resourceType, jsonData, opts)
	}

	// Inject override ID if provided via --id flag.
	// This merges the ID into the JSON before any resource handler sees it,
	// so all resource types benefit uniformly.
	if opts.OverrideID != "" {
		if opts.Resource != "" {
			// A named type knows its identity field, so --id goes where its
			// handler reads the identity, ahead of one the file carries.
			jsonData, err = injectIdentity(jsonData, identityField(resourceType), opts.OverrideID)
		} else {
			jsonData, err = injectID(jsonData, opts.OverrideID)
		}
		if err != nil {
			return nil, fmt.Errorf("failed to inject --id into resource: %w", err)
		}
		// Detection decoded the bytes before the id went in.
		det = detected{}
	}

	// Refused before the hook runs, and on a dry run as on the write.
	if err := checkWriteVersionEnvelope(resourceType, jsonData, opts); err != nil {
		return nil, err
	}

	// Run pre-apply hook (if configured and not skipped)
	if err := a.runPreApplyHook(resourceType, jsonData, opts); err != nil {
		return nil, err
	}

	if opts.DryRun {
		result, err := a.dryRun(resourceType, jsonData, det, opts)
		if err != nil {
			return nil, err
		}
		return []ApplyResult{result}, nil
	}

	// Applied for real, only a document's handler decodes its bytes as an
	// object. Every other handler decodes them into a type of its own, so it
	// is not given detection's object to keep alive across its API calls.
	if !isDocument(resourceType) {
		det = detected{}
	}
	results, err := a.applySingle(resourceType, jsonData, det, opts)
	if err != nil {
		return nil, err
	}

	// Run post-apply hook (if configured and not skipped).
	// Any hook failure is surfaced as a warning on stderr — the resource
	// is already persisted, so it does not flip the overall exit status.
	a.runPostApplyHook(resourceType, results, opts)

	return results, nil
}

// runPreApplyHook runs the pre-apply hook (if configured and not skipped) on
// data, the resource as it will be sent. A non-zero exit rejects the apply.
func (a *Applier) runPreApplyHook(resourceType ResourceType, data []byte, opts ApplyOptions) error {
	if opts.NoHooks || a.preApplyHook == "" {
		return nil
	}
	return RunPreApplyHook(a.preApplyHook, string(resourceType), a.sourceFile, data, a.hookStdoutWriter(), a.hookStderrWriter())
}

// runPostApplyHook runs the post-apply hook for a successful (or partially
// successful) apply, once per Apply() call. Hook stdout is forwarded to the
// configured stdout writer (os.Stdout by default; redirect via
// WithHookOutputs in agent mode); hook stderr goes to the stderr writer.
// A non-zero exit is reported as a warning but does not fail the apply.
//
// If results is empty, the hook is skipped: there is nothing for it to act on.
func (a *Applier) runPostApplyHook(resourceType ResourceType, results []ApplyResult, opts ApplyOptions) {
	if opts.NoHooks || a.postApplyHook == "" || opts.DryRun {
		return
	}
	if len(results) == 0 {
		return
	}

	// Marshal the apply result(s) as JSON for the hook's stdin. Always use
	// an array shape so the hook can iterate uniformly even for single
	// resources.
	stdinJSON, err := json.Marshal(results)
	if err != nil {
		fmt.Fprintf(a.hookStderrWriter(), "Warning: failed to marshal apply result for post-apply hook: %v\n", err)
		return
	}

	RunPostApplyHook(a.postApplyHook, string(resourceType), a.sourceFile, stdinJSON, a.hookStdoutWriter(), a.hookStderrWriter())
}

// RunPreApplyHook runs a pre-apply hook command on the resource JSON, with
// the resource type and source file as its last two arguments, and forwards
// its output. A non-zero exit rejects the resource with *HookRejectedError.
// Typed apply commands, which do not go through an Applier, call it directly.
func RunPreApplyHook(command, resourceType, sourceFile string, jsonData []byte, stdout, stderr io.Writer) error {
	result, err := hook.RunPreApply(context.Background(), command, resourceType, sourceFile, jsonData)
	if err != nil {
		return err
	}
	if result.Stdout != "" {
		fmt.Fprint(stdout, result.Stdout)
	}
	if result.Stderr != "" {
		fmt.Fprint(stderr, result.Stderr)
	}
	if result.ExitCode != 0 {
		return &HookRejectedError{Command: command, ExitCode: result.ExitCode, Stdout: result.Stdout, Stderr: result.Stderr}
	}
	return nil
}

// RunPostApplyHook runs a post-apply hook command on the apply result JSON
// and forwards its output, success or failure. The resource is already
// persisted, so a hook that fails to run or exits non-zero is a warning on
// stderr, not an error.
func RunPostApplyHook(command, resourceType, sourceFile string, resultJSON []byte, stdout, stderr io.Writer) {
	result, err := hook.RunPostApply(context.Background(), command, resourceType, sourceFile, resultJSON)
	if err != nil {
		fmt.Fprintf(stderr, "Warning: post-apply hook failed to execute: %v\n", err)
		return
	}
	if result.Stdout != "" {
		fmt.Fprint(stdout, result.Stdout)
	}
	if result.Stderr != "" {
		fmt.Fprint(stderr, result.Stderr)
	}
	if result.ExitCode != 0 {
		fmt.Fprintf(stderr, "Warning: post-apply hook exited with code %d (resource was applied successfully)\n", result.ExitCode)
	}
}

// checkAdminAccess refuses --admin-access for anything but a workflow or a
// settings object. Only the Automation and Settings APIs have the parameter
// wired; silently applying a dashboard without it would leave the caller
// believing they had acted as an administrator.
func checkAdminAccess(resourceType ResourceType, opts ApplyOptions) error {
	if opts.AdminAccess && resourceType != ResourceWorkflow && resourceType != ResourceSettings {
		return fmt.Errorf("--admin-access applies to workflows and settings objects only, not %s", resourceType)
	}
	return nil
}

// applySingle applies a single resource object and returns the result.
func (a *Applier) applySingle(resourceType ResourceType, jsonData []byte, det detected, opts ApplyOptions) ([]ApplyResult, error) {
	var result ApplyResult
	var err error

	// Connection resources can return multiple results
	switch resourceType {
	case ResourceAzureConnection:
		return a.applyAzureConnection(jsonData)
	case ResourceGCPConnection:
		return a.applyGCPConnection(jsonData)
	default:
		// All other resource types return a single result
	}

	// Apply single-result resource types
	switch resourceType {
	case ResourceWorkflow:
		result, err = a.applyWorkflow(jsonData, opts)
	case ResourceSchedulingRule:
		result, err = a.applySchedulingRule(jsonData, opts)
	case ResourceDashboard:
		result, err = a.applyDocument(jsonData, "dashboard", det, opts)
	case ResourceNotebook:
		result, err = a.applyDocument(jsonData, "notebook", det, opts)
	case ResourceDocument:
		// Generic document of any type. opts.Type wins when set (--type flag);
		// otherwise applyDocument resolves the type from the payload's "type" field.
		result, err = a.applyDocument(jsonData, opts.Type, det, opts)
	case ResourceSLO:
		result, err = a.applySLO(jsonData, opts)
	case ResourceBucket:
		result, err = a.applyBucket(jsonData, opts)
	case ResourceSettings:
		result, err = a.applySettings(jsonData, opts)
	case ResourceAWSMonitoringConfig:
		result, err = a.applyAWSMonitoringConfig(jsonData)
	case ResourceAzureMonitoringConfig:
		result, err = a.applyAzureMonitoringConfig(jsonData)
	case ResourceGCPMonitoringConfig:
		result, err = a.applyGCPMonitoringConfig(jsonData)
	case ResourceExtensionConfig:
		result, err = a.applyExtensionConfig(jsonData)
	case ResourceSegment:
		result, err = a.applySegment(jsonData)
	case ResourceAnomalyDetector:
		result, err = a.applyAnomalyDetector(jsonData)
	default:
		return nil, fmt.Errorf("unsupported resource type: %s", resourceType)
	}
	if err != nil {
		return nil, err
	}
	return []ApplyResult{result}, nil
}

// applyList splits a JSON array into individual elements and applies each one.
// It continues on error, collecting all results and returning a combined error
// summary so that a single failure does not abort the entire batch.
func (a *Applier) applyList(resourceType ResourceType, data []byte, opts ApplyOptions) ([]ApplyResult, error) {
	// --id flag makes no sense for arrays (which element gets the ID?)
	if opts.OverrideID != "" {
		return nil, fmt.Errorf("--id flag cannot be used with array input (array contains %s resources)", resourceType)
	}

	var elements []json.RawMessage
	if err := json.Unmarshal(data, &elements); err != nil {
		return nil, fmt.Errorf("failed to parse JSON array: %w", err)
	}

	// Run pre-apply hook once on the full array (if configured and not skipped)
	if err := a.runPreApplyHook(resourceType, data, opts); err != nil {
		return nil, err
	}

	var results []ApplyResult
	var errors []string

	for i, elem := range elements {
		if opts.DryRun {
			r, err := a.dryRun(resourceType, elem, detected{}, opts)
			if err != nil {
				errors = append(errors, fmt.Sprintf("item %d: %s", i+1, err))
				continue
			}
			results = append(results, r)
			continue
		}

		itemResults, err := a.applySingle(resourceType, elem, detected{}, opts)
		if err != nil {
			errors = append(errors, fmt.Sprintf("item %d: %s", i+1, err))
			continue
		}
		results = append(results, itemResults...)
	}

	// Run post-apply hook for the resources that were actually persisted —
	// even if some items in the batch failed. Skipping it on partial failure
	// would leave notification/cleanup hooks unfired for resources the API
	// already accepted, which is the worst outcome for the user. The hook
	// is a no-op when results is empty (see runPostApplyHook).
	a.runPostApplyHook(resourceType, results, opts)

	if len(errors) > 0 {
		return results, &ListApplyError{
			Total:    len(elements),
			Failed:   len(errors),
			Messages: errors,
		}
	}

	return results, nil
}

// checkExplicitResource refuses input that `apply <type>` cannot apply as the
// resourceType the caller named, before any hook runs or any element is sent.
// It does not second-guess the content: the point of naming the type is that
// detection may get it wrong. It refuses:
//   - an empty array, which has nothing to apply;
//   - --write-id with an array, since the write-back stamps one id into the
//     file and an array has no single place for it;
//   - for `apply document`, an array holding a raw (markdown) document, which
//     is uploaded only from a file of its own;
//   - for `apply dashboard`/`apply notebook`, a document whose own "type" names
//     another kind, which would otherwise be stored as the wrong kind.
func checkExplicitResource(resourceType ResourceType, data []byte, isArray bool, opts ApplyOptions) error {
	var items []json.RawMessage
	if isArray {
		if err := json.Unmarshal(data, &items); err != nil {
			return fmt.Errorf("failed to parse JSON array: %w", err)
		}
		if len(items) == 0 {
			return fmt.Errorf("empty array: nothing to apply")
		}
		if opts.WriteID {
			return fmt.Errorf("--write-id cannot be used with array input: there is no single place to write the IDs of %d resources back to", len(items))
		}
	} else {
		items = []json.RawMessage{data}
	}
	for i, item := range items {
		var doc map[string]interface{}
		if err := json.Unmarshal(item, &doc); err != nil {
			// Not an object: the handler reports it in its own words.
			continue
		}
		docType, _ := doc["type"].(string)
		where := ""
		if isArray {
			where = fmt.Sprintf("item %d: ", i+1)
		}
		switch resourceType {
		case ResourceBucket:
			// A bucket has no create-vs-update by id: its handler looks the
			// name up, and `apply -f` only called a file a bucket when it
			// had one. --id supplies it for a single bucket.
			if !isArray && opts.OverrideID != "" {
				continue
			}
			if bucketNameOf(item) == "" {
				return fmt.Errorf("%sbucketName is required: it names the bucket to create or update", where)
			}
		case ResourceDocument:
			if isArray && document.IsRawType(docType) {
				return fmt.Errorf("%sa %q document is uploaded from a file of its own: apply it with 'dtctl apply document -f <file>'", where, docType)
			}
		case ResourceDashboard, ResourceNotebook:
			if docType == "" || docType == string(resourceType) {
				continue
			}
			return fmt.Errorf("%sthe file is a %q document, not a %s; use '%s' instead, or 'dtctl apply -f' to detect the type", where, docType, resourceType, documentCommandFor(docType))
		}
	}
	return nil
}

// checkRawDocumentInput refuses, for `apply document`, a raw (markdown) input
// that is a list of document envelopes: the raw path uploads its input as one
// body, so `--type markdown --id <id>` would overwrite the target with the
// whole list. data is the input as it will be uploaded, after template
// rendering; an element with a "content" key marks a list of documents.
//
// Which lists count depends on what the input says it is:
//   - a .md or .markdown file is markdown text: never refused;
//   - a .yaml, .yml or .json file is structured data: a YAML or JSON list of
//     envelopes is refused;
//   - anything else (stdin, .txt): only a JSON array is refused. A YAML block
//     list (`- type: bug`, `  content: crash`) is also how markdown writes a
//     bullet list, and no field test tells the two apart, so it uploads as
//     markdown, as every list did before. Markdown text is not a JSON array
//     of objects.
func checkRawDocumentInput(data []byte, sourceFile string) error {
	if document.HasMarkdownExtension(sourceFile) {
		return nil
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	var jsonData []byte
	switch {
	case hasStructuredExtension(sourceFile):
		converted, err := format.ValidateAndConvert(trimmed)
		if err != nil {
			return nil
		}
		jsonData = converted
	case bytes.HasPrefix(trimmed, []byte("[")) && json.Valid(trimmed):
		jsonData = trimmed
	default:
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(jsonData, &items); err != nil {
		return nil // not a list
	}
	for i, item := range items {
		var obj map[string]interface{}
		if json.Unmarshal(item, &obj) != nil {
			continue
		}
		if _, ok := obj["content"]; ok {
			return fmt.Errorf("item %d: the file is a list of documents; a markdown document is uploaded from a file of its own: apply each with 'dtctl apply document -f <file>'", i+1)
		}
	}
	return nil
}

// hasStructuredExtension reports whether path names a YAML or JSON file.
func hasStructuredExtension(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml", ".json":
		return true
	}
	return false
}

// documentCommandFor names the `apply <type>` command for a document of
// docType.
func documentCommandFor(docType string) string {
	if docType == string(ResourceDashboard) || docType == string(ResourceNotebook) {
		return "dtctl apply " + docType
	}
	return "dtctl apply document"
}

// checkStoredDocumentKind refuses an update through `apply dashboard` or
// `apply notebook` of a stored document of another kind: --id, or an id in the
// file, can name any document, and the update would replace a notebook's
// content with a dashboard's.
func checkStoredDocumentKind(opts ApplyOptions, id, storedType string) error {
	if opts.Resource != ResourceDashboard && opts.Resource != ResourceNotebook {
		return nil
	}
	if storedType == string(opts.Resource) {
		return nil
	}
	if storedType == "" {
		// The kind cannot be checked, so the update cannot be shown to be safe.
		return fmt.Errorf("cannot verify that document %q is a %s: its metadata names no type; use 'dtctl apply document' to update it regardless", id, opts.Resource)
	}
	return fmt.Errorf("document %q is a %q, not a %s; use '%s' to update it", id, storedType, opts.Resource, documentCommandFor(storedType))
}

// identityField is the field whose value identifies an existing resource of
// type t to its apply handler: where --id must go for `apply <type>`.
func identityField(t ResourceType) string {
	switch t {
	case ResourceSettings, ResourceAnomalyDetector:
		return "objectId"
	case ResourceSegment:
		return "uid"
	case ResourceBucket:
		return "bucketName"
	default:
		return "id"
	}
}

// injectIdentity returns data with key set to id, ahead of every other field,
// keeping the order of the rest. For "id" it is injectID. For any other key it
// also drops every spelling of key that differs only in case (objectid,
// bucketname from YAML saved before 1.0): handlers read those too, and Go's
// JSON decoding matches field names regardless of case.
func injectIdentity(data []byte, key, id string) ([]byte, error) {
	if key == "id" {
		return injectID(data, id)
	}
	if err := format.RequireObject(data); err != nil {
		return nil, err
	}
	rawKey, err := json.Marshal(key)
	if err != nil {
		return nil, err
	}
	rawID, err := json.Marshal(id)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if _, err := dec.Token(); err != nil { // the opening brace
		return nil, err
	}
	var out bytes.Buffer
	out.WriteByte('{')
	out.Write(rawKey)
	out.WriteByte(':')
	out.Write(rawID)
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		name, _ := tok.(string)
		if strings.EqualFold(name, key) {
			continue
		}
		rawName, _ := json.Marshal(name)
		out.WriteByte(',')
		out.Write(rawName)
		out.WriteByte(':')
		out.Write(value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// isDocument reports whether resources of type t are applied as documents.
func isDocument(t ResourceType) bool {
	return t == ResourceDashboard || t == ResourceNotebook || t == ResourceDocument
}

// detectResourceType determines the resource type from JSON data.
// Returns the resource type and whether the input is an array of resources.
func detectResourceType(data []byte) (ResourceType, bool, error) {
	resourceType, isArray, _, err := detectResourceTypeDecoded(data)
	return resourceType, isArray, err
}

// detectResourceTypeDecoded is detectResourceType that also returns the object
// it decoded, so that the handler need not decode it again: for a single object
// that was detected, and nil for an array or on an error.
func detectResourceTypeDecoded(data []byte) (ResourceType, bool, map[string]interface{}, error) {
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
		resourceType, isArray, err := detectArrayResourceType(data)
		return resourceType, isArray, nil, err
	}

	var raw map[string]interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return ResourceUnknown, false, nil, fmt.Errorf("failed to parse JSON: %w", err)
	}
	resourceType, isArray, err := classifyObject(raw)
	if err != nil {
		return resourceType, isArray, nil, err
	}
	return resourceType, isArray, raw, nil
}

// detectArrayResourceType detects the type of an array from its first element.
func detectArrayResourceType(data []byte) (ResourceType, bool, error) {
	var rawList []json.RawMessage
	if err := json.Unmarshal(data, &rawList); err != nil {
		return ResourceUnknown, false, fmt.Errorf("failed to parse JSON array: %w", err)
	}
	if len(rawList) == 0 {
		return ResourceUnknown, false, fmt.Errorf("empty array: cannot detect resource type")
	}
	// Detect type from the first element
	elemType, _, err := detectResourceType(rawList[0])
	if err != nil {
		return ResourceUnknown, false, fmt.Errorf("cannot detect resource type from array element: %w", err)
	}
	return elemType, true, nil
}

// classifyObject detects the type of a single object from its decoded fields.
func classifyObject(raw map[string]interface{}) (ResourceType, bool, error) {
	// Azure Connection detection (single object)
	if schema, ok := raw["schemaId"].(string); ok && schema == azureconnection.SchemaID {
		return ResourceAzureConnection, false, nil
	}
	if schema, ok := raw["schemaId"].(string); ok && schema == gcpconnection.SchemaID {
		return ResourceGCPConnection, false, nil
	}
	// Anomaly Detector detection (raw Settings format)
	if schema, ok := raw["schemaId"].(string); ok && schema == anomalydetector.SchemaID {
		return ResourceAnomalyDetector, false, nil
	}

	// Azure Monitoring Config detection
	if scope, ok := raw["scope"].(string); ok && scope == "integration-azure" {
		return ResourceAzureMonitoringConfig, false, nil
	}

	// GCP Monitoring Config detection
	if scope, ok := raw["scope"].(string); ok && scope == "integration-gcp" {
		return ResourceGCPMonitoringConfig, false, nil
	}

	// AWS Monitoring Config detection
	if scope, ok := raw["scope"].(string); ok && scope == "integration-aws" {
		return ResourceAWSMonitoringConfig, false, nil
	}

	// Check for explicit type field
	if typeField, ok := raw["type"].(string); ok {
		switch typeField {
		case "dashboard":
			return ResourceDashboard, false, nil
		case "notebook":
			return ResourceNotebook, false, nil
		case "extension_monitoring_config":
			return ResourceExtensionConfig, false, nil
		}
	}

	// Heuristic detection based on field presence
	// Workflows have a "tasks" field; "trigger" may be absent for manual triggers
	if _, hasTasks := raw["tasks"]; hasTasks {
		return ResourceWorkflow, false, nil
	}

	// Scheduling rules are identified by their mandatory ruleType discriminator,
	// which is unique to this resource and names the body field that follows.
	if rt, ok := raw["ruleType"].(string); ok {
		switch rt {
		case "rrule", "grouping", "fixed_offset", "relative_offset":
			return ResourceSchedulingRule, false, nil
		}
	}

	// Documents have "metadata" or "content" at root level
	if _, hasMetadata := raw["metadata"]; hasMetadata {
		// Further distinguish between dashboard, notebook, and custom types
		if typeField, ok := raw["type"].(string); ok && typeField != "" {
			switch typeField {
			case "dashboard":
				return ResourceDashboard, false, nil
			case "notebook":
				return ResourceNotebook, false, nil
			default:
				return ResourceDocument, false, nil // Custom document type
			}
		}
		return ResourceDashboard, false, nil // Default to dashboard for documents
	}

	// Check for direct content format (tiles for dashboard, sections for notebook)
	if _, hasTiles := raw["tiles"]; hasTiles {
		return ResourceDashboard, false, nil
	}
	if _, hasSections := raw["sections"]; hasSections {
		return ResourceNotebook, false, nil
	}

	// Also check for "content" field which contains the actual document
	if content, hasContent := raw["content"]; hasContent {
		if contentMap, ok := content.(map[string]interface{}); ok {
			if _, hasTiles := contentMap["tiles"]; hasTiles {
				return ResourceDashboard, false, nil
			}
			if _, hasSections := contentMap["sections"]; hasSections {
				return ResourceNotebook, false, nil
			}
		}
	}

	// SLOs have "name" plus "criteria" and/or an SLI (customSli or
	// sliReference). Output omits an empty criteria list, so an SLI alone is
	// enough to recognize an exported SLO. An SLO has no "type": a document
	// whose own type is set (acme:config) keeps its type even if its content
	// happens to carry a customSli.
	_, hasDocType := raw["type"].(string)
	if _, hasName := raw["name"]; hasName && !hasDocType {
		if _, hasCustomSli := rawField(raw, "customSli"); hasCustomSli {
			return ResourceSLO, false, nil
		}
		if _, hasSliRef := rawField(raw, "sliReference"); hasSliRef {
			return ResourceSLO, false, nil
		}
	}
	if _, hasCriteria := raw["criteria"]; hasCriteria {
		if _, hasName := raw["name"]; hasName {
			// If it has criteria and name but no tasks/trigger, it's likely an SLO
			if _, hasTasks := raw["tasks"]; !hasTasks {
				return ResourceSLO, false, nil
			}
		}
	}

	// Buckets have "bucketName" and "table" fields
	if _, hasBucketName := rawField(raw, "bucketName"); hasBucketName {
		if _, hasTable := raw["table"]; hasTable {
			return ResourceBucket, false, nil
		}
	}

	// Settings objects have "schemaId"/"schemaid", "scope", and "value" fields
	// Check both camelCase (API and current YAML format) and lowercase (YAML saved before 1.0)
	var schemaIDValue string
	hasSchemaID := false
	if v, ok := raw["schemaId"].(string); ok {
		hasSchemaID = true
		schemaIDValue = v
	} else if v, ok := raw["schemaid"].(string); ok {
		hasSchemaID = true
		schemaIDValue = v
	}

	if hasSchemaID {
		if schemaIDValue == azureconnection.SchemaID {
			// This is a single Azure Connection (credential), not a list
			return ResourceAzureConnection, false, nil
		}
		if schemaIDValue == gcpconnection.SchemaID {
			return ResourceGCPConnection, false, nil
		}
		if schemaIDValue == anomalydetector.SchemaID {
			return ResourceAnomalyDetector, false, nil
		}
		if _, hasScope := raw["scope"]; hasScope {
			if _, hasValue := raw["value"]; hasValue {
				if scope, ok := raw["scope"].(string); ok && scope == "integration-gcp" {
					return ResourceGCPMonitoringConfig, false, nil
				}
				if scope, ok := raw["scope"].(string); ok && scope == "integration-azure" {
					return ResourceAzureMonitoringConfig, false, nil
				}
				if scope, ok := raw["scope"].(string); ok && scope == "integration-aws" {
					return ResourceAWSMonitoringConfig, false, nil
				}
				return ResourceSettings, false, nil
			}
		}
	}

	// A cloud connection exported before the field projection was fixed carries
	// only objectId and value — the Settings API list used to strip schemaId and
	// scope — which leaves the authentication type in the value as the
	// document's only marker. Without this, the flattened "type" field sends
	// such a file down the generic document path and an apply creates a document
	// named after the auth type instead of updating the connection.
	// See https://github.com/Dynatrace/dtctl/issues/509
	if valueMap, ok := raw["value"].(map[string]interface{}); ok {
		valueType, _ := valueMap["type"].(string)
		// The hyperscaler connection schemas are discriminated unions: the value
		// carries "type" *and* a sub-object named after it. Requiring both is
		// what keeps this fallback from claiming a foreign settings object whose
		// value merely happens to have a "type" of, say, "clientSecret" — the
		// connection appliers re-marshal the value through their own struct and
		// would silently drop every field that struct does not model.
		if _, hasDiscriminant := valueMap[valueType]; hasDiscriminant {
			switch valueType {
			case azureconnection.TypeFederatedIdentityCredential, azureconnection.TypeClientSecret:
				return ResourceAzureConnection, false, nil
			case gcpconnection.TypeServiceAccountImpersonation:
				return ResourceGCPConnection, false, nil
			case awsconnection.TypeRoleBased:
				// dtctl has no AWS connection applier: an AWS connection is a plain
				// Settings object, and the settings path updates it by objectId.
				return ResourceSettings, false, nil
			}
		}
	}

	// Anomaly Detector detection (flattened format): "analyzer" with "name" subfield + "eventTemplate"
	if analyzerRaw, hasAnalyzer := raw["analyzer"]; hasAnalyzer {
		if _, hasEventTemplate := rawField(raw, "eventTemplate"); hasEventTemplate {
			if analyzerMap, ok := analyzerRaw.(map[string]interface{}); ok {
				if _, hasName := analyzerMap["name"]; hasName {
					return ResourceAnomalyDetector, false, nil
				}
			}
		}
	}

	// Filter segments: "includes" + "isPublic" is a positive, segment-specific marker.
	// We also check for "name" since it's required, and exclude known overlapping resources.
	if _, hasIncludes := raw["includes"]; hasIncludes {
		if _, hasIsPublic := rawField(raw, "isPublic"); hasIsPublic {
			return ResourceSegment, false, nil
		}
		// Fallback: "includes" + "name" without workflow/bucket/SLO markers
		if _, hasName := raw["name"]; hasName {
			_, hasTasks := raw["tasks"]
			_, hasBucketName := rawField(raw, "bucketName")
			_, hasCriteria := raw["criteria"]
			if !hasTasks && !hasBucketName && !hasCriteria {
				return ResourceSegment, false, nil
			}
		}
	}

	// Generic document fallback: any object carrying a non-empty string "type"
	// field that did not match a more specific resource above is treated as a
	// custom document (e.g. "launchpad", "acme:config"). This mirrors what
	// 'create document' accepts and enables round-trip apply/update of any
	// document type. Kept last so all specific detectors take precedence.
	if typeField, ok := raw["type"].(string); ok && typeField != "" {
		return ResourceDocument, false, nil
	}

	return ResourceUnknown, false, fmt.Errorf("could not detect resource type from file content")
}

// rawField looks key up in a decoded document under its API spelling and,
// failing that, all-lowercase: `-o yaml` printed lowercased field names
// (bucketname, customsli) before 1.0, and files saved then must still be
// recognized.
func rawField(raw map[string]interface{}, key string) (interface{}, bool) {
	if v, ok := raw[key]; ok {
		return v, true
	}
	v, ok := raw[strings.ToLower(key)]
	return v, ok
}

// dryRun validates what would be applied without actually applying.
// Returns a DryRunResult with structured information about the planned operation.
func (a *Applier) dryRun(resourceType ResourceType, data []byte, det detected, opts ApplyOptions) (ApplyResult, error) {
	doc, err := det.object(data)
	if err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}

	// For documents, check if it would be create or update
	if isDocument(resourceType) {
		docType := string(resourceType)
		if resourceType == ResourceDocument {
			// Resolve the concrete document type: --type wins, else payload "type".
			docType = opts.Type
			if docType == "" {
				docType, _ = doc["type"].(string)
			}
		}
		return a.dryRunDocument(docType, data, doc, isDocumentExport(doc, docType), opts)
	}

	// Extension monitoring configs have specific fields
	if resourceType == ResourceExtensionConfig {
		return a.dryRunExtensionConfig(doc)
	}

	// A workflow draft upserts by id: an unknown id creates, and so does the
	// first draft of a deployed workflow. The guess below would call both an
	// update, and would not say that the draft is the target.
	if resourceType == ResourceWorkflow && opts.Draft {
		return a.dryRunWorkflowDraft(doc, opts)
	}

	// Anomaly detectors are validated against the schema server-side
	if resourceType == ResourceAnomalyDetector {
		return a.dryRunAnomalyDetector(data)
	}

	// Cloud resources resolve create vs update from "objectId" plus a lookup of
	// the live list by name, so each has its own dry run that repeats exactly
	// that resolution. See https://github.com/Dynatrace/dtctl/issues/509
	switch resourceType {
	case ResourceAWSMonitoringConfig:
		return a.dryRunAWSMonitoringConfig(data)
	case ResourceAzureMonitoringConfig:
		return a.dryRunAzureMonitoringConfig(data)
	case ResourceGCPMonitoringConfig:
		return a.dryRunGCPMonitoringConfig(data)
	case ResourceAzureConnection:
		return a.dryRunAzureConnection(doc)
	case ResourceGCPConnection:
		return a.dryRunGCPConnection(doc)
	case ResourceSettings:
		// Settings objects (and the legacy AWS connection exports routed here)
		// resolve create vs update by looking the objectId up, falling back to
		// a create that needs schemaId and scope. See
		// https://github.com/Dynatrace/dtctl/issues/521
		return a.dryRunSettings(doc, data, opts)
	}

	// `apply <type>` puts --id into the type's own identity field, which the
	// guess below does not read for segments and buckets: look them up the
	// way their apply does, so the preview names the same action.
	if opts.Resource != "" {
		switch resourceType {
		case ResourceSegment:
			return a.dryRunSegment(doc)
		case ResourceBucket:
			return a.dryRunBucket(data)
		}
	}

	// For other resources, return basic info
	id, _ := doc["id"].(string)
	name, _ := doc["name"].(string)
	if name == "" {
		name, _ = doc["title"].(string)
	}

	// Settings-style objects never carry an "id" field — they use "objectId"
	// (camelCase) or "objectid" (lowercase). Read those so that dry-run agrees
	// with actual apply for every resource that identifies itself that way, not
	// just for the "settings" type.
	// See https://github.com/Dynatrace/dtctl/issues/256 and /issues/509
	if id == "" {
		id = objectIDFromDoc(doc)
	}

	action := ActionCreated // assume create unless we can prove otherwise
	if id != "" {
		action = ActionUpdated // has ID, likely an update (best guess without API call)
	}

	return &DryRunResult{
		ApplyResultBase: ApplyResultBase{
			Action:       action,
			ResourceType: string(resourceType),
			ID:           id,
			Name:         name,
		},
	}, nil
}

// objectIDFromDoc reads the settings-style object id out of a decoded payload.
// The field is spelled "objectId" by the API and by `-o yaml`, and "objectid"
// in YAML saved before 1.0; neither is ever an "id".
func objectIDFromDoc(doc map[string]interface{}) string {
	if id, _ := doc["objectId"].(string); id != "" {
		return id
	}
	id, _ := doc["objectid"].(string)
	return id
}

// monitoringConfigDryRun builds the dry-run result for a cloud monitoring
// config once its apply path's create-vs-update resolution has run: a resolved
// objectID means the apply issues a PUT.
func monitoringConfigDryRun(resourceType, objectID, description, scope string, warnings []string) *DryRunResult {
	action := ActionCreated
	if objectID != "" {
		action = ActionUpdated
	}
	return &DryRunResult{
		ApplyResultBase: ApplyResultBase{
			Action:       action,
			ResourceType: resourceType,
			ID:           objectID,
			Name:         description,
			Warnings:     warnings,
		},
		Scope: scope,
	}
}

// capitalize capitalizes the first letter of a string
func capitalize(s string) string {
	if len(s) == 0 {
		return s
	}
	return string(s[0]-32) + s[1:]
}

// injectID sets the "id" field in a JSON object, overwriting any existing value.
// The object is rewritten field by field rather than through a map so the order
// of all other keys is preserved (apps such as Notebooks derive behaviour from
// it); the "id" field is written first.
func injectID(data []byte, id string) ([]byte, error) {
	rawID, err := json.Marshal(id)
	if err != nil {
		return nil, err
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil {
		return nil, err
	} else if tok != json.Delim('{') {
		return nil, fmt.Errorf("expected a JSON object")
	}

	var out bytes.Buffer
	out.WriteString(`{"id":`)
	out.Write(rawID)
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		if tok == "id" {
			continue
		}
		rawKey, _ := json.Marshal(tok)
		out.WriteByte(',')
		out.Write(rawKey)
		out.WriteByte(':')
		out.Write(value)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	// Reject trailing data so malformed input is not accepted as a truncated
	// document (json.Unmarshal enforces the same).
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("invalid JSON: unexpected data after top-level object")
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}
