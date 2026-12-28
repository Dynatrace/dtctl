package apply

import (
	"errors"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/client"
)

func TestDetectFeatureManagementFile(t *testing.T) {
	for _, tc := range []struct {
		name, data, want string
	}{
		{"yaml feature", "kind: feature-management/feature\nkey: f\n", "dtctl apply fm feature -f f.yaml"},
		{"json tabs", "{\n\t\"kind\": \"feature-management/feature\"\n}", "dtctl apply fm feature -f f.yaml"},
		{"targeting keys", "kind: feature-management/feature-targeting\nfeatureKey: f\nreleaseStageKey: dev\n", "dtctl apply fm feature-targeting f --stage dev -f f.yaml"},
		{"targeting no keys", "kind: feature-management/feature-targeting\n", "dtctl apply fm feature-targeting <featureKey> --stage <releaseStageKey> -f f.yaml"},
		{"second document", "tasks: {}\n---\nkind: feature-management/feature\n", "dtctl apply fm feature -f f.yaml"},
		{"list element", "- tasks: {}\n- kind: feature-management/project\n", "Feature Management project files can't be applied yet"},
		{"no kind", "type: RELEASE\nname: x\n", ""},
		{"other kind", "kind: Deployment\n", ""},
		{"unparseable", "{not json", ""},
	} {
		err := DetectFeatureManagementFile([]byte(tc.data), "f.yaml")
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s: unexpected %v", tc.name, err)
			}
			continue
		}
		var fmErr *FeatureManagementFileError
		if !errors.As(err, &fmErr) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want it to contain %q", tc.name, err, tc.want)
		}
	}
}

// Apply refuses the file before --type or detection can route it.
func TestApplyRefusesFeatureManagementFile(t *testing.T) {
	c, err := client.NewForTesting("http://127.0.0.1:1", "test-token")
	if err != nil {
		t.Fatal(err)
	}
	a := NewApplier(c)
	_, err = a.Apply([]byte("kind: feature-management/feature\ntype: RELEASE\nname: x\n"), ApplyOptions{Type: "RELEASE"})
	var fmErr *FeatureManagementFileError
	if !errors.As(err, &fmErr) {
		t.Fatalf("got %v", err)
	}
}
