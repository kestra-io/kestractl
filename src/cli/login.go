package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

const (
	deviceAuthorizationsPath = "/api/v1/device-authorizations"
	maxClientNameLength      = 63
)

type loginOptions struct {
	host        string
	tenant      string
	contextName string
	clientName  string
	headers     []string
	setDefault  bool
	openBrowser func(string) error
	wait        func(context.Context, time.Duration) error
	httpClient  *http.Client
}

type deviceAuthorization struct {
	DeviceCode              string `json:"deviceCode"`
	UserCode                string `json:"userCode"`
	VerificationURI         string `json:"verificationUri"`
	VerificationURIComplete string `json:"verificationUriComplete"`
	ExpiresIn               int64  `json:"expiresIn"`
	Interval                int64  `json:"interval"`
}

type deviceAuthorizationPoll struct {
	Status    string `json:"status"`
	Token     string `json:"token"`
	TokenName string `json:"tokenName"`
	Username  string `json:"username"`
}

func newLoginCommand() *cobra.Command {
	var clientName string
	var setDefault bool
	var noBrowser bool

	cmd := &cobra.Command{
		Use:          "login [context]",
		SilenceUsage: true,
		Short:        "Sign in from the browser and save an API token in a context.",
		Long: `Sign in without copying a secret: kestractl shows a code, you check the same
code in the browser and approve, and the API token created for kestractl is
saved in the context. The token is never displayed.

The context is the one given as argument; without one, the default context
when it points at the same host, otherwise a context named after the host.

Requires Kestra Enterprise Edition with
kestra.security.device-authorization.enabled set to true.`,
		Example: `  kestractl login --host https://kestra.example.com
  kestractl login prod --host https://kestra.example.com --tenant production --default`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts := loginOptions{
				host:       normalizeHost(viper.GetString(FlagHost)),
				clientName: clientName,
				setDefault: setDefault,
			}
			// The default context fills unset flags, and its tenant and headers belong to its own host only.
			if isSetByFlagOrEnv(cmd, FlagTenant) {
				opts.tenant = viper.GetString(FlagTenant)
			}
			if isSetByFlagOrEnv(cmd, FlagHeader) {
				opts.headers = viper.GetStringSlice(FlagHeader)
			}
			if len(args) == 1 {
				opts.contextName = args[0]
			}
			if !noBrowser {
				opts.openBrowser = openInBrowser
			}

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			return runLogin(ctx, opts, NewAuthManagerForFile(resolveConfigFile(cmd)), cmd.OutOrStdout())
		},
	}

	cmd.Flags().StringVar(&clientName, "client-name", defaultClientName(), "Name shown to the user who approves, and proposed as the API token name")
	cmd.Flags().BoolVar(&setDefault, "default", false, "Set the context as default")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "Only print the URL to open, without opening a browser")

	return cmd
}

