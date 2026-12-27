package cli

import (
	"errors"
	"fmt"
	"github.com/spf13/pflag"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var (
	version   = "dev"
	commit    = "none"
	buildDate = "unknown"
)

// envPrefix is the prefix for kestractl's environment variables.
const envPrefix = "KESTRACTL"

// Flag names
const (
	FlagHost     = "host"
	FlagToken    = "token"
	FlagUsername = "username"
	FlagPassword = "password"
	FlagTenant   = "tenant"
	FlagOutput   = "output"
	FlagConfig   = "config"
	FlagVerbose  = "verbose"
	FlagHeader   = "header"
	FlagContext  = "context"
)

// AnnotationOffline can be set in a command's Annotations to indicate that it
// runs entirely offline and does not require a running Kestra instance.
// Commands with this annotation skip config initialization in PersistentPreRunE.
//
// Usage:
//
//	Annotations: map[string]string{AnnotationOffline: "true"}
const AnnotationOffline = "offline"

// GlobalFlags holds flags that are available to all commands
type GlobalFlags struct {
	Host     string
	Token    string
	Username string
	Password string
	Tenant   string
	Output   string
	Headers  []string
}

var globalFlags GlobalFlags

// NewRootCommand builds the root CLI command.
func NewRootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "kestractl",
		Short: "kestractl - Manage flows, namespaces, and executions",
		Long: `kestractl is a command-line tool for managing Kestra workflows.

It provides commands to manage flows, namespaces, and executions,
with support for multiple authentication contexts and output formats.

Compatibility:
  This build is compatible with Kestra 1.x and 2.x. It targets 2.x, and
  works against a 1.x server on a best-effort basis: commands that rely
  on a feature only Kestra 2.0 introduced report that explicitly instead
  of appearing to succeed against an older server.`,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			// Cobra checks required flags and flag groups after this hook, so check them and --output here first.
			// Any later error is a runtime failure, which should not print the usage.
			if err := cmd.ValidateRequiredFlags(); err != nil {
				return err
			}
			if err := cmd.ValidateFlagGroups(); err != nil {
				return err
			}
			if err := validateOutputFormat(); err != nil {
				return err
			}
			cmd.SilenceUsage = true

			if cmd.Annotations[AnnotationOffline] == "true" {
				return nil
			}
			if err := initializeConfig(cmd); err != nil {
				return err
			}
			initializeTelemetry()
			// Non-blocking: any remote lookup runs alongside the command and is
			// collected by awaitNewVersionCheck once the command is done.
			startNewVersionCheck(cmd.ErrOrStderr())
			if verbose, _ := cmd.Flags().GetBool(FlagVerbose); verbose == true {
				// Diagnostics go to stderr so rendered output — `-o json` above
				// all — stays parsable when -v is on.
				diag := cmd.ErrOrStderr()
				if viper.ConfigFileUsed() != "" {
					fmt.Fprintf(diag, "config location: %s\n", viper.ConfigFileUsed())
				}
				fmt.Fprintf(diag, "resolved params: \n")
				cmd.Flags().VisitAll(func(flag *pflag.Flag) {
					v := flag.Value.String()
					// Mask any credential-bearing flag, not just the global
					// token/password ones (e.g. users --user-password).
					name := strings.ToLower(flag.Name)
					switch {
					case flag.Name == FlagHeader:
						// A user-supplied header can carry a credential too, so
						// mask per entry by header name (issue #119).
						if headers, err := cmd.Flags().GetStringArray(FlagHeader); err == nil {
							v = maskHeaderFlagValues(headers)
						}
					case v != "" && (strings.Contains(name, "token") || strings.Contains(name, "password")):
						v = "XXX"
					}
					fmt.Fprintf(diag, "\t%s: %s\n", flag.Name, v)
				})
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}

	// Add persistent flags available to all subcommands
	root.PersistentFlags().StringVar(&globalFlags.Host, FlagHost, "", "Kestra host URL")
	root.PersistentFlags().StringVarP(&globalFlags.Token, FlagToken, "t", "", "API token")
	root.PersistentFlags().StringVarP(&globalFlags.Username, FlagUsername, "", "", "basic auth username")
	root.PersistentFlags().StringVarP(&globalFlags.Password, FlagPassword, "", "", "basic auth password")
	root.PersistentFlags().StringVar(&globalFlags.Tenant, FlagTenant, "", "Tenant name")
	root.PersistentFlags().StringVarP(&globalFlags.Output, FlagOutput, "o", "table", "Output format (table or json)")
	root.PersistentFlags().String(FlagConfig, "", "config file (default is $HOME/.kestractl/config.yaml)")
	root.PersistentFlags().BoolP(FlagVerbose, "v", false, "print HTTP requests/responses to stderr; Authorization, cookie and other credential-bearing headers are masked, bodies are printed as-is")
	root.PersistentFlags().StringArray(FlagHeader, nil, "Extra HTTP header to include in all requests (format: 'Key:Value', repeatable)")
	root.PersistentFlags().String(FlagContext, "", "saved context to use for this command instead of the default one (env: KESTRACTL_CONTEXT)")

	root.AddCommand(newVersionCommand())
	root.AddCommand(newConfigCommand())
	root.AddCommand(newFlowsCommand())
	root.AddCommand(newNamespacesCommand())
	root.AddCommand(newTenantsCommand())
	root.AddCommand(newNamespaceFilesCommand())
	root.AddCommand(newKVCommand())
	root.AddCommand(newExecutionsCommand())
	root.AddCommand(newLogsCommand())
	root.AddCommand(newWorkersCommand())
	root.AddCommand(newPluginsCommand())
	root.AddCommand(newUsersCommand())
	root.AddCommand(newGroupsCommand())
	root.AddCommand(newRolesCommand())
	root.AddCommand(newPoliciesCommand())
	root.AddCommand(newServiceAccountsCommand())
	root.AddCommand(newInvitationsCommand())
	root.AddCommand(newBindingsCommand())
	root.AddCommand(newTriggersCommand())
	root.AddCommand(newTestSuitesCommand())
	root.AddCommand(newServerCommand())
	root.AddCommand(newSecretsCommand())
	root.AddCommand(newAppsCommand())
	root.AddCommand(newDashboardsCommand())
	root.AddCommand(newAssetsCommand())
	root.AddCommand(newBlueprintsCommand())
	root.AddCommand(newMcpServersCommand())
	root.AddCommand(newReusableInputsCommand())

	return root
}

