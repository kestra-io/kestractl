package cli

import (
	"bytes"
	"errors"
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
		{name: "missing required flag", args: []string{"dashboards", "create"}, shouldPrintUsage: true},
		{name: "missing one of a flag group", args: []string{"executions", "delete-by-query"}, shouldPrintUsage: true},
		{name: "conflicting flags", args: []string{"roles", "create", "--name", "x", "--permission", "FLOW:READ", "--permissions-file", "p.yaml"}, shouldPrintUsage: true},
		{name: "invalid output format", args: []string{"flows", "list", "-o", "yaml"}, shouldPrintUsage: true},
		{name: "usage mistake found in RunE", args: []string{"secrets", "set", "ns", "key"}, shouldPrintUsage: true},
		{name: "flag that needs another flag", args: []string{"tenants", "create", "t1", "--concurrency-behavior", "QUEUE"}, shouldPrintUsage: true},
		{name: "wrong number of arguments", args: []string{"flows", "validate"}, shouldPrintUsage: true},
		{name: "unknown flag", args: []string{"flows", "list", "--nope"}, shouldPrintUsage: true},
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
			if got := strings.Contains(out.String(), "Usage:"); got != tt.shouldPrintUsage {
				t.Fatalf("usage printed = %v, want %v, output:\n%s", got, tt.shouldPrintUsage, out.String())
			}
		})
	}
}
