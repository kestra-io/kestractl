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
	original := newClientFunc
	newClientFunc = func() (*Client, error) { return nil, errors.New("API error: Resource not found") }
	t.Cleanup(func() { newClientFunc = original })
	config := writeAuthConfig(t, "")

	tests := []struct {
		name        string
		args        []string
		isUsageWant bool
	}{
		{name: "runtime failure", args: []string{"roles", "create", "--name", "x"}, isUsageWant: false},
		{name: "missing required flag", args: []string{"roles", "create"}, isUsageWant: true},
		{name: "wrong number of arguments", args: []string{"flows", "validate"}, isUsageWant: true},
		{name: "unknown flag", args: []string{"flows", "list", "--nope"}, isUsageWant: true},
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
			if got := strings.Contains(out.String(), "Usage:"); got != tt.isUsageWant {
				t.Fatalf("usage printed = %v, want %v, output:\n%s", got, tt.isUsageWant, out.String())
			}
		})
	}
}
