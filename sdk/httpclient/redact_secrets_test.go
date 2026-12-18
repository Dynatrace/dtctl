package httpclient

import (
	"strings"
	"testing"
)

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
		{
			name: "dynatrace token under an unrecognized name",
			in:   `{"headers":[{"name":"X-Key","value":"dt0c01.ABCDEFGHIJKLMNOPQRSTUVWX.` + strings.Repeat("A1", 32) + `"}]}`,
			gone: []string{strings.Repeat("A1", 32)},
			kept: []string{"dt0c01.ABCDEFGHIJKLMNOPQRSTUVWX.[REDACTED]"},
		},
		{
			name: "auth scheme values and header-named fields",
			in:   `{"input":{"headers":{"Authorization":"Bearer eyJ.x.y","Cookie":"sid=1"}},"note":"Api-Token tok-9"}`,
			gone: []string{"eyJ.x.y", "sid=1", "tok-9"},
		},
		{
			name: "credential names ending in token",
			in:   `{"sessionToken":"st-1","personalAccessToken":"pat-1","requestToken":"rq-1","nextPageToken":"np-1"}`,
			gone: []string{"st-1", "pat-1"},
			kept: []string{`"requestToken":"rq-1"`, `"nextPageToken":"np-1"`},
		},
		{
			name: "token query parameter",
			in:   `/api/v2/metrics?Api-Token=qp-secret&from=now-1h&request-token=rq-2`,
			gone: []string{"qp-secret"},
			kept: []string{"from=now-1h", "request-token=rq-2"},
		},
		{
			name: "form pattern keeps a JSON escape",
			in:   `{"q":"password=abc\" or 1"}`,
			gone: []string{"abc"},
			kept: []string{`password=[REDACTED]\" or 1"`},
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

func TestRedactSecrets_Arrays(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"single", `{"passwords":["x"]}`, `{"passwords":["[REDACTED]"]}`},
		{"multiple", `{"clientSecrets":["s1","s2"],"n":1}`, `{"clientSecrets":["[REDACTED]","[REDACTED]"],"n":1}`},
		{"plural token name", `{"tokens":["t1"],"nextPageTokens":["p1"]}`, `{"tokens":["[REDACTED]"],"nextPageTokens":["p1"]}`},
		{"empty", `{"secrets":[],"x":["a"]}`, `{"secrets":[],"x":["a"]}`},
		{"empty string element", `{"secrets":["","s"]}`, `{"secrets":["","[REDACTED]"]}`},
		{"non-secret array", `{"names":["a","b"],"tags":[{"k":"v"}]}`, `{"names":["a","b"],"tags":[{"k":"v"}]}`},
		{
			"object elements keep their own members",
			`{"secrets":[{"name":"db","value":"v1","password":"p1"},"s2"]}`,
			`{"secrets":[{"name":"db","value":"v1","password":"[REDACTED]"},"[REDACTED]"]}`,
		},
		{"nested arrays", `{"apiKeys":[["k1"],["k2"]]}`, `{"apiKeys":[["[REDACTED]"],["[REDACTED]"]]}`},
		{"secret array inside non-secret array", `[{"tokens":["t1"]},"plain"]`, `[{"tokens":["[REDACTED]"]},"plain"]`},
		{
			"whitespace and newlines",
			"{\n  \"passwords\" :\n  [\n    \"p1\",\n    \"p2\"\n  ],\n  \"user\": \"u\"\n}",
			"{\n  \"passwords\" :\n  [\n    \"[REDACTED]\",\n    \"[REDACTED]\"\n  ],\n  \"user\": \"u\"\n}",
		},
		{"escaped quotes", `{"secrets":["a\"],\"b","c\\"],"k":"v"}`, `{"secrets":["[REDACTED]","[REDACTED]"],"k":"v"}`},
		{"escaped quote in a key", `{"a\"b":["x"],"secrets":["y"]}`, `{"a\"b":["x"],"secrets":["[REDACTED]"]}`},
		{"truncated", `{"secrets":["s1","s2`, `{"secrets":["[REDACTED]","s2`},
		{"bracket inside a string", `{"note":"[","secrets":["s1"]}`, `{"note":"[","secrets":["[REDACTED]"]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.in); got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}
