package cmd

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/util/format"
)

// parseYAMLOrJSON decodes a YAML or JSON document (JSON is YAML) into plain
// maps, slices and scalars.
func parseYAMLOrJSON(data []byte) (interface{}, error) {
	j, err := format.YAMLToJSON(data)
	if err != nil {
		return nil, err
	}
	var v interface{}
	if err := json.Unmarshal(j, &v); err != nil {
		return nil, err
	}
	return v, nil
}

// readStructuredFlag reads a YAML/JSON file flag ("-" for stdin).
func readStructuredFlag(ctx context.Context, flag, path string) (interface{}, error) {
	data, err := readFileFlag(ctx, flag, path)
	if err != nil {
		return nil, fmt.Errorf("read --%s %q: %w", flag, path, err)
	}
	v, err := parseYAMLOrJSON(data)
	if err != nil {
		return nil, &invalidInputError{err: fmt.Errorf("--%s %q: %w", flag, path, err)}
	}
	return v, nil
}

// readWorkflowFlag reads the workflow file named by --workflow.
func readWorkflowFlag(ctx context.Context, path string) (map[string]interface{}, error) {
	v, err := readStructuredFlag(ctx, "workflow", path)
	if err != nil {
		return nil, err
	}
	wf, ok := v.(map[string]interface{})
	if !ok {
		return nil, &invalidInputError{err: fmt.Errorf("--workflow %q does not hold a workflow object", path)}
	}
	return wf, nil
}

// triggerPart extracts the part of a workflow's trigger that a trigger command
// takes: the event trigger's configuration or the schedule.
func triggerPart(wf map[string]interface{}, kind string) (json.RawMessage, error) {
	trigger, _ := wf["trigger"].(map[string]interface{})
	var part interface{}
	switch kind {
	case "eventTrigger":
		et, _ := trigger["eventTrigger"].(map[string]interface{})
		part = et["triggerConfiguration"]
		if part == nil {
			return nil, &invalidInputError{err: fmt.Errorf("workflow has no event trigger (trigger.eventTrigger.triggerConfiguration)")}
		}
	case "schedule":
		part = trigger["schedule"]
		if part == nil {
			return nil, &invalidInputError{err: fmt.Errorf("workflow has no schedule trigger (trigger.schedule)")}
		}
	default:
		return nil, fmt.Errorf("unknown trigger kind %q", kind)
	}
	return json.Marshal(part)
}

// resolveTriggerInput returns the trigger part a verify/preview command works
// on, from exactly one of: the positional YAML/JSON, -f, or --workflow (which
// extracts it from a workflow file).
func resolveTriggerInput(cmd *cobra.Command, args []string, kind, noun string) (json.RawMessage, error) {
	ctx := cmdContext(cmd)
	file, _ := cmd.Flags().GetString("file")
	wfFile, _ := cmd.Flags().GetString("workflow")

	n := 0
	if len(args) > 0 {
		n++
	}
	if file != "" {
		n++
	}
	if wfFile != "" {
		n++
	}
	if n != 1 {
		return nil, &invalidInputError{err: fmt.Errorf("provide exactly one of: a positional %s, --file, or --workflow", noun)}
	}
	if file == "-" && wfFile == "-" {
		return nil, &invalidInputError{err: fmt.Errorf("only one of --file and --workflow can read stdin")}
	}

	switch {
	case wfFile != "":
		wf, err := readWorkflowFlag(ctx, wfFile)
		if err != nil {
			return nil, err
		}
		return triggerPart(wf, kind)
	case file != "":
		v, err := readStructuredFlag(ctx, "file", file)
		if err != nil {
			return nil, err
		}
		return json.Marshal(v)
	default:
		v, err := parseYAMLOrJSON([]byte(args[0]))
		if err != nil {
			return nil, &invalidInputError{err: fmt.Errorf("the %s is neither valid YAML nor JSON: %w", noun, err)}
		}
		return json.Marshal(v)
	}
}

// addTriggerInputFlags declares --file and --workflow.
func addTriggerInputFlags(c *cobra.Command, noun, workflowPath string) {
	c.Flags().StringP("file", "f", "", fmt.Sprintf(`read the %s (YAML or JSON) from a file ("-" for stdin)`, noun))
	markFileFlag(c, "file", fileValuePath)
	c.Flags().String("workflow", "", fmt.Sprintf(`take the %s from a workflow file (YAML or JSON, "-" for stdin): %s`, noun, workflowPath))
	markFileFlag(c, "workflow", fileValuePath)
	rejectEmptyFlag(c, "file")
	rejectEmptyFlag(c, "workflow")
}
