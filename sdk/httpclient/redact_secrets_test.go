package httpclient

import (
	"strings"
	"testing"
)

// Verbose output must not print the secrets a request or response body
// carries: a CI job run with -vv would publish them (threat model I1).
func TestRedactSecrets_BodyFields(t *testing.T) {
	cases := []struct {
		name, in string
		gone     []string
		kept     []string
	}{
		{
			name: "azure client secret",
			in:   `{"value":{"type":"clientSecret","clientSecret":{"applicationId":"app-1","clientSecret":"s3cr3t-value"}}}`,
			gone: []string{"s3cr3t-value"},
			kept: []string{`"applicationId":"app-1"`, `"type":"clientSecret"`},
		},
		{
			name: "aws secret key and password",
			in:   `{"secretAccessKey": "AKSECRET", "password":"hunter2", "user":"u"}`,
			gone: []string{"AKSECRET", "hunter2"},
			kept: []string{`"user":"u"`},
		},
		{
			name: "oauth response",
			in:   `{"access_token":"eyJ.a.b","refresh_token":"rt-1","token_type":"Bearer","expires_in":300}`,
			gone: []string{"eyJ.a.b", "rt-1"},
			kept: []string{`"token_type":"Bearer"`},
		},
		{
			name: "oauth form body",
			in:   `grant_type=refresh_token&refresh_token=rt-2&client_id=dt0s02.X&client_secret=cs-3`,
			gone: []string{"rt-2", "cs-3"},
			kept: []string{"grant_type=refresh_token", "client_id=dt0s02.X"},
		},
		{
			name: "names that only start with token stay",
			in:   `{"tokenName":"ci","tokenRef":"ref-1","token":"dt0c01.ABC"}`,
			gone: []string{"dt0c01.ABC"},
			kept: []string{`"tokenName":"ci"`, `"tokenRef":"ref-1"`},
		},
		{
			name: "escaped quotes inside a secret",
			in:   `{"clientSecret":"a\"b\\c"}`,
			gone: []string{`a\"b`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactSecrets(tc.in)
			for _, g := range tc.gone {
				if strings.Contains(got, g) {
					t.Errorf("secret %q survived: %s", g, got)
				}
			}
			for _, k := range tc.kept {
				if !strings.Contains(got, k) {
					t.Errorf("non-secret %q was lost: %s", k, got)
				}
			}
			if !strings.Contains(got, "[REDACTED]") {
				t.Errorf("nothing redacted: %s", got)
			}
		})
	}
}