// resolveConfigFile returns the config file that config-mutating commands
// (config add/use/remove) should read and write, honoring --config the same
// way initializeConfig resolves it for reads (issue #179: these commands
// used to hardcode $HOME/.kestractl/config.yaml, ignoring the flag).
func resolveConfigFile(cmd *cobra.Command) string {
	if cfgFile := cmd.Flag(FlagConfig).Value.String(); cfgFile != "" {
		return cfgFile
	}

	if used := viper.ConfigFileUsed(); used != "" {
		return used
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".kestractl", "config.yaml")
	}
	return filepath.Join(home, ".kestractl", "config.yaml")
}

// initializeConfig sets up Viper to handle configuration from multiple sources.
func initializeConfig(cmd *cobra.Command) error {
	// 1. Set up Viper to use environment variables
	viper.SetEnvPrefix(envPrefix)
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))
	viper.AutomaticEnv()

	// 2. Handle the configuration file
	cfgFile := cmd.Flag(FlagConfig).Value.String()
	if cfgFile != "" {
		// Use config file from the flag
		viper.SetConfigFile(cfgFile)
	} else {
		// Search for a config file in default locations
		home, err := os.UserHomeDir()
		if err != nil {
			// If we can't get home dir, only search current directory
			viper.AddConfigPath(".")
		} else {
			viper.AddConfigPath(home + "/.kestractl")
			viper.AddConfigPath(".")
		}
		viper.SetConfigName("config")
		viper.SetConfigType("yaml")
	}

	// 3. Read the configuration file
	// It's okay if the config file doesn't exist
	if err := viper.ReadInConfig(); err != nil {
		var configFileNotFoundError viper.ConfigFileNotFoundError
		if !errors.As(err, &configFileNotFoundError) {
			return fmt.Errorf("error reading config file: %w", err)
		}
	}

	// 4. Bind Cobra flags to Viper
	// This ensures flags have the highest priority
	if err := viper.BindPFlags(cmd.Flags()); err != nil {
		return err
	}

	// 4b. Record which auth flags the user set explicitly. Viper flattens every
	// auth field independently below, which loses track of the source; without
	// this, a config-file token would outrank --username/--password (issue #120).
	explicitAuthFlags = map[string]bool{}
	for _, name := range []string{FlagToken, FlagUsername, FlagPassword} {
		f := cmd.Flags().Lookup(name)
		if f == nil {
			f = cmd.Root().PersistentFlags().Lookup(name)
		}
		if f != nil && f.Changed && strings.TrimSpace(f.Value.String()) != "" {
			explicitAuthFlags[name] = true
		}
	}

	// 5. Read from the selected context if config file was loaded
	// Map nested context values to top-level for Viper
	if viper.ConfigFileUsed() != "" {
		selectedContext := selectedContextName()
		if selectedContext != "" {
			// Set defaults from the context (lowest priority)
			if !viper.IsSet(FlagHost) {
				viper.SetDefault(FlagHost, viper.GetString("contexts."+selectedContext+".host"))
			}
			if !viper.IsSet(FlagTenant) {
				viper.SetDefault(FlagTenant, viper.GetString("contexts."+selectedContext+".tenant"))
			}
			if !viper.IsSet(FlagToken) {
				viper.SetDefault(FlagToken, viper.GetString("contexts."+selectedContext+".token"))
			}
			if !viper.IsSet(FlagUsername) {
				viper.SetDefault(FlagUsername, viper.GetString("contexts."+selectedContext+".username"))
			}
			if !viper.IsSet(FlagPassword) {
				viper.SetDefault(FlagPassword, viper.GetString("contexts."+selectedContext+".password"))
			}
			if !viper.IsSet(FlagHeader) {
				viper.SetDefault(FlagHeader, viper.GetStringSlice("contexts."+selectedContext+".headers"))
			}
		}
	}

	// 6. Sync Viper values back to globalFlags for backward compatibility
	globalFlags.Host = viper.GetString(FlagHost)
	globalFlags.Token = viper.GetString(FlagToken)
	globalFlags.Username = viper.GetString(FlagUsername)
	globalFlags.Password = viper.GetString(FlagPassword)
	globalFlags.Tenant = viper.GetString(FlagTenant)
	globalFlags.Output = viper.GetString(FlagOutput)
	// cmd.Flags() excludes root's own persistent flags, so BindPFlags misses FlagHeader.
	// Read directly from the persistent flagset when explicitly set by the user.
	if f := cmd.Root().PersistentFlags().Lookup(FlagHeader); f != nil && f.Changed {
		globalFlags.Headers, _ = cmd.Root().PersistentFlags().GetStringArray(FlagHeader)
	} else if env, ok := viper.Get(FlagHeader).(string); ok {
		globalFlags.Headers = splitHeaderValue(env)
	} else {
		globalFlags.Headers = viper.GetStringSlice(FlagHeader)
	}

	return nil
}

