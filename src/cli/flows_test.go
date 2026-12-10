package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	kestra "github.com/kestra-io/client-sdk/go-sdk/v2/kestra_api_client"
	"github.com/spf13/cobra"
)

func TestParseFlowYAML(t *testing.T) {
	tests := []struct {
		name        string
		yaml        string
		wantNS      string
		wantID      string
		wantErr     bool
		errContains string
	}{
		{
			name:   "valid flow",
			yaml:   "id: my-flow\nnamespace: test.namespace\n",
			wantNS: "test.namespace",
			wantID: "my-flow",
		},
		{
			name:   "valid flow with extra fields",
			yaml:   "id: my-flow\nnamespace: test.namespace\ndescription: A test flow\n",
			wantNS: "test.namespace",
			wantID: "my-flow",
		},
		{
			name:        "missing namespace",
			yaml:        "id: my-flow\n",
			wantErr:     true,
			errContains: "namespace",
		},
		{
			name:        "missing id",
			yaml:        "namespace: test.namespace\n",
			wantErr:     true,
			errContains: "id",
		},
		{
			name:        "empty namespace",
			yaml:        "id: my-flow\nnamespace: \n",
			wantErr:     true,
			errContains: "namespace",
		},
		{
			name:        "empty id",
			yaml:        "id: \nnamespace: test.namespace\n",
			wantErr:     true,
			errContains: "id",
		},
		{
			name:        "invalid yaml",
			yaml:        "not: valid: yaml: [",
			wantErr:     true,
			errContains: "invalid YAML",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ns, id, err := parseFlowYAML(tt.yaml)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !strings.Contains(err.Error(), tt.errContains) {
					t.Fatalf("expected error containing '%s', got: %v", tt.errContains, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if ns != tt.wantNS {
				t.Fatalf("expected namespace '%s', got '%s'", tt.wantNS, ns)
			}
			if id != tt.wantID {
				t.Fatalf("expected id '%s', got '%s'", tt.wantID, id)
			}
		})
	}
}

func TestFlowsListCommand_NoArgs(t *testing.T) {
	// Test that the command allows 0 arguments
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsListCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsGetCommand_NoArgs(t *testing.T) {
	// Test that the command requires exactly 2 arguments
	cmd := newFlowsGetCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
	if !strings.Contains(err.Error(), "accepts 2 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func TestFlowsDeployCommand_NoArgs(t *testing.T) {
	// Test that the command requires exactly 1 argument
	cmd := newFlowsDeployCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
	if !strings.Contains(err.Error(), "accepts 1 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func TestFlowsValidateCommand_NoArgs(t *testing.T) {
	// Test that the command requires exactly 1 argument
	cmd := newFlowsValidateCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
	if !strings.Contains(err.Error(), "accepts 1 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func TestFlowsValidateCommand_FileNotFound(t *testing.T) {
	// Override client factory to avoid config errors
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return &Client{Tenant: "main"}, nil
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsValidateCommand()
	_, err := executeCommand(cmd, "/nonexistent/path/flow.yaml")
	if err == nil {
		t.Fatal("expected error for nonexistent file")
	}
	if !strings.Contains(err.Error(), "failed to access path") {
		t.Fatalf("expected path access error, got: %v", err)
	}
}

func TestFlowsDeployCommand_FileNotFound(t *testing.T) {
	// Override client factory to avoid config errors
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return &Client{Tenant: "main"}, nil
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsDeployCommand()
	_, err := executeCommand(cmd, "/nonexistent/path/flow.yaml")
	if err == nil {
		t.Fatal("expected error for nonexistent file")
	}
	if !strings.Contains(err.Error(), "failed to access path") {
		t.Fatalf("expected path access error, got: %v", err)
	}
}

func TestFlowsDependenciesCommand_NoArgs(t *testing.T) {
	cmd := newFlowsDependenciesCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
	if !strings.Contains(err.Error(), "accepts 2 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func TestFlowsDependenciesCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsDependenciesCommand()
	_, err := executeCommand(cmd, "my.ns", "my-flow")
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsImportCommand_NoArgs(t *testing.T) {
	cmd := newFlowsImportCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
	if !strings.Contains(err.Error(), "accepts 1 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func TestFlowsImportCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsImportCommand()
	_, err := executeCommand(cmd, "flows.zip")
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsImportCommand_MissingFile(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return &Client{Tenant: "main"}, nil
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsImportCommand()
	_, err := executeCommand(cmd, "/nonexistent/path/flows.zip")
	if err == nil {
		t.Fatal("expected error for missing file")
	}
	if !strings.Contains(err.Error(), "failed to open") {
		t.Fatalf("expected open error, got: %v", err)
	}
}

func TestFlowsExportCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsExportCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestBuildFlowExportFilters(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		if got := buildFlowExportFilters("", ""); len(got) != 0 {
			t.Fatalf("expected no filters, got %d", len(got))
		}
	})

	t.Run("namespace and query", func(t *testing.T) {
		filters := buildFlowExportFilters("my.ns", "boom")
		if len(filters) != 2 {
			t.Fatalf("expected 2 filters, got %d", len(filters))
		}
		got := map[kestra.QueryFilterField]any{}
		for _, f := range filters {
			if f.GetOperation() != kestra.QUERYFILTEROP_EQUALS {
				t.Errorf("expected EQUALS op, got %v", f.GetOperation())
			}
			got[f.GetField()] = f.Value
		}
		if got[kestra.QUERYFILTERFIELD_NAMESPACE] != "my.ns" {
			t.Errorf("namespace: got %v", got[kestra.QUERYFILTERFIELD_NAMESPACE])
		}
		if got[kestra.QUERYFILTERFIELD_QUERY] != "boom" {
			t.Errorf("query: got %v", got[kestra.QUERYFILTERFIELD_QUERY])
		}
	})
}

func TestFlowsEnableCommand_NotEnoughArgs(t *testing.T) {
	cmd := newFlowsEnableCommand()
	_, err := executeCommand(cmd, "my.ns")
	if err == nil {
		t.Fatal("expected error when fewer than 2 args provided")
	}
	if !strings.Contains(err.Error(), "requires at least 2 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func TestFlowsEnableCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsEnableCommand()
	_, err := executeCommand(cmd, "my.ns", "my-flow")
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsDisableCommand_NotEnoughArgs(t *testing.T) {
	cmd := newFlowsDisableCommand()
	_, err := executeCommand(cmd, "my.ns")
	if err == nil {
		t.Fatal("expected error when fewer than 2 args provided")
	}
	if !strings.Contains(err.Error(), "requires at least 2 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func TestFlowsDisableCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsDisableCommand()
	_, err := executeCommand(cmd, "my.ns", "my-flow")
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsNamespacesCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsNamespacesCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsRevisionsCommand_NoArgs(t *testing.T) {
	cmd := newFlowsRevisionsCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
	if !strings.Contains(err.Error(), "accepts 2 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func TestFlowsRevisionsCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsRevisionsCommand()
	_, err := executeCommand(cmd, "my.ns", "my-flow")
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsDeleteCommand_NoArgs(t *testing.T) {
	cmd := newFlowsDeleteCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
	if !strings.Contains(err.Error(), "accepts 2 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func TestFlowsDeleteCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsDeleteCommand()
	_, err := executeCommand(cmd, "my.ns", "my-flow", "--yes")
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsDeleteBulkCommand_NoArgs(t *testing.T) {
	cmd := newFlowsDeleteBulkCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
}

func TestFlowsDeleteBulkCommand_InvalidFormat(t *testing.T) {
	cmd := newFlowsDeleteBulkCommand()
	_, err := executeCommand(cmd, "invalid-no-slash")
	if err == nil {
		t.Fatal("expected error for invalid flow id format")
	}
	if !strings.Contains(err.Error(), "namespace") {
		t.Fatalf("expected format error, got: %v", err)
	}
}

func TestFlowsDeleteBulkCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsDeleteBulkCommand()
	_, err := executeCommand(cmd, "my.ns/flow1", "my.ns/flow2")
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsDisableBulkCommand_NoArgs(t *testing.T) {
	cmd := newFlowsDisableBulkCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
}

func TestFlowsEnableBulkCommand_NoArgs(t *testing.T) {
	cmd := newFlowsEnableBulkCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
}

func TestParseFlowIds(t *testing.T) {
	ids, err := parseFlowIds([]string{"my.ns/my-flow", "other.ns/other-flow"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ids) != 2 {
		t.Fatalf("expected 2 ids, got %d", len(ids))
	}
	if ids[0].GetNamespace() != "my.ns" || ids[0].GetId() != "my-flow" {
		t.Fatalf("unexpected first id: %+v", ids[0])
	}

	_, err = parseFlowIds([]string{"invalid"})
	if err == nil {
		t.Fatal("expected error for invalid format")
	}
}

func TestFlowsSearchCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsSearchCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsDeleteCommand_CancelOnDecline(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return &Client{Tenant: "main"}, nil
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsDeleteCommand()
	cmd.SetIn(strings.NewReader("n\n"))
	out, err := executeCommand(cmd, "my.ns", "my-flow")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "Cancelled") {
		t.Fatalf("expected cancellation output, got: %s", out)
	}
}

func TestCollectFlowFiles(t *testing.T) {
	testDir := "testdata/deploy_folder_test"

	files, err := collectFlowFiles(testDir, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should find flow1.yaml, flow2.yaml, flow-invalid.yaml, and subdir/flow3.yaml
	// Should NOT find .hidden.yaml or invalid.txt
	expectedCount := 4
	if len(files) != expectedCount {
		t.Fatalf("expected %d files, got %d: %v", expectedCount, len(files), files)
	}

	// Check that hidden file is not included
	for _, f := range files {
		if strings.Contains(f, ".hidden") {
			t.Fatalf("hidden file should not be included: %s", f)
		}
		if strings.HasSuffix(f, ".txt") {
			t.Fatalf("txt file should not be included: %s", f)
		}
	}
}

func TestCollectFlowFiles_NonRecursive(t *testing.T) {
	testDir := "testdata/deploy_folder_test"

	files, err := collectFlowFiles(testDir, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Non-recursive should find only top-level flow1.yaml, flow2.yaml, flow-invalid.yaml
	// Should NOT find subdir/flow3.yaml, .hidden.yaml, or invalid.txt
	expectedCount := 3
	if len(files) != expectedCount {
		t.Fatalf("expected %d files, got %d: %v", expectedCount, len(files), files)
	}

	for _, f := range files {
		if strings.Contains(f, "subdir") {
			t.Fatalf("file in subdirectory should not be included when recursive=false: %s", f)
		}
	}
}

func TestCollectFlowFiles_NestedDirs(t *testing.T) {
	testDir := "testdata/deploy_folder_test"

	files, err := collectFlowFiles(testDir, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Check that nested file is found
	foundNested := false
	for _, f := range files {
		if strings.Contains(f, "subdir") && strings.Contains(f, "flow3.yaml") {
			foundNested = true
			break
		}
	}
	if !foundNested {
		t.Fatal("nested file subdir/flow3.yaml not found")
	}
}

func TestCollectFlowFiles_MixedExtensions(t *testing.T) {
	testDir := "testdata/deploy_folder_test"

	files, err := collectFlowFiles(testDir, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// All collected files should be .yaml or .yml
	for _, f := range files {
		ext := strings.ToLower(filepath.Ext(f))
		if ext != ".yaml" && ext != ".yml" {
			t.Fatalf("unexpected file extension: %s", f)
		}
	}
}

func TestCollectFlowFiles_HiddenFiles(t *testing.T) {
	testDir := "testdata/deploy_folder_test"

	files, err := collectFlowFiles(testDir, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// No hidden files should be included
	for _, f := range files {
		base := filepath.Base(f)
		if strings.HasPrefix(base, ".") {
			t.Fatalf("hidden file should not be included: %s", f)
		}
	}
}

func TestCollectFlowFiles_SortedOrder(t *testing.T) {
	testDir := "testdata/deploy_folder_test"

	files, err := collectFlowFiles(testDir, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Files should be sorted
	for i := 1; i < len(files); i++ {
		if files[i-1] > files[i] {
			t.Fatalf("files not sorted: %s > %s", files[i-1], files[i])
		}
	}
}

func TestCollectFlowFiles_NonexistentDir(t *testing.T) {
	_, err := collectFlowFiles("/nonexistent/directory", true)
	if err == nil {
		t.Fatal("expected error for nonexistent directory")
	}
}

func TestCollectFlowFiles_EmptyDir(t *testing.T) {
	// Create a temporary empty directory
	tmpDir, err := os.MkdirTemp("", "empty_test_dir")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	files, err := collectFlowFiles(tmpDir, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(files) != 0 {
		t.Fatalf("expected 0 files, got %d", len(files))
	}
}

func TestFlowsDeployCommand_DirectoryNotFound(t *testing.T) {
	// Override client factory to avoid config errors
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return &Client{Tenant: "main"}, nil
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsDeployCommand()
	_, err := executeCommand(cmd, "/nonexistent/directory/")
	if err == nil {
		t.Fatal("expected error for nonexistent directory")
	}
	if !strings.Contains(err.Error(), "failed to access path") {
		t.Fatalf("expected path access error, got: %v", err)
	}
}

func TestFlowsDeployCommand_Flags(t *testing.T) {
	cmd := newFlowsDeployCommand()

	// Check that all expected flags exist
	flags := []string{"override", "namespace", "namespace-prefix", "disable-triggers", "fail-fast", "recursive"}
	for _, flag := range flags {
		if cmd.Flags().Lookup(flag) == nil {
			t.Fatalf("expected flag --%s to exist", flag)
		}
	}
}

func TestFlowsDeployCommand_Help(t *testing.T) {
	cmd := newFlowsDeployCommand()
	output, err := executeCommand(cmd, "--help")
	if err != nil {
		t.Fatalf("Execute() returned error: %v", err)
	}

	// Check for key elements in help text
	expectedStrings := []string{
		"deploy <path>",
		"--override",
		"--namespace",
		"--namespace-prefix",
		"--disable-triggers",
		"--fail-fast",
		"--recursive",
		"directory",
		"recursive",
	}
	for _, s := range expectedStrings {
		if !strings.Contains(output, s) {
			t.Fatalf("expected help to contain '%s', got: %s", s, output)
		}
	}
}

func TestFlowsValidateCommand_Help(t *testing.T) {
	cmd := newFlowsValidateCommand()
	output, err := executeCommand(cmd, "--help")
	if err != nil {
		t.Fatalf("Execute() returned error: %v", err)
	}

	// Check for key elements in help text
	expectedStrings := []string{
		"validate <path>",
		"--recursive",
		"directory",
		"recursive",
		"json",
	}
	for _, s := range expectedStrings {
		if !strings.Contains(output, s) {
			t.Fatalf("expected help to contain '%s', got: %s", s, output)
		}
	}
}

func TestDeployResult_Structure(t *testing.T) {
	// Test that DeployResult has the expected fields
	result := DeployResult{
		FilePath:  "test/flow.yaml",
		FlowID:    "test-flow",
		Namespace: "test.namespace",
		Revision:  1,
		Success:   true,
		Error:     "",
	}

	if result.FilePath != "test/flow.yaml" {
		t.Fatalf("expected FilePath 'test/flow.yaml', got '%s'", result.FilePath)
	}
	if result.FlowID != "test-flow" {
		t.Fatalf("expected FlowID 'test-flow', got '%s'", result.FlowID)
	}
	if result.Namespace != "test.namespace" {
		t.Fatalf("expected Namespace 'test.namespace', got '%s'", result.Namespace)
	}
	if result.Revision != 1 {
		t.Fatalf("expected Revision 1, got %d", result.Revision)
	}
	if !result.Success {
		t.Fatal("expected Success to be true")
	}
}

func TestReplaceNamespaceInYAML(t *testing.T) {
	tests := []struct {
		name         string
		yaml         string
		newNamespace string
		wantErr      bool
	}{
		{
			name:         "replace namespace",
			yaml:         "id: my-flow\nnamespace: old.namespace\n",
			newNamespace: "new.namespace",
			wantErr:      false,
		},
		{
			name:         "replace with complex yaml",
			yaml:         "id: my-flow\nnamespace: old.namespace\ndescription: A test\ntasks:\n  - id: task1\n",
			newNamespace: "prod.namespace",
			wantErr:      false,
		},
		{
			name:         "invalid yaml",
			yaml:         "not: valid: yaml: [",
			newNamespace: "new.namespace",
			wantErr:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := replaceNamespaceInYAML(tt.yaml, tt.newNamespace)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			// Parse the result and verify namespace was replaced
			ns, _, err := parseFlowYAML(result)
			if err != nil {
				t.Fatalf("failed to parse result: %v", err)
			}
			if ns != tt.newNamespace {
				t.Fatalf("expected namespace '%s', got '%s'", tt.newNamespace, ns)
			}
		})
	}
}

// TestReplaceNamespaceInYAML_PreservesSource guards #160: the server persists
// what we send as the flow's source, so everything but the namespace value has
// to come back out byte-for-byte.
func TestReplaceNamespaceInYAML_PreservesSource(t *testing.T) {
	tests := []struct {
		name         string
		yaml         string
		newNamespace string
		want         string
	}{
		{
			name: "keeps key order, comments, blank lines and indentation",
			yaml: "# Deployed by CI\n" +
				"id: my-flow\n" +
				"namespace: old.ns  # overridden at deploy time\n" +
				"\n" +
				"description: |\n" +
				"  A multi-line\n" +
				"  description\n" +
				"\n" +
				"tasks:\n" +
				"  # greet the user\n" +
				"  - id: hello\n" +
				"    type: io.kestra.plugin.core.log.Log\n" +
				"    message: \"hi\"\n",
			newNamespace: "new.ns",
			want: "# Deployed by CI\n" +
				"id: my-flow\n" +
				"namespace: new.ns  # overridden at deploy time\n" +
				"\n" +
				"description: |\n" +
				"  A multi-line\n" +
				"  description\n" +
				"\n" +
				"tasks:\n" +
				"  # greet the user\n" +
				"  - id: hello\n" +
				"    type: io.kestra.plugin.core.log.Log\n" +
				"    message: \"hi\"\n",
		},
		{
			name:         "leaves a nested Subflow namespace alone",
			yaml:         "id: my-flow\nnamespace: old.ns\ntasks:\n  - id: sub\n    type: io.kestra.plugin.core.flow.Subflow\n    namespace: other.ns\n    flowId: child\n",
			newNamespace: "new.ns",
			want:         "id: my-flow\nnamespace: new.ns\ntasks:\n  - id: sub\n    type: io.kestra.plugin.core.flow.Subflow\n    namespace: other.ns\n    flowId: child\n",
		},
		{
			name:         "replaces a double-quoted value",
			yaml:         "id: my-flow\nnamespace: \"old.ns\"  # quoted\n",
			newNamespace: "new.ns",
			want:         "id: my-flow\nnamespace: new.ns  # quoted\n",
		},
		{
			name:         "replaces a single-quoted value",
			yaml:         "id: my-flow\nnamespace: 'old.ns'\n",
			newNamespace: "new.ns",
			want:         "id: my-flow\nnamespace: new.ns\n",
		},
		{
			name:         "replaces a namespace given as the first key",
			yaml:         "namespace: old.ns\nid: my-flow\n",
			newNamespace: "new.ns",
			want:         "namespace: new.ns\nid: my-flow\n",
		},
		{
			name:         "replaces a value on its own line",
			yaml:         "id: my-flow\nnamespace:\n  old.ns\n",
			newNamespace: "new.ns",
			want:         "id: my-flow\nnamespace:\n  new.ns\n",
		},
		{
			name:         "quotes a value that needs it",
			yaml:         "id: my-flow\nnamespace: old.ns\n",
			newNamespace: "yes",
			want:         "id: my-flow\nnamespace: \"yes\"\n",
		},
		{
			name:         "keeps CRLF line endings",
			yaml:         "id: my-flow\r\nnamespace: old.ns\r\ntasks: []\r\n",
			newNamespace: "new.ns",
			want:         "id: my-flow\r\nnamespace: new.ns\r\ntasks: []\r\n",
		},
		{
			name:         "adds the key when the document lacks one",
			yaml:         "id: my-flow\n",
			newNamespace: "new.ns",
			want:         "id: my-flow\nnamespace: new.ns\n",
		},
		{
			// Guards the FlowStyle bit test: a tag is a style flag too, but a
			// tagged mapping is still block style and can take a new line.
			name:         "adds the key to a tagged block mapping",
			yaml:         "!!map\nid: my-flow\n",
			newNamespace: "new.ns",
			want:         "!!map\nid: my-flow\nnamespace: new.ns\n",
		},
		{
			name:         "adds the key to a document with no trailing newline",
			yaml:         "id: my-flow",
			newNamespace: "new.ns",
			want:         "id: my-flow\nnamespace: new.ns\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := replaceNamespaceInYAML(tt.yaml, tt.newNamespace)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("source not preserved:\n--- got ---\n%s\n--- want ---\n%s", got, tt.want)
			}
			ns, _, err := parseFlowYAML(got)
			if err != nil {
				t.Fatalf("result does not parse: %v", err)
			}
			if ns != tt.newNamespace {
				t.Fatalf("expected namespace %q, got %q", tt.newNamespace, ns)
			}
		})
	}
}

func TestReplaceNamespaceInYAML_Rejects(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{name: "not a mapping", yaml: "- id: my-flow\n"},
		{name: "non-scalar namespace", yaml: "id: my-flow\nnamespace:\n  - old.ns\n"},
		{name: "flow-style mapping without a namespace", yaml: "{id: my-flow}\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := replaceNamespaceInYAML(tt.yaml, "new.ns"); err == nil {
				t.Fatal("expected error, got nil")
			}
		})
	}
}

func TestDisableTriggersInYAML(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "no triggers key: unchanged",
			yaml: "id: my-flow\nnamespace: my.ns\ntasks:\n  - id: t1\n    type: io.kestra.plugin.core.log.Log\n",
			want: "id: my-flow\nnamespace: my.ns\ntasks:\n  - id: t1\n    type: io.kestra.plugin.core.log.Log\n",
		},
		{
			name: "empty triggers list: unchanged",
			yaml: "id: my-flow\nnamespace: my.ns\ntriggers: []\n",
			want: "id: my-flow\nnamespace: my.ns\ntriggers: []\n",
		},
		{
			name: "inserts disabled: true on a trigger without one",
			yaml: "id: my-flow\nnamespace: my.ns\ntriggers:\n  - id: sched\n    type: io.kestra.plugin.core.trigger.Schedule\n    cron: \"*/5 * * * *\"\n",
			want: "id: my-flow\nnamespace: my.ns\ntriggers:\n  - disabled: true\n    id: sched\n    type: io.kestra.plugin.core.trigger.Schedule\n    cron: \"*/5 * * * *\"\n",
		},
		{
			name: "flips an explicit disabled: false to true",
			yaml: "id: my-flow\nnamespace: my.ns\ntriggers:\n  - id: sched\n    type: io.kestra.plugin.core.trigger.Schedule\n    disabled: false\n    cron: \"*/5 * * * *\"\n",
			want: "id: my-flow\nnamespace: my.ns\ntriggers:\n  - id: sched\n    type: io.kestra.plugin.core.trigger.Schedule\n    disabled: true\n    cron: \"*/5 * * * *\"\n",
		},
		{
			name: "leaves an already-disabled trigger alone",
			yaml: "id: my-flow\nnamespace: my.ns\ntriggers:\n  - id: sched\n    disabled: true\n    type: io.kestra.plugin.core.trigger.Schedule\n",
			want: "id: my-flow\nnamespace: my.ns\ntriggers:\n  - id: sched\n    disabled: true\n    type: io.kestra.plugin.core.trigger.Schedule\n",
		},
		{
			name: "handles multiple triggers without shifting earlier ones",
			yaml: "id: my-flow\nnamespace: my.ns\ntriggers:\n  - id: first\n    type: io.kestra.plugin.core.trigger.Schedule\n    cron: \"* * * * *\"\n  - id: second\n    type: io.kestra.plugin.core.trigger.Schedule\n    cron: \"* * * * *\"\n",
			want: "id: my-flow\nnamespace: my.ns\ntriggers:\n  - disabled: true\n    id: first\n    type: io.kestra.plugin.core.trigger.Schedule\n    cron: \"* * * * *\"\n  - disabled: true\n    id: second\n    type: io.kestra.plugin.core.trigger.Schedule\n    cron: \"* * * * *\"\n",
		},
		{
			name: "first key holds a nested list",
			yaml: "id: f\nnamespace: n\ntriggers:\n  - conditions:\n      - type: x\n    id: t\n",
			want: "id: f\nnamespace: n\ntriggers:\n  - disabled: true\n    conditions:\n      - type: x\n    id: t\n",
		},
		{
			name: "first value is a folded block",
			yaml: "id: f\nnamespace: n\ntriggers:\n  - description: >\n      long text\n    id: t\n",
			want: "id: f\nnamespace: n\ntriggers:\n  - disabled: true\n    description: >\n      long text\n    id: t\n",
		},
		{
			name: "existing disabled with no value",
			yaml: "id: f\nnamespace: n\ntriggers:\n  - id: t\n    disabled: # set later\n    type: x\n",
			want: "id: f\nnamespace: n\ntriggers:\n  - id: t\n    disabled: true # set later\n    type: x\n",
		},
		{
			name: "CRLF line endings are kept",
			yaml: "id: f\r\nnamespace: n\r\ntriggers:\r\n  - id: t\r\n    type: x\r\n",
			want: "id: f\r\nnamespace: n\r\ntriggers:\r\n  - disabled: true\r\n    id: t\r\n    type: x\r\n",
		},
		{
			name: "null triggers: unchanged",
			yaml: "id: f\nnamespace: n\ntriggers:\n",
			want: "id: f\nnamespace: n\ntriggers:\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := disableTriggersInYAML(tt.yaml)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("source not as expected:\n--- got ---\n%s\n--- want ---\n%s", got, tt.want)
			}
		})
	}
}

func TestDisableTriggersInYAML_Rejects(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{name: "trigger not a mapping", yaml: "id: my-flow\nnamespace: my.ns\ntriggers:\n  - schedule\n"},
		{name: "flow-style trigger mapping", yaml: "id: my-flow\nnamespace: my.ns\ntriggers:\n  - {id: sched, type: io.kestra.plugin.core.trigger.Schedule}\n"},
		{name: "triggers is an alias", yaml: "x: &t\n  - id: t\n    type: x\nid: f\nnamespace: n\ntriggers: *t\n"},
		{name: "triggers is a scalar", yaml: "id: f\nnamespace: n\ntriggers: nope\n"},
		{name: "disabled is a list", yaml: "id: f\nnamespace: n\ntriggers:\n  - id: t\n    disabled: [false]\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := disableTriggersInYAML(tt.yaml); err == nil {
				t.Fatal("expected error, got nil")
			}
		})
	}
}

func TestFlowsDeployCommand_NamespaceAndPrefixMutuallyExclusive(t *testing.T) {
	cmd := newFlowsDeployCommand()
	_, err := executeCommand(cmd, "somefile.yaml", "--namespace", "a.b", "--namespace-prefix", "c.d")
	if err == nil {
		t.Fatal("expected error when both --namespace and --namespace-prefix are set")
	}
	if !strings.Contains(err.Error(), "none of the others can be") {
		t.Fatalf("expected mutually-exclusive error, got: %v", err)
	}
}

func TestFlowsDeployCommand_RejectsInvalidPrefix(t *testing.T) {
	for _, prefix := range []string{"", ".", " . ", "a..b", "a b"} {
		t.Run(prefix, func(t *testing.T) {
			_, err := executeCommand(newFlowsDeployCommand(), "somefile.yaml", "--namespace-prefix", prefix)
			if err == nil || !strings.Contains(err.Error(), "--namespace-prefix") {
				t.Fatalf("expected --namespace-prefix error, got: %v", err)
			}
		})
	}
}

func executeCommand(cmd *cobra.Command, args ...string) (string, error) {
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(args)

	stdout, err := captureStdout(func() error {
		return cmd.Execute()
	})
	return buf.String() + stdout, err
}

func TestFlowsBulkUpdateCommand_MissingFile(t *testing.T) {
	cmd := newFlowsBulkUpdateCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when --file not provided")
	}
	if !strings.Contains(err.Error(), `"file" not set`) {
		t.Fatalf("expected --file error, got: %v", err)
	}
}

func TestFlowsBulkUpdateCommand_DeleteIsOptIn(t *testing.T) {
	deleteFlag := newFlowsBulkUpdateCommand().Flags().Lookup("delete")
	if deleteFlag == nil {
		t.Fatal("expected --delete flag to exist")
	}
	if deleteFlag.DefValue != "false" {
		t.Errorf("expected --delete to default to false, got %q", deleteFlag.DefValue)
	}
}

func TestFlowsBulkUpdateCommand_ClientError(t *testing.T) {
	f, err := os.CreateTemp("", "flows-*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(f.Name())
	f.WriteString("id: test\nnamespace: my.ns\n")
	f.Close()

	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsBulkUpdateCommand()
	_, err = executeCommand(cmd, "--file", f.Name())
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsGenerateGraphFromSourceCommand_MissingFile(t *testing.T) {
	cmd := newFlowsGenerateGraphFromSourceCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no --file provided")
	}
	if !strings.Contains(err.Error(), `"file" not set`) {
		t.Fatalf("expected --file error, got: %v", err)
	}
}

func TestFlowsTaskCommand_NoArgs(t *testing.T) {
	cmd := newFlowsTaskCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
	if !strings.Contains(err.Error(), "accepts 3 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func TestFlowsGraphCommand_NoArgs(t *testing.T) {
	cmd := newFlowsGenerateGraphCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
	if !strings.Contains(err.Error(), "accepts 2 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func TestRunFlowsGenerateGraph(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/flows/my.namespace/my-flow/graph") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"nodes":[{"uid":"n1","type":"io.kestra.core.tasks.flows.Sequential"}],"edges":[{"source":"n1","target":"n2"}]}`))
	}))
	t.Cleanup(server.Close)

	var buf bytes.Buffer
	err := runFlowsGenerateGraph(newTestClient(t, server.URL), "my.namespace", "my-flow", nil, nil, newTableRenderer(&buf))
	if err != nil {
		t.Fatalf("runFlowsGenerateGraph error: %v", err)
	}
	out := buf.String()
	for _, want := range []string{"n1", "Sequential", "Edges: 1"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestRunFlowsGenerateGraph_Revision(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("revision"); got != "3" {
			t.Errorf("expected revision=3, got %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"nodes":[],"edges":[]}`))
	}))
	t.Cleanup(server.Close)

	rev := 3
	var buf bytes.Buffer
	err := runFlowsGenerateGraph(newTestClient(t, server.URL), "my.namespace", "my-flow", &rev, nil, newTableRenderer(&buf))
	if err != nil {
		t.Fatalf("runFlowsGenerateGraph error: %v", err)
	}
}

func TestFlowsTaskCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsTaskCommand()
	_, err := executeCommand(cmd, "my.ns", "my-flow", "my-task")
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsExportByIdsCommand_NoArgs(t *testing.T) {
	cmd := newFlowsExportByIdsCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
}

func TestFlowsExportByIdsCommand_InvalidFormat(t *testing.T) {
	origOutput := globalFlags.Output
	globalFlags.Output = "table"
	defer func() { globalFlags.Output = origOutput }()

	cmd := newFlowsExportByIdsCommand()
	_, err := executeCommand(cmd, "bad-format")
	if err == nil {
		t.Fatal("expected error for invalid format")
	}
	if !strings.Contains(err.Error(), "namespace") {
		t.Fatalf("expected namespace error, got: %v", err)
	}
}

func TestFlowsExportByIdsCommand_ClientError(t *testing.T) {
	origOutput := globalFlags.Output
	globalFlags.Output = "table"
	defer func() { globalFlags.Output = origOutput }()

	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsExportByIdsCommand()
	_, err := executeCommand(cmd, "my.ns/flow1", "--output-file", "/dev/null")
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsExportByQueryCommand_ClientError(t *testing.T) {
	origOutput := globalFlags.Output
	globalFlags.Output = "table"
	defer func() { globalFlags.Output = origOutput }()

	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsExportByQueryCommand()
	_, err := executeCommand(cmd, "--output-file", "/dev/null")
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsDeleteByQueryCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsDeleteByQueryCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsDisableByQueryCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsDisableByQueryCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsEnableByQueryCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsEnableByQueryCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsSearchBySourceCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsSearchBySourceCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsConcurrencyLimitsCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsConcurrencyLimitsCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsDeleteRevisionsCommand_NoArgs(t *testing.T) {
	cmd := newFlowsDeleteRevisionsCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
	if !strings.Contains(err.Error(), "accepts 2 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func TestFlowsDeleteRevisionsCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsDeleteRevisionsCommand()
	_, err := executeCommand(cmd, "my.namespace", "my-flow")
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsListByNamespaceCommand_NoArgs(t *testing.T) {
	cmd := newFlowsListByNamespaceCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
	if !strings.Contains(err.Error(), "accepts 1 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func TestFlowsListByNamespaceCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsListByNamespaceCommand()
	_, err := executeCommand(cmd, "my.namespace")
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsListDeprecatedCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsListDeprecatedCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsExpressionsCommand_MissingFile(t *testing.T) {
	cmd := newFlowsExpressionsCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when --file not provided")
	}
	if !strings.Contains(err.Error(), `"file" not set`) {
		t.Fatalf("expected --file error, got: %v", err)
	}
}

func TestFlowsExpressionsCommand_ClientError(t *testing.T) {
	f, err := os.CreateTemp("", "flow-*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(f.Name())
	f.WriteString("id: my-flow\nnamespace: my.ns\n")
	f.Close()

	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsExpressionsCommand()
	_, err = executeCommand(cmd, "--file", f.Name())
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestFlowsNamespaceDependenciesCommand_NoArgs(t *testing.T) {
	cmd := newFlowsNamespaceDependenciesCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
	if !strings.Contains(err.Error(), "accepts 1 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func TestFlowsNamespaceDependenciesCommand_ClientError(t *testing.T) {
	original := newClientFunc
	newClientFunc = func() (*Client, error) {
		return nil, errors.New("client error")
	}
	defer func() { newClientFunc = original }()

	cmd := newFlowsNamespaceDependenciesCommand()
	_, err := executeCommand(cmd, "my.namespace")
	if err == nil {
		t.Fatal("expected client error")
	}
	if !strings.Contains(err.Error(), "client error") {
		t.Fatalf("expected client error, got: %v", err)
	}
}

func TestRunFlowsNamespaceDependencies(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"nodes":[{"uid":"n1","id":"flow-a","namespace":"my.namespace"}],"edges":[{"source":"n1","target":"n2","relation":"FLOW_TASK"}]}`))
	}))
	t.Cleanup(server.Close)

	var buf bytes.Buffer
	err := runFlowsNamespaceDependencies(newTestClient(t, server.URL), "my.namespace", false, newTableRenderer(&buf))
	if err != nil {
		t.Fatalf("runFlowsNamespaceDependencies error: %v", err)
	}
	out := buf.String()
	for _, want := range []string{"n1", "n2", "FLOW_TASK", "1 node(s), 1 dependency edge(s)"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func captureStdout(fn func() error) (string, error) {
	originalStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		return "", err
	}
	defer func() {
		os.Stdout = originalStdout
	}()

	os.Stdout = w

	var buf bytes.Buffer
	copyDone := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(&buf, r)
		r.Close()
		copyDone <- copyErr
	}()

	closed := false
	defer func() {
		if !closed {
			w.Close()
		}
	}()

	errFn := fn()
	if !closed {
		w.Close()
		closed = true
	}

	copyErr := <-copyDone

	if errFn != nil {
		return buf.String(), errFn
	}
	return buf.String(), copyErr
}

func TestFlowsValidateTaskCommand_NoFile(t *testing.T) {
	cmd := newFlowsValidateTaskCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when --file is missing")
	}
	if !strings.Contains(err.Error(), `"file" not set`) {
		t.Fatalf("expected --file error, got: %v", err)
	}
}

func TestRunFlowsValidateTask_Valid(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"index":0,"constraints":"","warnings":[]}`))
	}))
	t.Cleanup(server.Close)

	f, err := os.CreateTemp("", "task-*.yml")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	defer os.Remove(f.Name())
	_, _ = f.WriteString("type: io.kestra.plugin.core.log.Log\nmessage: hello")
	f.Close()

	var buf bytes.Buffer
	err = runFlowsValidateTask(newTestClient(t, server.URL), f.Name(), "tasks", newTableRenderer(&buf))
	if err != nil {
		t.Fatalf("runFlowsValidateTask error: %v", err)
	}
	if !strings.Contains(buf.String(), "passed") {
		t.Errorf("expected 'passed' in output, got:\n%s", buf.String())
	}
}

func TestRunFlowsValidateTask_Invalid(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"index":0,"constraints":"type is required","warnings":[]}`))
	}))
	t.Cleanup(server.Close)

	f, err := os.CreateTemp("", "task-*.yml")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	defer os.Remove(f.Name())
	_, _ = f.WriteString("message: hello")
	f.Close()

	var buf bytes.Buffer
	err = runFlowsValidateTask(newTestClient(t, server.URL), f.Name(), "tasks", newTableRenderer(&buf))
	if err != nil {
		t.Fatalf("runFlowsValidateTask error: %v", err)
	}
	if !strings.Contains(buf.String(), "type is required") {
		t.Errorf("expected constraint message in output, got:\n%s", buf.String())
	}
}

func TestFlowsValidateTriggerCommand_NoFile(t *testing.T) {
	cmd := newFlowsValidateTriggerCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when --file is missing")
	}
	if !strings.Contains(err.Error(), `"file" not set`) {
		t.Fatalf("expected --file error, got: %v", err)
	}
}

func TestRunFlowsValidateTrigger_Valid(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"index":0,"constraints":"","warnings":["deprecated field"]}`))
	}))
	t.Cleanup(server.Close)

	f, err := os.CreateTemp("", "trigger-*.yml")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	defer os.Remove(f.Name())
	_, _ = f.WriteString("type: io.kestra.plugin.core.trigger.Schedule\ncron: \"0 * * * *\"")
	f.Close()

	var buf bytes.Buffer
	err = runFlowsValidateTrigger(newTestClient(t, server.URL), f.Name(), newTableRenderer(&buf))
	if err != nil {
		t.Fatalf("runFlowsValidateTrigger error: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "passed") {
		t.Errorf("expected 'passed' in output, got:\n%s", out)
	}
	if !strings.Contains(out, "deprecated field") {
		t.Errorf("expected warning in output, got:\n%s", out)
	}
}

func TestFlowsUpdateConcurrencyCommand_NoArgs(t *testing.T) {
	cmd := newFlowsUpdateConcurrencyCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
	if !strings.Contains(err.Error(), "accepts 2 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func TestFlowsUpdateConcurrencyCommand_RequiresRunning(t *testing.T) {
	cmd := newFlowsUpdateConcurrencyCommand()
	_, err := executeCommand(cmd, "prod", "my-flow")
	if err == nil {
		t.Fatal("expected error when --running is missing")
	}
	if !strings.Contains(err.Error(), `required flag(s) "running" not set`) {
		t.Fatalf("expected required --running error, got: %v", err)
	}
}

func TestRunFlowsUpdateConcurrency(t *testing.T) {
	for _, running := range []int32{0, 5} {
		t.Run(strconv.Itoa(int(running)), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPut {
					t.Errorf("expected PUT, got %s", r.Method)
					http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
					return
				}

				if !strings.HasSuffix(r.URL.Path, "/main/concurrency-limit") {
					t.Errorf("unexpected path: %s", r.URL.Path)
				}

				var body struct {
					Namespace string `json:"namespace"`
					FlowId    string `json:"flowId"`
					Running   *int32 `json:"running"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode request body: %v", err)
					http.Error(w, "invalid request body", http.StatusBadRequest)
					return
				}
				if body.Running == nil {
					t.Error("request body omitted running")
					http.Error(w, "missing running", http.StatusBadRequest)
					return
				}
				if *body.Running != running {
					t.Errorf("request running = %d, want %d", *body.Running, running)
					http.Error(w, "unexpected running value", http.StatusBadRequest)
					return
				}
				t.Logf("request body includes running=%d", *body.Running)

				w.Header().Set("Content-Type", "application/json")
				resp := kestra.ConcurrencyLimit{TenantId: "main", Namespace: body.Namespace, FlowId: body.FlowId, Running: body.Running}
				if err := json.NewEncoder(w).Encode(resp); err != nil {
					t.Errorf("encode response body: %v", err)
					return
				}
			}))
			t.Cleanup(server.Close)

			var buf bytes.Buffer
			err := runFlowsUpdateConcurrency(newTestClient(t, server.URL), "prod", "my-flow", running, newTableRenderer(&buf))
			if err != nil {
				t.Fatalf("runFlowsUpdateConcurrency error: %v", err)
			}
			out := buf.String()
			for _, want := range []string{"prod", "my-flow", strconv.Itoa(int(running)), "updated"} {
				if !strings.Contains(out, want) {
					t.Errorf("output missing %q:\n%s", want, out)
				}
			}
		})
	}
}

func TestRunFlowsUpdateConcurrencyRejectsNegativeRunning(t *testing.T) {
	requested := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = true
		http.Error(w, "unexpected request", http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)

	err := runFlowsUpdateConcurrency(newTestClient(t, server.URL), "prod", "my-flow", -1, newTableRenderer(io.Discard))
	if err == nil {
		t.Fatal("expected error for negative --running")
	}
	if err.Error() != "--running must be >= 0" {
		t.Fatalf("unexpected error: %v", err)
	}
	if requested {
		t.Fatal("negative --running sent an HTTP request")
	}
}

func TestFlowsNamespaceSyncCommand_NoArgs(t *testing.T) {
	cmd := newFlowsNamespaceSyncCommand()
	_, err := executeCommand(cmd)
	if err == nil {
		t.Fatal("expected error when no args provided")
	}
	if !strings.Contains(err.Error(), "accepts 2 arg") {
		t.Fatalf("expected args error, got: %v", err)
	}
}

func writeNamespaceSyncFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "flows.yaml")
	if err := os.WriteFile(path, []byte("id: flow-one\nnamespace: prod\n"), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	return path
}

func namespaceSyncServer(t *testing.T, gotMethod *string, gotQuery *url.Values) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*gotMethod = r.Method
		*gotQuery = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"f1","namespace":"prod","flowId":"flow-one"}]`))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestRunFlowsNamespaceSync(t *testing.T) {
	var gotMethod string
	var gotQuery url.Values
	server := namespaceSyncServer(t, &gotMethod, &gotQuery)

	var buf bytes.Buffer
	err := runFlowsNamespaceSync(newTestClient(t, server.URL), "prod", writeNamespaceSyncFile(t), false, true, newTableRenderer(&buf))
	if err != nil {
		t.Fatalf("runFlowsNamespaceSync error: %v", err)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("expected POST, got %s", gotMethod)
	}
	if !strings.Contains(buf.String(), "prod") {
		t.Errorf("expected namespace in output, got:\n%s", buf.String())
	}
	if got := gotQuery.Get("delete"); got != "false" {
		t.Errorf("expected delete=false, got query %v", gotQuery)
	}
	if _, ok := gotQuery["override"]; ok {
		t.Errorf("override must not be sent, got query %v", gotQuery)
	}
}

func TestRunFlowsNamespaceSync_Delete(t *testing.T) {
	var gotMethod string
	var gotQuery url.Values
	server := namespaceSyncServer(t, &gotMethod, &gotQuery)

	var buf bytes.Buffer
	if err := runFlowsNamespaceSync(newTestClient(t, server.URL), "prod", writeNamespaceSyncFile(t), true, true, newTableRenderer(&buf)); err != nil {
		t.Fatalf("runFlowsNamespaceSync error: %v", err)
	}
	if got := gotQuery.Get("delete"); got != "true" {
		t.Errorf("expected delete=true, got query %v", gotQuery)
	}
}

func TestFlowsNamespaceSyncCommand_DeprecatedOverride(t *testing.T) {
	var gotMethod string
	var gotQuery url.Values
	server := namespaceSyncServer(t, &gotMethod, &gotQuery)

	original := newClientFunc
	newClientFunc = func() (*Client, error) { return newTestClient(t, server.URL), nil }
	defer func() { newClientFunc = original }()

	// Cobra writes flag deprecation notices to its output writer, which defaults to
	// os.Stderr when SetOut is not called (as in the real binary). Leave it unset and
	// capture os.Stderr so the test proves the warning stays off stdout.
	cmd := newFlowsNamespaceSyncCommand()
	cmd.SetArgs([]string{"prod", writeNamespaceSyncFile(t), "--override"})

	originalStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stderr = w
	// Safety net: a panic in Execute must not leave os.Stderr on a closed pipe.
	t.Cleanup(func() { os.Stderr = originalStderr })
	stdout, execErr := captureStdout(cmd.Execute)
	os.Stderr = originalStderr
	_ = w.Close()
	stderrBytes, _ := io.ReadAll(r)
	_ = r.Close()
	stderr := string(stderrBytes)

	if execErr != nil {
		t.Fatalf("--override must still be accepted, got: %v", execErr)
	}
	if !strings.Contains(stderr, "Flag --override has been deprecated") {
		t.Errorf("expected deprecation warning on stderr, got:\n%s", stderr)
	}
	if strings.Contains(stdout, "deprecated") {
		t.Errorf("deprecation warning leaked to stdout:\n%s", stdout)
	}
	if _, ok := gotQuery["override"]; ok {
		t.Errorf("override must not be sent, got query %v", gotQuery)
	}
	if got := gotQuery.Get("delete"); got != "false" {
		t.Errorf("expected delete=false, got query %v", gotQuery)
	}
}

func TestFlowsNamespaceSyncCommand_Help(t *testing.T) {
	cmd := newFlowsNamespaceSyncCommand()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("help error: %v", err)
	}
	if strings.Contains(buf.String(), "--override") {
		t.Errorf("deprecated --override must be hidden from help, got:\n%s", buf.String())
	}
}

// --- Array-format labels regression tests (kestra-io/kestractl#83) -----------
//
// Kestra returns flow labels as a JSON array ([{"key":..,"value":..}]) which the
// generated client cannot decode into its object-typed field, failing every
// flows get/list/deploy against a namespace that has labelled flows. These tests
// drive the real SDK against a stub server returning array-format labels and
// assert the commands recover from the raw response body.

// A complete, otherwise-valid flow that fails to decode ONLY because of its
// array-format labels — faithfully reproducing #83 (see the assertion in
// TestConfirmArrayLabelsDecodeError).
const flowWithArrayLabelsJSON = `{"id":"my-flow","namespace":"my.namespace","revision":2,"description":"labelled flow","disabled":false,"deleted":false,"tasks":[],"source":"id: my-flow\nnamespace: my.namespace\nlabels:\n  - key: type\n    value: data_extraction\n","labels":[{"key":"type","value":"data_extraction"},{"key":"version","value":"v2"}]}`

func TestRunFlowsGet_ArrayLabels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The version probe is answered 404 so the shim stays off and the
		// raw-body fallback under test is what actually decodes the flow.
		if r.URL.Path == "/api/v1/configs" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/flows/my.namespace/my-flow") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(flowWithArrayLabelsJSON))
	}))
	t.Cleanup(server.Close)

	var buf bytes.Buffer
	err := runFlowsGet(newTestClient(t, server.URL), "my.namespace", "my-flow", newTableRenderer(&buf))
	if err != nil {
		t.Fatalf("runFlowsGet error: %v", err)
	}
	if !strings.Contains(buf.String(), "data_extraction") {
		t.Errorf("expected flow source in output, got:\n%s", buf.String())
	}
}

