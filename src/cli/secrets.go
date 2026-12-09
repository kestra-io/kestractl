package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"text/tabwriter"

	kestra "github.com/kestra-io/client-sdk/go-sdk/v2/kestra_api_client"
	"github.com/spf13/cobra"
)

func newSecretsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "secrets",
		Short: "Manage namespace secrets.",
	}

	cmd.AddCommand(newSecretsListCommand())
	cmd.AddCommand(newSecretsSetCommand())
	cmd.AddCommand(newSecretsDeleteCommand())
	cmd.AddCommand(newSecretsPatchCommand())

	return cmd
}

func newSecretsListCommand() *cobra.Command {
	var page, size int32

	cmd := &cobra.Command{
		Use:   "list <namespace>",
		Short: "List secrets in a namespace.",
		Example: `  kestractl secrets list my.namespace
  kestractl secrets list my.namespace --output json`,
		Aliases: []string{"ls"},
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			renderer, err := NewRendererFromFlags(cmd.OutOrStdout())
			if err != nil {
				return err
			}
			client, err := newClientFunc()
			if err != nil {
				return err
			}
			return runSecretsList(client, args[0], page, size, renderer)
		},
	}

	cmd.Flags().Int32Var(&page, "page", 1, "Page number")
	cmd.Flags().Int32Var(&size, "size", 50, "Page size")
	return cmd
}

// runSecretsList lists a namespace's secrets via the tenant-scoped, filtered
// secrets search rather than the SDK's ListNamespaceSecrets endpoint
// (GET /namespaces/{namespace}/secrets), which a Kestra EE server can 403 on
// even for a token that succeeds on every other namespace-scoped list — see
// issue #172. The SDK has no generated client for this endpoint, so the
// request is built and decoded by hand; the response shape matches the
// generated ApiSecretListResponseApiSecretMeta model.
func runSecretsList(client *Client, namespace string, page, size int32, renderer *Renderer) error {
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 50
	}

	query := url.Values{}
	query.Set("filters[namespace][EQUALS]", namespace)
	query.Set("page", strconv.Itoa(int(page)))
	query.Set("size", strconv.Itoa(int(size)))

	body, err := client.doRawRequest(http.MethodGet, query, "secrets")
	if err != nil {
		return err
	}

	var resp kestra.ApiSecretListResponseApiSecretMeta
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("failed to parse secrets response: %w", err)
	}

	secrets := resp.GetResults()
	result := make([]map[string]any, len(secrets))
	for i, s := range secrets {
		result[i] = map[string]any{
			"key":         s.GetKey(),
			"namespace":   s.GetNamespace(),
			"description": s.GetDescription(),
		}
	}

	return renderer.Render(result, func(w *tabwriter.Writer) error {
		fmt.Fprintln(w, "KEY\tNAMESPACE\tDESCRIPTION")
		for _, s := range secrets {
			fmt.Fprintf(w, "%s\t%s\t%s\n",
				s.GetKey(),
				s.GetNamespace(),
				s.GetDescription(),
			)
		}
		total := int64(0)
		if t, ok := resp.GetTotalOk(); ok && t != nil {
			total = *t
		}
		fmt.Fprintf(w, "\nShowing %d secret(s) (page %d, total %d)\n", len(secrets), page, total)
		return nil
	})
}

func newSecretsSetCommand() *cobra.Command {
	var description string
	var fromFile string

	cmd := &cobra.Command{
		Use:   "set <namespace> <key> [value]",
		Short: "Create or update a secret in a namespace.",
		Long: `Create or update a secret in a namespace.

Use --from-file to store a file's content byte for byte instead of passing
the value on the command line. This sidesteps two common gotchas: a value
starting with "-" (e.g. a PEM/SSH private key) being parsed as a flag unless
preceded by --, and "$(cat file)"-style shell substitution silently
stripping a trailing newline that some secrets require.`,
		Example: `  kestractl secrets set my.namespace MY_API_KEY "secret-value"
  kestractl secrets set my.namespace MY_API_KEY "secret-value" --description "API key"
  kestractl secrets set my.namespace MY_KEY -- "-----BEGIN OPENSSH PRIVATE KEY-----..."
  kestractl secrets set my.namespace MY_SSH_KEY --from-file ~/.ssh/id_ed25519`,
		Args: cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			renderer, err := NewRendererFromFlags(cmd.OutOrStdout())
			if err != nil {
				return err
			}

			var value string
			switch {
			case fromFile != "" && len(args) == 3:
				cmd.SilenceUsage = false
				return fmt.Errorf("--from-file cannot be combined with a positional value")
			case fromFile != "":
				data, err := os.ReadFile(fromFile)
				if err != nil {
					return fmt.Errorf("failed to read %q: %w", fromFile, err)
				}
				value = string(data)
			case len(args) == 3:
				value = args[2]
			default:
				cmd.SilenceUsage = false
				return fmt.Errorf("a value is required unless --from-file is set")
			}

			client, err := newClientFunc()
			if err != nil {
				return err
			}
			return runSecretsSet(client, args[0], args[1], value, description, renderer)
		},
	}

	cmd.Flags().StringVar(&description, "description", "", "Secret description")
	cmd.Flags().StringVar(&fromFile, "from-file", "", "Read the secret value from this file, byte for byte")
	return cmd
}