// splitHeaderValue splits KESTRACTL_HEADER. Whitespace separates several
// headers ("A:1 B:2"), but one header may hold spaces too ("A: 1"), so the value
// is split only when every part is a complete "Name:value" header.
func splitHeaderValue(value string) []string {
	parts := strings.Fields(value)
	for _, part := range parts {
		if name, v, found := strings.Cut(part, ":"); !found || name == "" || v == "" {
			return []string{value}
		}
	}
	return parts
}

// Execute runs the CLI.
func Execute() error {
	root := NewRootCommand()
	start := time.Now()

	executedCommand, err := root.ExecuteC()

	awaitNewVersionCheck()

	commandPath := root.CommandPath()
	if executedCommand != nil {
		commandPath = executedCommand.CommandPath()
	}

	activeTelemetry.CaptureCommand(commandPath, err, time.Since(start))
	activeTelemetry.Close()
	activeTelemetry = noopTelemetry{}

	return err
}

func newVersionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Show CLI version information",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Printf("kestractl v%s\n", version)
			if commit != "none" {
				fmt.Printf("commit: %s\n", commit)
			}
			if buildDate != "unknown" {
				fmt.Printf("built: %s\n", buildDate)
			}
		},
	}
}

// maskHeaderFlagValues renders the --header flag for the verbose diagnostics,
// masking the value of any entry whose header name looks credential-bearing.
// The name is kept: knowing which header was sent is the point of -v.
func maskHeaderFlagValues(headers []string) string {
	masked := make([]string, 0, len(headers))
	for _, h := range headers {
		name, value, found := strings.Cut(h, ":")
		if !found {
			masked = append(masked, h)
			continue
		}
		if isSensitiveHeader(strings.TrimSpace(name)) {
			value = redactedHeaderValue
		}
		masked = append(masked, name+":"+value)
	}
	return "[" + strings.Join(masked, ",") + "]"
}