func TestRunFlowsGet_ArrayLabels_JSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(flowWithArrayLabelsJSON))
	}))
	t.Cleanup(server.Close)

	var buf bytes.Buffer
	if err := runFlowsGet(newTestClient(t, server.URL), "my.namespace", "my-flow", newJSONRenderer(&buf)); err != nil {
		t.Fatalf("runFlowsGet error: %v", err)
	}

	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, buf.String())
	}
	if got["id"] != "my-flow" {
		t.Errorf("expected id my-flow, got %v", got["id"])
	}
	if got["revision"] != float64(2) {
		t.Errorf("expected revision 2, got %v", got["revision"])
	}
	if !strings.Contains(got["source"].(string), "data_extraction") {
		t.Errorf("expected recovered source, got %v", got["source"])
	}
}

func TestRunFlowsList_Namespace_ArrayLabels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The version probe is answered 404 so the shim stays off and the
		// raw-body fallback under test is what actually decodes the flow.
		if r.URL.Path == "/api/v1/configs" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/flows/my.namespace") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[" + flowWithArrayLabelsJSON + `,{"id":"second","namespace":"my.namespace","revision":1,"disabled":false,"deleted":false,"tasks":[],"labels":[{"key":"team","value":"data"}]}]`))
	}))
	t.Cleanup(server.Close)

	var buf bytes.Buffer
	if err := runFlowsList(newTestClient(t, server.URL), "my.namespace", newTableRenderer(&buf)); err != nil {
		t.Fatalf("runFlowsList error: %v", err)
	}
	out := buf.String()
	for _, want := range []string{"my-flow", "second", "labelled flow"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestListAllFlows_Search_ArrayLabels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The version probe is answered 404 so the shim stays off and the
		// raw-body fallback under test is what actually decodes the flow.
		if r.URL.Path == "/api/v1/configs" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/flows/search") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[` + flowWithArrayLabelsJSON + `],"total":1}`))
	}))
	t.Cleanup(server.Close)

	// namespace "" routes through listAllFlows -> SearchFlows.
	var buf bytes.Buffer
	if err := runFlowsList(newTestClient(t, server.URL), "", newTableRenderer(&buf)); err != nil {
		t.Fatalf("runFlowsList (all) error: %v", err)
	}
	if !strings.Contains(buf.String(), "my-flow") {
		t.Errorf("expected flow in output, got:\n%s", buf.String())
	}
}

