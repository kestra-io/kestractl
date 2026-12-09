package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

const (
	deviceAuthorizationsPath = "/api/v1/device-authorizations"
	maxClientNameLength      = 63
	defaultLoginLifetime     = 10 * time.Minute
)

const notOfferedMessage = "this Kestra instance does not offer the sign-in from a terminal: it needs Kestra Enterprise Edition with kestra.security.device-authorization.enabled set to true. Create an API token in the UI and run 'kestractl config add' with --token instead"

type loginOptions struct {
	host        string
	hostIsSet   bool
	tenant      string
	contextName string
	clientName  string
	headers     []string
	setDefault  bool
	openBrowser func(string) error
	wait        func(context.Context, time.Duration) error
	httpClient  *http.Client
	now         func() time.Time
	json        bool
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

The context is the one given as argument or with --context, signed in to its
own host. Without one, a saved context that points at the same host, the
default one first, otherwise a new context named after the host and port.

Requires Kestra Enterprise Edition with
kestra.security.device-authorization.enabled set to true.`,
		Example: `  kestractl login --host https://kestra.example.com
  kestractl login prod --host https://kestra.example.com --tenant production --default`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateOutputFormat(); err != nil {
				return err
			}
			contextName, err := loginTargetName(args, viper.GetString(FlagContext))
			if err != nil {
				return err
			}
			opts := loginOptions{
				host:        normalizeHost(viper.GetString(FlagHost)),
				hostIsSet:   isSetByFlagOrEnv(cmd, FlagHost),
				contextName: contextName,
				clientName:  clientName,
				setDefault:  setDefault,
				json:        OutputJSON == globalFlags.Output,
			}
			// The default context fills unset flags, and its tenant and headers belong to its own host only.
			if isSetByFlagOrEnv(cmd, FlagTenant) {
				opts.tenant = viper.GetString(FlagTenant)
			}
			if isSetByFlagOrEnv(cmd, FlagHeader) {
				opts.headers = viper.GetStringSlice(FlagHeader)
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
	progress := out
	if opts.json {
		progress = os.Stderr
	}
	if opts.wait == nil {
		opts.wait = sleepContext
	}
	if opts.now == nil {
		opts.now = time.Now
	}
	if opts.httpClient == nil {
		opts.httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	// A redirect would turn the POST into a GET, or resend the device code and the headers to another host.
	client := *opts.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	contextName, host, existing, err := loginTarget(manager, opts)
	if err != nil {
		return err
	}
	if existing != nil {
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
	if isPlainHTTPToRemoteHost(host) {
		fmt.Fprintf(progress, "Warning: %s is not served over https, so the API token will cross the network unencrypted.\n", host)
	}

	var started deviceAuthorization
	err = postDeviceAuthorization(ctx, &client, host+deviceAuthorizationsPath, headers, map[string]string{"clientName": truncate(opts.clientName, maxClientNameLength)}, &started)
	var status *deviceStatusError
	if errors.As(err, &status) && (http.StatusNotFound == status.code || http.StatusUnauthorized == status.code) {
		return errors.New(notOfferedMessage)
	}
	if err != nil {
		return err
	}
	verificationURL := started.VerificationURIComplete
	if !isWebURL(verificationURL) {
		verificationURL = started.VerificationURI
	}
	if verificationURL == "" {
		return errors.New("the server returned no page to approve the sign-in on")
	}

	fmt.Fprintf(progress, "Your code: %s\n", printable(started.UserCode))
	if opts.openBrowser != nil && isWebURL(verificationURL) && opts.openBrowser(verificationURL) == nil {
		fmt.Fprintf(progress, "Opened %s\n", printable(verificationURL))
	} else {
		fmt.Fprintf(progress, "Open %s\n", printable(verificationURL))
	}
	fmt.Fprintln(progress, "Check that the page shows the same code, then approve.")
	fmt.Fprintln(progress, "Waiting for the approval...")

	lifetime := time.Duration(started.ExpiresIn) * time.Second
	if lifetime <= 0 {
		lifetime = defaultLoginLifetime
	}
	deadline := opts.now().Add(lifetime)
	interval := time.Duration(max(started.Interval, 1)) * time.Second
	var lastErr error
	for {
		if !opts.now().Before(deadline) {
			if lastErr != nil {
				return fmt.Errorf("the code expired before the sign-in could be completed, last error: %w", lastErr)
			}
			return errors.New("the code expired before it was approved; run 'kestractl login' again")
		}
		if err := opts.wait(ctx, interval); err != nil {
			return errors.New("the sign-in was cancelled")
		}

		var poll deviceAuthorizationPoll
		err := postDeviceAuthorization(ctx, &client, host+deviceAuthorizationsPath+"/token", headers, map[string]string{"deviceCode": started.DeviceCode}, &poll)
		if ctx.Err() != nil {
			return errors.New("the sign-in was cancelled")
		}
		var status *deviceStatusError
		if errors.As(err, &status) && http.StatusTooManyRequests == status.code {
			interval = max(interval+5*time.Second, status.retryAfter)
			lastErr = err
			continue
		}
		var transient *transientError
		if errors.As(err, &transient) || (errors.As(err, &status) && status.code >= 500) {
			lastErr = err
			continue
		}
		if err != nil {
			return err
		}

		switch poll.Status {
		case "PENDING":
			lastErr = nil
		case "APPROVED":
			if poll.Token == "" {
				return errors.New("the sign-in was approved but the server returned no API token")
			}
			return saveLoginContext(manager, AuthContext{
				Name:       contextName,
				Host:       host,
				Tenant:     opts.tenant,
				AuthMethod: "token",
				Token:      poll.Token,
				Headers:    opts.headers,
			}, opts.setDefault, poll, opts.json, out)
		case "DENIED":
			return errors.New("the sign-in was denied in the browser")
		case "EXPIRED":
			return errors.New("the code expired before it was approved; run 'kestractl login' again")
		default:
			return fmt.Errorf("the server answered the sign-in with the unexpected status %q", printable(poll.Status))
		}
	}
}

func saveLoginContext(manager *AuthManager, authContext AuthContext, setDefault bool, poll deviceAuthorizationPoll, asJSON bool, out io.Writer) error {
	defaultName, err := manager.SaveContext(authContext, setDefault)
	if err != nil {
		return err
	}

	if asJSON {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(map[string]any{
			"context":   authContext.Name,
			"host":      authContext.Host,
			"tenant":    authContext.Tenant,
			"username":  poll.Username,
			"tokenName": poll.TokenName,
			"default":   defaultName == authContext.Name,
		})
	}
	fmt.Fprintf(out, "Signed in as %s. The API token %q is saved in the context '%s'.\n", printable(poll.Username), printable(poll.TokenName), authContext.Name)
	if defaultName != authContext.Name {
		fmt.Fprintf(out, "Run 'kestractl config use %s' to make it the default context.\n", authContext.Name)
	}
	return nil
}

// loginTargetName rejects a positional context that contradicts --context or KESTRACTL_CONTEXT.
func loginTargetName(args []string, selected string) (string, error) {
	if len(args) == 0 {
		return selected, nil
	}
	if selected != "" && selected != args[0] {
		return "", fmt.Errorf("the context to sign in to is given twice: '%s' as argument and '%s' with --context or KESTRACTL_CONTEXT", args[0], selected)
	}
	return args[0], nil
}

// loginTarget picks the context to save and the host to sign in to: a named context keeps its own host,
// and signing in again to a host refreshes the context that already points at it.
func loginTarget(manager *AuthManager, opts loginOptions) (string, string, *AuthContext, error) {
	contexts, defaultName, err := manager.ListContexts()
	if err != nil {
		return "", "", nil, err
	}
	host := opts.host
	name := opts.contextName
	if name != "" {
		if existing, ok := contexts[name]; ok {
			existingHost := normalizeHost(existing.Host)
			if opts.hostIsSet && host != existingHost {
				return "", "", nil, fmt.Errorf("the context '%s' points at %s, not %s: pass another context name, or remove it first with 'kestractl config remove %s'", name, existingHost, host, name)
			}
			host = existingHost
		}
	}
	if host == "" {
		return "", "", nil, errors.New("no Kestra host to sign in to: pass --host, set KESTRACTL_HOST, or configure a default context")
	}
	if !isWebURL(host) {
		return "", "", nil, fmt.Errorf("the host %q is not a valid URL: it needs an http:// or https:// scheme and a host name", host)
	}
	if name == "" {
		name = contextNameForHost(contexts, defaultName, host)
	}
	if existing, ok := contexts[name]; ok && normalizeHost(existing.Host) == host {
		return name, host, &existing, nil
	}
	return name, host, nil, nil
}

func contextNameForHost(contexts map[string]AuthContext, defaultName string, host string) string {
	if current, ok := contexts[defaultName]; ok && normalizeHost(current.Host) == host {
		return defaultName
	}
	for _, name := range slices.Sorted(maps.Keys(contexts)) {
		if normalizeHost(contexts[name].Host) == host {
			return name
		}
	}
	parsed, err := url.Parse(host)
	if err != nil || parsed.Hostname() == "" {
		return "default"
	}
	if parsed.Port() != "" {
		return parsed.Hostname() + "-" + parsed.Port()
	}
	return parsed.Hostname()
}

type deviceStatusError struct {
	code       int
	body       []byte
	retryAfter time.Duration
}

func (e *deviceStatusError) Error() string {
	return formatErrorBody(e.body, fmt.Sprintf("status %d", e.code)).Error()
}

type transientError struct{ err error }

func (e *transientError) Error() string { return e.err.Error() }
func (e *transientError) Unwrap() error { return e.err }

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
		return &transientError{fmt.Errorf("cannot reach %s: %w", endpoint, err)}
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return &transientError{err}
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("%s redirects to %q: pass the URL Kestra is served on with --host", endpoint, printable(resp.Header.Get("Location")))
	}
	if resp.StatusCode >= 400 {
		retryAfter, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return &deviceStatusError{code: resp.StatusCode, body: raw, retryAfter: time.Duration(max(retryAfter, 0)) * time.Second}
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

func isPlainHTTPToRemoteHost(host string) bool {
	parsed, err := url.Parse(host)
	if err != nil || "http" != parsed.Scheme {
		return false
	}
	name := parsed.Hostname()
	return "localhost" != name && !strings.HasPrefix(name, "127.") && "::1" != name
}

// printable keeps a value sent by the server from moving the cursor or rewriting the terminal.
func printable(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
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
