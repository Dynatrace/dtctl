package exec

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
	"github.com/go-resty/resty/v2"
)

// WorkflowExecutor handles workflow execution
type WorkflowExecutor struct {
	client *client.Client
}

// NewWorkflowExecutor creates a new workflow executor
func NewWorkflowExecutor(c *client.Client) *WorkflowExecutor {
	return &WorkflowExecutor{client: c}
}

// WorkflowExecutionRequest represents a workflow execution request
type WorkflowExecutionRequest struct {
	Input  map[string]any         `json:"input,omitempty"`
	Params map[string]interface{} `json:"params,omitempty"`
	// Monitor asks the run endpoint of a deployed workflow to keep the
	// execution's details available for polling (monitor=true). The draft
	// run endpoint has no such parameter, so ExecuteDraft ignores it.
	Monitor bool `json:"-"`
}

// WorkflowExecutionResponse represents a workflow execution response
type WorkflowExecutionResponse struct {
	ID       string `json:"id"`
	Workflow string `json:"workflow"`
	State    string `json:"state"`
}

// Execute executes a workflow
func (e *WorkflowExecutor) Execute(workflowID string, req WorkflowExecutionRequest) (*WorkflowExecutionResponse, error) {
	httpReq := e.client.HTTP().R()
	if req.Monitor {
		httpReq.SetQueryParam("monitor", "true")
	}
	return postRun(httpReq, fmt.Sprintf("/platform/automation/v1/workflows/%s/run", httpclient.PathSegment(workflowID)), req, httpclient.MaxBodyDetails)
}

// ExecuteDraft runs the draft of a workflow (or an undeployed workflow)
// without deploying it. The draft run endpoint takes no monitor parameter
// (draft runs are always monitored), so req.Monitor is not consulted. A draft
// that fails validation is rejected with the field errors of every failing
// path, which the author needs whole, so its error details get the authoring
// cap rather than the diagnostic one.
func (e *WorkflowExecutor) ExecuteDraft(workflowID string, req WorkflowExecutionRequest) (*WorkflowExecutionResponse, error) {
	return postRun(e.client.HTTP().R(), fmt.Sprintf("/platform/automation/v1/workflows/%s/draft/run", httpclient.PathSegment(workflowID)), req, httpclient.MaxAuthoringDetails)
}

// postRun posts the run request body to path; detailsLimit caps the error
// details in bytes.
func postRun(httpReq *resty.Request, path string, req WorkflowExecutionRequest, detailsLimit int) (*WorkflowExecutionResponse, error) {
	var result WorkflowExecutionResponse

	resp, err := httpReq.
		SetHeader("Content-Type", "application/json").
		SetBody(req).
		SetResult(&result).
		Post(path)
	if err != nil {
		return nil, fmt.Errorf("failed to execute workflow: %w", err)
	}

	if resp.IsError() {
		return nil, formatWorkflowAPIErrorLimit("workflow execution failed", resp.StatusCode(), resp.String(), detailsLimit)
	}

	return &result, nil
}

// ParseParams parses key=value parameter strings
func ParseParams(paramStrings []string) (map[string]string, error) {
	params := make(map[string]string)

	for _, p := range paramStrings {
		parts := strings.SplitN(p, "=", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid parameter format: %s (expected key=value)", p)
		}
		params[parts[0]] = parts[1]
	}

	return params, nil
}

// ExecutionStatus represents the status of a workflow execution
type ExecutionStatus struct {
	ID        string     `json:"id"`
	Workflow  string     `json:"workflow"`
	State     string     `json:"state"`
	StateInfo *string    `json:"stateInfo,omitempty"`
	StartedAt time.Time  `json:"startedAt"`
	EndedAt   *time.Time `json:"endedAt,omitempty"`
	Runtime   int        `json:"runtime,omitempty"`
	Result    any        `json:"result,omitempty"`
}

// IsTerminalState returns true if the execution state is terminal (completed, failed, etc.)
func (s *ExecutionStatus) IsTerminalState() bool {
	switch s.State {
	case "SUCCESS", "ERROR", "CANCELED", "CANCELLED":
		return true
	default:
		return false
	}
}

// GetStatus retrieves the current status of an execution
func (e *WorkflowExecutor) GetStatus(executionID string) (*ExecutionStatus, error) {
	var result ExecutionStatus

	resp, err := e.client.HTTP().R().
		SetResult(&result).
		Get(fmt.Sprintf("/platform/automation/v1/executions/%s", httpclient.PathSegment(executionID)))

	if err != nil {
		return nil, fmt.Errorf("failed to get execution status: %w", err)
	}

	if resp.IsError() {
		return nil, formatWorkflowAPIError("failed to get execution status", resp.StatusCode(), resp.String())
	}

	return &result, nil
}

func formatWorkflowAPIError(prefix string, statusCode int, body string) error {
	return formatWorkflowAPIErrorLimit(prefix, statusCode, body, httpclient.MaxBodyDetails)
}

// formatWorkflowAPIErrorLimit is formatWorkflowAPIError with its own cap on
// the details, in bytes.
func formatWorkflowAPIErrorLimit(prefix string, statusCode int, body string, limit int) error {
	// Same parsing as CheckResponse: envelope message plus details, else the
	// capped body in Details. The body never enters the message.
	return fmt.Errorf("%s: %w", prefix, httpclient.ParseAPIErrorLimit(statusCode, http.StatusText(statusCode), []byte(body), limit))
}

// WaitOptions configures the wait behavior
type WaitOptions struct {
	PollInterval time.Duration
	Timeout      time.Duration
}

// DefaultWaitOptions returns sensible defaults for waiting
func DefaultWaitOptions() WaitOptions {
	return WaitOptions{
		PollInterval: 2 * time.Second,
		Timeout:      30 * time.Minute,
	}
}

// WaitForCompletion polls the execution status until it reaches a terminal state
func (e *WorkflowExecutor) WaitForCompletion(ctx context.Context, executionID string, opts WaitOptions) (*ExecutionStatus, error) {
	if opts.PollInterval == 0 {
		opts.PollInterval = 2 * time.Second
	}
	if opts.Timeout == 0 {
		opts.Timeout = 30 * time.Minute
	}

	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	ticker := time.NewTicker(opts.PollInterval)
	defer ticker.Stop()

	for {
		status, err := e.GetStatus(executionID)
		if err != nil {
			return nil, err
		}

		if status.IsTerminalState() {
			return status, nil
		}

		select {
		case <-ctx.Done():
			return status, httpclient.Timeoutf("timeout waiting for execution to complete (current state: %s)", status.State)
		case <-ticker.C:
			// Continue polling
		}
	}
}