func TestDeployFlow_OverrideWithArrayLabels(t *testing.T) {
	var putCalled bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			// Exists-check: 200 with array-format labels -> decode fails but flow exists.
			_, _ = w.Write([]byte(flowWithArrayLabelsJSON))
		case http.MethodPut:
			putCalled = true
			// Update response also carries the array-format labels.
			_, _ = w.Write([]byte(`{"id":"my-flow","namespace":"my.namespace","revision":3,"disabled":false,"deleted":false,"tasks":[],"labels":[{"key":"type","value":"data_extraction"}]}`))
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	}))
	t.Cleanup(server.Close)

	tmpFile, err := os.CreateTemp(t.TempDir(), "flow-*.yaml")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	_, _ = tmpFile.WriteString("id: my-flow\nnamespace: my.namespace\nlabels:\n  - key: type\n    value: data_extraction\ntasks:\n  - id: t1\n    type: io.kestra.plugin.core.log.Log\n    message: hi\n")
	tmpFile.Close()

	result := deployFlow(newTestClient(t, server.URL), tmpFile.Name(), "", "", false, true)
	if !result.Success {
		t.Fatalf("expected deploy success, got error: %s", result.Error)
	}
	if !putCalled {
		t.Error("expected the update PUT to be issued")
	}
	if result.Revision != 3 {
		t.Errorf("expected revision 3, got %d", result.Revision)
	}
}