func runLogin(ctx context.Context, opts loginOptions, manager *AuthManager, out io.Writer) error {
	if opts.host == "" {
		return errors.New("no Kestra host to sign in to: pass --host, set KESTRACTL_HOST, or configure a default context")
	}
	if _, err := url.ParseRequestURI(opts.host); err != nil {
		return fmt.Errorf("the host %q is not a valid URL: %w", opts.host, err)
	}
	if opts.wait == nil {
		opts.wait = sleepContext
	}
	if opts.httpClient == nil {
		opts.httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	contextName, err := loginContextName(manager, opts.contextName, opts.host)
	if err != nil {
		return err
	}
	if existing, err := manager.GetContext(contextName); err == nil && normalizeHost(existing.Host) == opts.host {
		if opts.tenant == "" {
			opts.tenant = existing.Tenant
		}
		if opts.headers == nil {
			opts.headers = existing.Headers
		}
	}
	if opts.tenant == "" {
		opts.tenant = "main"
	}
	headers, err := parseHeaders(opts.headers)
	if err != nil {
		return err
	}

	var started deviceAuthorization
	if err := postDeviceAuthorization(ctx, opts.httpClient, opts.host+deviceAuthorizationsPath, headers, map[string]string{"clientName": truncate(opts.clientName, maxClientNameLength)}, &started); err != nil {
		return err
	}

	fmt.Fprintf(out, "Your code: %s\n", started.UserCode)
	if opts.openBrowser != nil && isWebURL(started.VerificationURIComplete) && opts.openBrowser(started.VerificationURIComplete) == nil {
		fmt.Fprintf(out, "Opened %s\n", started.VerificationURIComplete)
	} else {
		fmt.Fprintf(out, "Open %s\n", started.VerificationURIComplete)
	}
	fmt.Fprintln(out, "Check that the page shows the same code, then approve.")
	fmt.Fprintln(out, "Waiting for the approval...")

	interval := time.Duration(max(started.Interval, 1)) * time.Second
	for {
		if err := opts.wait(ctx, interval); err != nil {
			return errors.New("the sign-in was cancelled")
		}

		var poll deviceAuthorizationPoll
		err := postDeviceAuthorization(ctx, opts.httpClient, opts.host+deviceAuthorizationsPath+"/token", headers, map[string]string{"deviceCode": started.DeviceCode}, &poll)
		var status *deviceStatusError
		if errors.As(err, &status) && http.StatusTooManyRequests == status.code {
			interval += 5 * time.Second
			continue
		}
		if err != nil {
			return err
		}

		switch poll.Status {
		case "PENDING":
		case "APPROVED":
			if poll.Token == "" {
				return errors.New("the sign-in was approved but the server returned no API token")
			}
			return saveLoginContext(manager, AuthContext{
				Name:       contextName,
				Host:       opts.host,
				Tenant:     opts.tenant,
				AuthMethod: "token",
				Token:      poll.Token,
				Headers:    opts.headers,
			}, opts.setDefault, poll, out)
		case "DENIED":
			return errors.New("the sign-in was denied in the browser")
		default:
			return errors.New("the code expired before it was approved; run 'kestractl login' again")
		}
	}
}

func saveLoginContext(manager *AuthManager, authContext AuthContext, setDefault bool, poll deviceAuthorizationPoll, out io.Writer) error {
	if err := manager.AddContext(authContext); err != nil {
		return err
	}
	if setDefault {
		if err := manager.SetDefaultContext(authContext.Name); err != nil {
			return err
		}
	}

	fmt.Fprintf(out, "Signed in as %s. The API token %q is saved in the context '%s'.\n", poll.Username, poll.TokenName, authContext.Name)
	_, defaultName, err := manager.ListContexts()
	if err == nil && defaultName != authContext.Name {
		fmt.Fprintf(out, "Run 'kestractl config use %s' to make it the default context.\n", authContext.Name)
	}
	return nil
}

// loginContextName keeps signing in again to the same host from creating a second context.
func loginContextName(manager *AuthManager, requested string, host string) (string, error) {
	if requested != "" {
		return requested, nil
	}
	contexts, defaultName, err := manager.ListContexts()
	if err != nil {
		return "", err
	}
	if current, ok := contexts[defaultName]; ok && normalizeHost(current.Host) == host {
		return defaultName, nil
	}
	parsed, err := url.Parse(host)
	if err != nil || parsed.Hostname() == "" {
		return "default", nil
	}
	return parsed.Hostname(), nil
}

type deviceStatusError struct {
	code int
	body []byte
}

func (e *deviceStatusError) Error() string {
	return formatErrorBody(e.body, fmt.Sprintf("status %d", e.code)).Error()
}

func postDeviceAuthorization(ctx context.Context, client *http.Client, endpoint string, headers map[string]string, payload any, target any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		req.Header.Set(name, value)
	}

	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return errors.New("the sign-in was cancelled")
		}
		return fmt.Errorf("cannot reach %s: %w", endpoint, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if http.StatusNotFound == resp.StatusCode {
		return errors.New("this Kestra instance does not offer the sign-in from a terminal: it needs Kestra Enterprise Edition with kestra.security.device-authorization.enabled set to true. Create an API token in the UI and run 'kestractl config add' with --token instead")
	}
	if resp.StatusCode >= 400 {
		return &deviceStatusError{code: resp.StatusCode, body: raw}
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("unexpected response from %s: %w", endpoint, err)
	}
	return nil
}

func isSetByFlagOrEnv(cmd *cobra.Command, name string) bool {
	if flag := cmd.Flags().Lookup(name); flag != nil && flag.Changed {
		return true
	}
	return authFieldFromEnv(name)
}

func defaultClientName() string {
	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		return "kestractl"
	}
	return "kestractl on " + hostname
}

func truncate(value string, length int) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) <= length {
		return string(runes)
	}
	return string(runes[:length])
}

func isWebURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && ("https" == parsed.Scheme || "http" == parsed.Scheme) && parsed.Host != ""
}

func openInBrowser(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func sleepContext(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
