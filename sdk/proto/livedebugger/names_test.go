package livedebugger

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// TestRegisteredNamesAreDtctlOwn fails if a regeneration brings back the
// protocol's com.rookout names, which collide in the protobuf registry with
// other copies of the protocol.
func TestRegisteredNamesAreDtctlOwn(t *testing.T) {
	files := []protoreflect.FileDescriptor{
		File_dtctl_sdk_livedebugger_agent_info_proto,
		File_dtctl_sdk_livedebugger_any_proto,
		File_dtctl_sdk_livedebugger_controller_info_proto,
		File_dtctl_sdk_livedebugger_envelope_proto,
		File_dtctl_sdk_livedebugger_messages_proto,
		File_dtctl_sdk_livedebugger_timestamp_proto,
		File_dtctl_sdk_livedebugger_variant_proto,
		File_dtctl_sdk_livedebugger_variant2_proto,
	}
	for _, fd := range files {
		if !strings.HasPrefix(fd.Path(), "dtctl/sdk/livedebugger/") {
			t.Errorf("file %s: path must start with dtctl/sdk/livedebugger/", fd.Path())
		}
		if fd.Package() != "dtctl.sdk.livedebugger" {
			t.Errorf("file %s: package %s, want dtctl.sdk.livedebugger", fd.Path(), fd.Package())
		}
		for i := 0; i < fd.Imports().Len(); i++ {
			if imp := fd.Imports().Get(i); !strings.HasPrefix(imp.Path(), "dtctl/sdk/livedebugger/") {
				t.Errorf("file %s imports %s", fd.Path(), imp.Path())
			}
		}
	}
}