func runSecretsSet(client *Client, namespace, key, value, description string, renderer *Renderer) error {
	sv := kestra.NewApiSecretValue(key, value)
	if description != "" {
		sv.SetDescription(description)
	}

	secrets, _, err := client.API.NamespacesAPI.
		PutSecrets(client.Ctx, namespace, client.Tenant).
		ApiSecretValue(*sv).
		Execute()
	if err != nil {
		return formatSDKError(err)
	}

	result := map[string]any{
		"namespace": namespace,
		"key":       key,
		"count":     len(secrets),
	}
	return renderer.Render(result, func(w *tabwriter.Writer) error {
		fmt.Fprintf(w, "Secret '%s' set in namespace '%s'.\n", key, namespace)
		return nil
	})
}

func newSecretsDeleteCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "delete <namespace> <key>",
		Short:   "Delete a secret from a namespace.",
		Aliases: []string{"rm"},
		Example: `  kestractl secrets delete my.namespace MY_API_KEY
  kestractl secrets delete my.namespace MY_API_KEY --output json`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			renderer, err := NewRendererFromFlags(cmd.OutOrStdout())
			if err != nil {
				return err
			}
			client, err := newClientFunc()
			if err != nil {
				return err
			}
			return runSecretsDelete(client, args[0], args[1], renderer)
		},
	}
	return cmd
}

func runSecretsDelete(client *Client, namespace, key string, renderer *Renderer) error {
	_, err := client.API.NamespacesAPI.
		DeleteSecret(client.Ctx, namespace, key, client.Tenant).
		Execute()
	if err != nil {
		return formatSDKError(err)
	}

	result := map[string]any{
		"namespace": namespace,
		"key":       key,
		"deleted":   true,
	}
	return renderer.Render(result, func(w *tabwriter.Writer) error {
		fmt.Fprintf(w, "Secret '%s' deleted from namespace '%s'.\n", key, namespace)
		return nil
	})
}

func newSecretsPatchCommand() *cobra.Command {
	var description string

	cmd := &cobra.Command{
		Use:   "patch <namespace> <key>",
		Short: "Update secret metadata (description) in a namespace.",
		Example: `  kestractl secrets patch my.namespace MY_API_KEY --description "Updated description"
  kestractl secrets patch my.namespace MY_API_KEY --output json`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			renderer, err := NewRendererFromFlags(cmd.OutOrStdout())
			if err != nil {
				return err
			}
			client, err := newClientFunc()
			if err != nil {
				return err
			}
			return runSecretsPatch(client, args[0], args[1], description, renderer)
		},
	}

	cmd.Flags().StringVar(&description, "description", "", "New description for the secret")
	return cmd
}

func runSecretsPatch(client *Client, namespace, key, description string, renderer *Renderer) error {
	meta := kestra.NewApiSecretMetaEEWithDefaults()
	meta.SetKey(key)
	meta.SetNamespace(namespace)
	if description != "" {
		meta.SetDescription(description)
	}

	secrets, _, err := client.API.NamespacesAPI.
		PatchSecret(client.Ctx, namespace, key, client.Tenant).
		ApiSecretMetaEE(*meta).
		Execute()
	if err != nil {
		return formatSDKError(err)
	}

	result := map[string]any{
		"namespace": namespace,
		"key":       key,
		"count":     len(secrets),
	}
	return renderer.Render(result, func(w *tabwriter.Writer) error {
		fmt.Fprintf(w, "Secret '%s' in namespace '%s' patched.\n", key, namespace)
		return nil
	})
}