func TestDeployFlow_CreateWithArrayLabels(t *testing.T) {
	var postCalled bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			// Exists-check: flow does not exist.
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPost:
			postCalled = true
			_, _ = w.Write([]byte(`{"id":"my-flow","namespace":"my.namespace","revision":1,"disabled":false,"deleted":false,"tasks":[],"labels":[{"key":"type","value":"data_extraction"}]}`))
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	}))
	t.Cleanup(server.Close)

	tmpFile, err := os.CreateTemp(t.TempDir(), "flow-*.yaml")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	_, _ = tmpFile.WriteString("id: my-flow\nnamespace: my.namespace\nlabels:\n  - key: type\n    value: data_extraction\ntasks:\n  - id: t1\n    type: io.kestra.plugin.core.log.Log\n    message: hi\n")
	tmpFile.Close()

	result := deployFlow(newTestClient(t, server.URL), tmpFile.Name(), "", "", false, false)
	if !result.Success {
		t.Fatalf("expected deploy success, got error: %s", result.Error)
	}
	if !postCalled {
		t.Error("expected the create POST to be issued")
	}
	if result.Revision != 1 {
		t.Errorf("expected revision 1, got %d", result.Revision)
	}
}

func TestDeployFlow_NamespacePrefixAndDisableTriggers(t *testing.T) {
	var gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			gotBody = string(body)
			_, _ = w.Write([]byte(`{"id":"my-flow","namespace":"staging.pr42.my.namespace","revision":1,"disabled":false,"deleted":false,"tasks":[]}`))
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	}))
	t.Cleanup(server.Close)

	tmpFile, err := os.CreateTemp(t.TempDir(), "flow-*.yaml")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	_, _ = tmpFile.WriteString("id: my-flow\nnamespace: my.namespace\ntriggers:\n  - id: sched\n    type: io.kestra.plugin.core.trigger.Schedule\n    cron: \"* * * * *\"\ntasks:\n  - id: t1\n    type: io.kestra.plugin.core.log.Log\n    message: hi\n")
	tmpFile.Close()

	result := deployFlow(newTestClient(t, server.URL), tmpFile.Name(), "", "staging.pr42", true, false)
	if !result.Success {
		t.Fatalf("expected deploy success, got error: %s", result.Error)
	}
	if result.Namespace != "staging.pr42.my.namespace" {
		t.Fatalf("expected prefixed namespace, got %q", result.Namespace)
	}
	if !strings.Contains(gotBody, "namespace: staging.pr42.my.namespace") {
		t.Fatalf("expected prefixed namespace in deployed source, got: %s", gotBody)
	}
	if !strings.Contains(gotBody, "disabled: true") {
		t.Fatalf("expected trigger disabled in deployed source, got: %s", gotBody)
	}
}

