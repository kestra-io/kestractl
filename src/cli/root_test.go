package cli

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestUsagePrintedOnlyForUsageErrors(t *testing.T) {
	t.Setenv("KESTRACTL_TELEMETRY_DISABLED", "true")
	originalClient, originalOutput := newClientFunc, globalFlags.Output
	newClientFunc = func() (*Client, error) { return nil, errors.New("API error: Resource not found") }
	t.Cleanup(func() { newClientFunc, globalFlags.Output = originalClient, originalOutput })
	config := writeAuthConfig(t, "")

	tests := []struct {
		name             string
		args             []string
		shouldPrintUsage bool
	}{
		{name: "runtime failure", args: []string{"roles", "create", "--name", "x", "--permission", "FLOW:READ"}, shouldPrintUsage: false},
		{name: "runtime failure after a check in RunE", args: []string{"flows", "validate-by-query", "--all"}, shouldPrintUsage: false},
		{name: "bad flag value", args: []string{"flows", "validate-by-query", "--all", "--batch-size", "0"}, shouldPrintUsage: false},
		{name: "bad flag value in a helper", args: []string{"tenants", "create", "t1", "--concurrency-limit", "1", "--concurrency-behavior", "BOGUS"}, shouldPrintUsage: false},
		{name: "missing required flag", args: []string{"dashboards", "create"}, shouldPrintUsage: true},
		{name: "missing one of a flag group", args: []string{"executions", "delete-by-query"}, shouldPrintUsage: true},
		{name: "roles create without a permission", args: []string{"roles", "create", "--name", "x"}, shouldPrintUsage: true},
		{name: "conflicting flags", args: []string{"roles", "create", "--name", "x", "--permission", "FLOW:READ", "--permissions-file", "p.yaml"}, shouldPrintUsage: true},
		{name: "invalid output format", args: []string{"flows", "list", "-o", "yaml"}, shouldPrintUsage: true},
		{name: "wrong number of arguments", args: []string{"flows", "validate"}, shouldPrintUsage: true},
		{name: "wrong number of arguments with a custom check", args: []string{"nsfiles", "upload", "a"}, shouldPrintUsage: true},
		{name: "unknown flag", args: []string{"flows", "list", "--nope"}, shouldPrintUsage: true},
		{name: "secrets set without a value", args: []string{"secrets", "set", "ns", "key"}, shouldPrintUsage: true},
		{name: "config add without credentials", args: []string{"config", "add", "n", "http://localhost:8080", "main"}, shouldPrintUsage: true},
		{name: "config generate without a file", args: []string{"config", "generate"}, shouldPrintUsage: true},
		{name: "validate-by-query without a selection", args: []string{"flows", "validate-by-query"}, shouldPrintUsage: true},
		{name: "validate-by-query --all with a selection", args: []string{"flows", "validate-by-query", "--all", "--namespace", "x"}, shouldPrintUsage: true},
		{name: "create-backfill with an empty flag", args: []string{"triggers", "create-backfill", "--namespace", "", "--flow-id", "f", "--trigger-id", "t"}, shouldPrintUsage: true},
		{name: "plugins download with --plugins and --from-config", args: []string{"plugins", "download", "1.0.0", "--plugins", "a:b:1", "--from-config", "c.yml"}, shouldPrintUsage: true},
		{name: "plugins download credentials for several repositories", args: []string{"plugins", "download", "1.0.0", "--plugins", "a:b:1", "--maven-repository", "https://a.example", "--maven-repository", "https://b.example", "--maven-username", "u"}, shouldPrintUsage: true},
		{name: "plugins download --compatible-for against the version argument", args: []string{"plugins", "download", "1.0.0", "--plugins", "io.kestra:x", "--compatible-for", "2.0.0"}, shouldPrintUsage: true},
		{name: "mcp-servers update without a change", args: []string{"mcp-servers", "update", "ops"}, shouldPrintUsage: true},
		{name: "service-accounts update without a change", args: []string{"service-accounts", "update", "sa"}, shouldPrintUsage: true},
		{name: "tenants create behavior without limit", args: []string{"tenants", "create", "t1", "--concurrency-behavior", "QUEUE"}, shouldPrintUsage: true},
		{name: "tenants update behavior without limit", args: []string{"tenants", "update", "t1", "--concurrency-behavior", "QUEUE"}, shouldPrintUsage: true},
		{name: "namespaces create behavior without limit", args: []string{"namespaces", "create", "ns", "--concurrency-behavior", "QUEUE"}, shouldPrintUsage: true},
		{name: "namespaces update behavior without limit", args: []string{"namespaces", "update", "ns", "--concurrency-behavior", "QUEUE"}, shouldPrintUsage: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			root := NewRootCommand()
			var out bytes.Buffer
			root.SetOut(&out)
			root.SetErr(&out)
			root.SetArgs(append(tt.args, "--config", config))

			if err := root.Execute(); err == nil {
				t.Fatal("expected an error")
			}
			want := 0
			if tt.shouldPrintUsage {
				want = 1
			}
			if got := strings.Count(out.String(), "Usage:"); got != want {
				t.Fatalf("usage printed %d times, want %d, output:\n%s", got, want, out.String())
			}
		})
	}
}

func TestHeaderFromEnvironment(t *testing.T) {
	tests := []struct {
		env  string
		want map[string]string
	}{
		{env: "X-Api-Key:abc", want: map[string]string{"X-Api-Key": "abc"}},
		{env: "X-Api-Key: abc", want: map[string]string{"X-Api-Key": "abc"}},
		{env: "X-Api-Key:Bearer abc", want: map[string]string{"X-Api-Key": "Bearer abc"}},
		{env: "X-Api-Key: https://example.com", want: map[string]string{"X-Api-Key": "https://example.com"}},
		{env: "X-Api-Key:1 X-Other:2", want: map[string]string{"X-Api-Key": "1", "X-Other": "2"}},
	}

	config := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(config, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tt := range tests {
		t.Run(tt.env, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			origFlags := globalFlags
			t.Cleanup(func() { globalFlags = origFlags })

			var got http.Header
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Clone()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"results":[],"total":0}`))
			}))
			defer server.Close()

			t.Setenv("KESTRACTL_TELEMETRY_DISABLED", "true")
			t.Setenv("KESTRACTL_VERSION_CHECK_DISABLED", "true")
			t.Setenv("KESTRACTL_HEADER", tt.env)

			if _, err := executeCommand(NewRootCommand(), "kv", "list",
				"--config", config, "--host", server.URL, "--tenant", "main", "--token", "t"); err != nil {
				t.Fatalf("kv list: %v", err)
			}
			for name, want := range tt.want {
				if got.Get(name) != want {
					t.Errorf("header %s = %q, want %q", name, got.Get(name), want)
				}
			}
		})
	}
}