func TestTryParseFlowFromError(t *testing.T) {
	t.Run("recovers flow from labelled body", func(t *testing.T) {
		sdkErr := &kestra.GenericOpenAPIError{}
		setGenericOpenAPIErrorBody(sdkErr, []byte(flowWithArrayLabelsJSON))
		f, ok := tryParseFlowFromError(sdkErr)
		if !ok {
			t.Fatal("expected recovery to succeed")
		}
		if f.ID != "my-flow" || f.Namespace != "my.namespace" || f.Revision != 2 {
			t.Errorf("unexpected parsed flow: %+v", f)
		}
		if !strings.Contains(f.Source, "data_extraction") {
			t.Errorf("expected source recovered, got %q", f.Source)
		}
	})

	t.Run("propagates genuine error body without id", func(t *testing.T) {
		sdkErr := &kestra.GenericOpenAPIError{}
		setGenericOpenAPIErrorBody(sdkErr, []byte(`{"message":"boom"}`))
		if _, ok := tryParseFlowFromError(sdkErr); ok {
			t.Fatal("expected recovery to fail for an error body without an id")
		}
	})

	t.Run("ignores non-SDK errors", func(t *testing.T) {
		if _, ok := tryParseFlowFromError(errors.New("plain error")); ok {
			t.Fatal("expected recovery to fail for a non-SDK error")
		}
	})
}

func TestTryParseFlowListFromError(t *testing.T) {
	t.Run("recovers array body", func(t *testing.T) {
		sdkErr := &kestra.GenericOpenAPIError{}
		setGenericOpenAPIErrorBody(sdkErr, []byte("["+flowWithArrayLabelsJSON+"]"))
		flows, ok := tryParseFlowListFromError(sdkErr)
		if !ok || len(flows) != 1 || flows[0].ID != "my-flow" {
			t.Fatalf("unexpected recovery: ok=%v flows=%+v", ok, flows)
		}
	})

	t.Run("rejects non-array body", func(t *testing.T) {
		sdkErr := &kestra.GenericOpenAPIError{}
		setGenericOpenAPIErrorBody(sdkErr, []byte(`{"message":"boom"}`))
		if _, ok := tryParseFlowListFromError(sdkErr); ok {
			t.Fatal("expected recovery to fail for a non-array body")
		}
	})
}

func TestTryParseFlowSearchFromError(t *testing.T) {
	t.Run("recovers paged body", func(t *testing.T) {
		sdkErr := &kestra.GenericOpenAPIError{}
		setGenericOpenAPIErrorBody(sdkErr, []byte(`{"results":[`+flowWithArrayLabelsJSON+`],"total":7}`))
		flows, total, ok := tryParseFlowSearchFromError(sdkErr)
		if !ok || total != 7 || len(flows) != 1 || flows[0].ID != "my-flow" {
			t.Fatalf("unexpected recovery: ok=%v total=%d flows=%+v", ok, total, flows)
		}
	})

	t.Run("rejects body without results", func(t *testing.T) {
		sdkErr := &kestra.GenericOpenAPIError{}
		setGenericOpenAPIErrorBody(sdkErr, []byte(`{"message":"boom"}`))
		if _, _, ok := tryParseFlowSearchFromError(sdkErr); ok {
			t.Fatal("expected recovery to fail for a body without results")
		}
	})
}

// TestConfirmFixtureDecodeError guards fixture fidelity: it asserts that the
// shared fixture is a valid flow that the generated client fails to decode —
// the condition the tryParseFlow* fallbacks exist to recover from. The v2 SDK
// accepts array-format labels (the original #83 condition), but its strict
// decode still rejects the fixture because the required `draft` property is
// absent, as it is in responses from servers older than 2.0. If the SDK ever
// decodes the fixture as-is, this test flips and the workaround (and its
// tests) can be retired.
func TestConfirmFixtureDecodeError(t *testing.T) {
	var fws kestra.FlowWithSource
	err := json.Unmarshal([]byte(flowWithArrayLabelsJSON), &fws)
	if err == nil {
		t.Fatal("decode unexpectedly succeeded: the tryParseFlow* fallbacks have no condition left to recover from")
	}
	if !strings.Contains(err.Error(), "draft") {
		t.Fatalf("fixture fails to decode for the wrong reason (want a missing-draft error): %v", err)
	}
}

// syncDirRequest captures what the multipart namespace-sync sent.
type syncDirRequest struct {
	method, path, rawPath, contentType string
	query                              url.Values
	parts                              map[string]string // filename -> content
	partNames                          []string
}

func syncDirServer(t *testing.T, status int, response string, got *syncDirRequest, calls *int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		got.method = r.Method
		got.path = r.URL.Path
		got.rawPath = r.URL.EscapedPath()
		got.query = r.URL.Query()
		got.contentType = r.Header.Get("Content-Type")
		got.parts = map[string]string{}
		if mr, err := r.MultipartReader(); err == nil {
			for {
				p, err := mr.NextPart()
				if err != nil {
					break
				}
				b, _ := io.ReadAll(p)
				// Part.FileName() strips directories; read the raw header instead.
				_, params, _ := mime.ParseMediaType(p.Header.Get("Content-Disposition"))
				got.parts[params["filename"]] = string(b)
				got.partNames = append(got.partNames, p.FormName())
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(server.Close)
	return server
}

func writeSyncDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const syncOKResponse = `[{"id":"a","namespace":"prod","flowId":"a"},{"id":"b","namespace":"prod","flowId":"b"}]`

func TestRunFlowsNamespaceSync_Directory(t *testing.T) {
	var got syncDirRequest
	calls := 0
	server := syncDirServer(t, 200, syncOKResponse, &got, &calls)
	dir := writeSyncDir(t, map[string]string{"a.yaml": "id: a\nnamespace: prod\n", "sub/b.yml": "id: b\nnamespace: prod\n"})

	var buf bytes.Buffer
	if err := runFlowsNamespaceSync(newTestClient(t, server.URL), "prod", dir, false, true, newTableRenderer(&buf)); err != nil {
		t.Fatalf("error: %v", err)
	}
	if calls != 1 || got.method != http.MethodPost || got.path != "/api/v1/main/flows/prod" {
		t.Fatalf("unexpected request: calls=%d %s %s", calls, got.method, got.path)
	}
	if !strings.HasPrefix(got.contentType, "multipart/form-data") {
		t.Errorf("content type = %q", got.contentType)
	}
	if got.query.Get("delete") != "false" || got.query.Get("override") != "false" {
		t.Errorf("expected explicit delete=false&override=false, got %v", got.query)
	}
	if len(got.parts) != 2 || got.parts["a.yaml"] == "" || got.parts["sub/b.yml"] == "" {
		t.Errorf("unexpected parts: %v", got.parts)
	}
	for _, n := range got.partNames {
		if n != "flows" {
			t.Errorf("part name = %q, want flows", n)
		}
	}
	out := buf.String()
	if !strings.Contains(out, "synced from 2 file(s): 2 flow(s) created or updated, 0 deleted.") {
		t.Errorf("unexpected output: %s", out)
	}
}

func TestRunFlowsNamespaceSync_DirectoryDelete(t *testing.T) {
	var got syncDirRequest
	calls := 0
	server := syncDirServer(t, 200, syncOKResponse, &got, &calls)
	dir := writeSyncDir(t, map[string]string{"a.yaml": "id: a\nnamespace: prod\n"})

	var buf bytes.Buffer
	if err := runFlowsNamespaceSync(newTestClient(t, server.URL), "prod", dir, true, true, newTableRenderer(&buf)); err != nil {
		t.Fatalf("error: %v", err)
	}
	if got.query.Get("delete") != "true" {
		t.Errorf("expected delete=true, got %v", got.query)
	}
}

func TestRunFlowsNamespaceSync_DirectoryNotRecursiveAndHidden(t *testing.T) {
	var got syncDirRequest
	calls := 0
	server := syncDirServer(t, 200, syncOKResponse, &got, &calls)
	dir := writeSyncDir(t, map[string]string{
		"a.yaml":       "id: a\nnamespace: prod\n",
		"sub/b.yaml":   "id: b\nnamespace: prod\n",
		".hidden.yaml": "id: h\nnamespace: prod\n",
		".git/c.yaml":  "id: c\nnamespace: prod\n",
		"notes.txt":    "ignored",
	})

	var buf bytes.Buffer
	if err := runFlowsNamespaceSync(newTestClient(t, server.URL), "prod", dir, false, false, newTableRenderer(&buf)); err != nil {
		t.Fatalf("error: %v", err)
	}
	if len(got.parts) != 1 || got.parts["a.yaml"] == "" {
		t.Errorf("expected only a.yaml, got %v", got.parts)
	}
}

func TestRunFlowsNamespaceSync_DirectoryNoFilesNoRequest(t *testing.T) {
	var got syncDirRequest
	calls := 0
	server := syncDirServer(t, 200, syncOKResponse, &got, &calls)

	for name, files := range map[string]map[string]string{
		"empty":   {},
		"no yaml": {"notes.txt": "x"},
		"hidden":  {".a.yaml": "id: a"},
		"subdir":  {"sub/a.yaml": "id: a"}, // ignored when not recursive
	} {
		dir := writeSyncDir(t, files)
		recursive := name != "subdir"
		var buf bytes.Buffer
		err := runFlowsNamespaceSync(newTestClient(t, server.URL), "prod", dir, true, recursive, newTableRenderer(&buf))
		if err == nil || !strings.Contains(err.Error(), "no .yaml or .yml files") {
			t.Errorf("%s: expected no-files error, got %v", name, err)
		}
	}
	if calls != 0 {
		t.Errorf("no request must be sent, got %d", calls)
	}
}

func TestRunFlowsNamespaceSync_DirectoryMultiDocRejected(t *testing.T) {
	var got syncDirRequest
	calls := 0
	server := syncDirServer(t, 200, syncOKResponse, &got, &calls)
	dir := writeSyncDir(t, map[string]string{
		"ok.yaml":    "id: a\nnamespace: prod\n",
		"multi.yaml": "id: a\nnamespace: prod\n---\nid: b\nnamespace: prod\n",
	})

	var buf bytes.Buffer
	err := runFlowsNamespaceSync(newTestClient(t, server.URL), "prod", dir, false, true, newTableRenderer(&buf))
	if err == nil || !strings.Contains(err.Error(), "multi.yaml") {
		t.Fatalf("expected error naming multi.yaml, got %v", err)
	}
	if calls != 0 {
		t.Errorf("no request must be sent, got %d", calls)
	}
}

func TestIsMultiDocumentYAML(t *testing.T) {
	tests := map[string]struct {
		in   string
		want bool
	}{
		"single":                {"id: a\n", false},
		"leading separator":     {"---\nid: a\n", false},
		"leading comment+sep":   {"# c\n---\nid: a\n", false},
		"trailing separator":    {"id: a\n---\n", false},
		"two docs":              {"id: a\n---\nid: b\n", true},
		"two docs crlf":         {"id: a\r\n---\r\nid: b\r\n", true},
		"separator trailing sp": {"id: a\n---  \nid: b\n", true},
		"separator comment":     {"id: a\n--- # next\nid: b\n", true},
		"in block scalar":       {"id: a\ndescription: |\n  ---\n  text\n", false},
		"dashes in value":       {"id: a\nmessage: ---\n", false},
		"inline doc start":      {"id: a\n--- id: b\n", true},
		"inline doc tag":        {"id: a\n--- !!map\nid: b\n", true},
		"directive":             {"%YAML 1.2\n---\nid: a\nnamespace: prod\n", false},
		"directive two docs":    {"%YAML 1.2\n---\nid: a\n---\nid: b\n", true},
	}
	for name, tc := range tests {
		if got := isMultiDocumentYAML(tc.in); got != tc.want {
			t.Errorf("%s: got %v want %v", name, got, tc.want)
		}
	}
}

func TestRunFlowsNamespaceSync_FileStillYAML(t *testing.T) {
	var contentType string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType = r.Header.Get("Content-Type")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(server.Close)

	var buf bytes.Buffer
	if err := runFlowsNamespaceSync(newTestClient(t, server.URL), "prod", writeNamespaceSyncFile(t), false, true, newTableRenderer(&buf)); err != nil {
		t.Fatalf("error: %v", err)
	}
	if !strings.Contains(contentType, "application/x-yaml") {
		t.Errorf("content type = %q, want application/x-yaml", contentType)
	}
}

func TestRunFlowsNamespaceSync_DirectoryHTTPErrors(t *testing.T) {
	tests := []struct {
		status int
		body   string
		want   string
	}{
		{413, ``, "request too large"},
		{415, ``, "concatenate"},
		{422, `{"message":"flow namespace is invalid"}`, "flow namespace is invalid"},
	}
	for _, tc := range tests {
		var got syncDirRequest
		calls := 0
		server := syncDirServer(t, tc.status, tc.body, &got, &calls)
		dir := writeSyncDir(t, map[string]string{"a.yaml": "id: a\nnamespace: prod\n"})
		var buf bytes.Buffer
		err := runFlowsNamespaceSync(newTestClient(t, server.URL), "prod", dir, false, true, newTableRenderer(&buf))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("status %d: expected %q, got %v", tc.status, tc.want, err)
		}
	}
}

func TestRunFlowsNamespaceSync_DirectoryEscapesPath(t *testing.T) {
	var got syncDirRequest
	calls := 0
	server := syncDirServer(t, 200, `[]`, &got, &calls)
	client := newTestClient(t, server.URL)
	client.Tenant = "my tenant"
	dir := writeSyncDir(t, map[string]string{"a.yaml": "id: a\nnamespace: x\n"})

	var buf bytes.Buffer
	if err := runFlowsNamespaceSync(client, "a/b c", dir, false, true, newTableRenderer(&buf)); err != nil {
		t.Fatalf("error: %v", err)
	}
	if got.rawPath != "/api/v1/my%20tenant/flows/a%2Fb%20c" {
		t.Errorf("raw path = %q", got.rawPath)
	}
}

func TestRunFlowsNamespaceSync_DirectoryCountsDeleted(t *testing.T) {
	var got syncDirRequest
	calls := 0
	// The server lists deleted flows first, still with deleted=false.
	server := syncDirServer(t, 200, `[{"id":"old","namespace":"prod","flowId":"old"},{"id":"a","namespace":"prod","flowId":"a"},{"id":"b","namespace":"prod","flowId":"b"}]`, &got, &calls)
	dir := writeSyncDir(t, map[string]string{"a.yaml": "id: a\nnamespace: prod\n", "b.yaml": "id: b\nnamespace: prod\n"})

	var buf bytes.Buffer
	if err := runFlowsNamespaceSync(newTestClient(t, server.URL), "prod", dir, true, true, newTableRenderer(&buf)); err != nil {
		t.Fatalf("error: %v", err)
	}
	if !strings.Contains(buf.String(), "2 flow(s) created or updated, 1 deleted") {
		t.Errorf("unexpected output: %s", buf.String())
	}
}

func TestRunFlowsNamespaceSync_DirectoryFilenameCannotInjectHeaders(t *testing.T) {
	var got syncDirRequest
	calls := 0
	server := syncDirServer(t, 200, syncOKResponse, &got, &calls)
	name := "a\r\nX-Injected: yes\r\n\".yaml"
	dir := writeSyncDir(t, map[string]string{name: "id: a\nnamespace: prod\n"})

	var raw bytes.Buffer
	rawServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(&raw, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(syncOKResponse))
	}))
	t.Cleanup(rawServer.Close)

	var buf bytes.Buffer
	if err := runFlowsNamespaceSync(newTestClient(t, rawServer.URL), "prod", dir, false, true, newTableRenderer(&buf)); err != nil {
		t.Fatalf("error: %v", err)
	}
	if strings.Contains(raw.String(), "\r\nX-Injected") {
		t.Errorf("file name injected a part header:\n%q", raw.String())
	}

	buf.Reset()
	if err := runFlowsNamespaceSync(newTestClient(t, server.URL), "prod", dir, false, true, newTableRenderer(&buf)); err != nil {
		t.Fatalf("error: %v", err)
	}
	if _, ok := got.parts["a%0D%0AX-Injected: yes%0D%0A\".yaml"]; !ok || len(got.parts) != 1 {
		t.Errorf("expected one part with the CR/LF percent-encoded file name, got %v", got.parts)
	}
}

func writeTempFlowFile(t *testing.T) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "flow-*.yaml")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	_, _ = f.WriteString("id: a\nnamespace: x.y\ntasks:\n  - id: t1\n    type: io.kestra.plugin.core.log.Log\n    message: hi\n")
	f.Close()
	return f.Name()
}

func TestDeployFlow_ExistenceCheckConnectionDropped(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			panic(http.ErrAbortHandler)
		case http.MethodPost:
			posts.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"a","namespace":"x.y","revision":1}`))
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	}))
	t.Cleanup(server.Close)

	result := deployFlow(newTestClient(t, server.URL), writeTempFlowFile(t), "", "", false, true)
	if result.Success {
		t.Fatal("expected deploy to fail when the existence check gets no response")
	}
	if !strings.HasPrefix(result.Error, `Get "`) {
		t.Errorf("expected error from the GET, got: %s", result.Error)
	}
	if n := posts.Load(); n != 0 {
		t.Errorf("expected no create POST, got %d", n)
	}
}

func TestDeployFlow_ExistenceCheckConnectionRefused(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := server.URL
	server.Close()

	result := deployFlow(newTestClient(t, url), writeTempFlowFile(t), "", "", false, true)
	if result.Success {
		t.Fatal("expected deploy to fail when the server is unreachable")
	}
	if !strings.HasPrefix(result.Error, `Get "`) {
		t.Errorf("expected error attributed to the GET, got: %s", result.Error)
	}
}
