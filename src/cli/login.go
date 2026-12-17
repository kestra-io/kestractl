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
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

const (
	deviceAuthorizationsPath = "/api/v1/device-authorizations"
	maxClientNameLength      = 63
	defaultLoginLifetime     = 10 * time.Minute
	maxPollInterval          = time.Minute
)

const notOfferedMessage = "this Kestra instance does not offer the sign-in from a terminal: it needs Kestra Enterprise Edition with kestra.security.device-authorization.enabled set to true. Create an API token in the UI and run 'kestractl config add' with --token instead"

const unauthorizedMessage = "the sign-in request was refused with status 401. If a proxy in front of Kestra asks for credentials, pass them with --header. Otherwise " + notOfferedMessage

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
	now         func() time.Time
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

The context is the one given as argument or with --context. A saved context
keeps its host and tenant; a new one needs --host. Without a name, a saved
context on the same host, and on the same tenant when --tenant is given, is
refreshed, the default one first. Otherwise a new context is named host-port,
or host-port-tenant when host-port is already taken. The token a refresh
replaces stays valid until it is revoked in the UI.

Requires Kestra Enterprise Edition with
kestra.security.device-authorization.enabled set to true.`,
		Example: `  kestractl login --host https://kestra.example.com
  kestractl login prod --host https://kestra.example.com --tenant production --default`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			renderer, err := NewRendererFromFlags(cmd.OutOrStdout())
			if err != nil {
				return err
			}
			renderer.WithErrWriter(cmd.ErrOrStderr())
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
			return runLogin(ctx, opts, NewAuthManagerForFile(resolveConfigFile(cmd)), renderer)
		},
	}

	cmd.Flags().StringVar(&clientName, "client-name", defaultClientName(), "Name shown to the user who approves, and proposed as the API token name")
	cmd.Flags().BoolVar(&setDefault, "default", false, "Set the context as default")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "Only print the URL to open, without opening a browser")

	return cmd
}

func runLogin(ctx context.Context, opts loginOptions, manager *AuthManager, renderer *Renderer) error {
	progress := renderer.ErrWriter()
	if opts.wait == nil {
		opts.wait = sleepContext
	}
	if opts.now == nil {
		opts.now = time.Now
	}
	client := http.Client{
		Timeout: 30 * time.Second,
		// A redirect would turn the POST into a GET, or resend the device code and the headers to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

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
	if errors.As(err, &status) && http.StatusNotFound == status.code {
		return errors.New(notOfferedMessage)
	}
	if errors.As(err, &status) && http.StatusUnauthorized == status.code {
		return errors.New(unauthorizedMessage)
	}
	if err != nil && strings.Contains(err.Error(), "'kestra.url'") {
		return fmt.Errorf("%w. The Kestra administrator has to set kestra.url: the sign-in needs it to build the link to approve", err)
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

	sameOrigin := sameOrigin(verificationURL, host)
	if !sameOrigin {
		fmt.Fprintf(progress, "Warning: the page to approve is not on %s. Check that %s is your Kestra before you sign in there.\n", host, printable(verificationURL))
	}

	fmt.Fprintf(progress, "Your code: %s\n", printable(started.UserCode))
	if sameOrigin && opts.openBrowser != nil && opts.openBrowser(verificationURL) == nil {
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
	interval := time.Duration(min(max(started.Interval, 1), int64(maxPollInterval/time.Second))) * time.Second
	var lastErr error
	for {
		if !opts.now().Before(deadline) {
			if lastErr != nil {
				return fmt.Errorf("the code expired before the sign-in could be completed, last error: %w", lastErr)
			}
			return errors.New("the code expired before it was approved; run 'kestractl login' again")
		}
		if err := opts.wait(ctx, min(interval, deadline.Sub(opts.now()))); err != nil {
			return errors.New("the sign-in was cancelled")
		}

		var poll deviceAuthorizationPoll
		err := postDeviceAuthorization(ctx, &client, host+deviceAuthorizationsPath+"/token", headers, map[string]string{"deviceCode": started.DeviceCode}, &poll)
		if ctx.Err() != nil {
			return errors.New("the sign-in was cancelled")
		}
		var status *deviceStatusError
		if errors.As(err, &status) && http.StatusTooManyRequests == status.code {
			interval = min(max(interval+5*time.Second, status.retryAfter), maxPollInterval)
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
			}, opts.setDefault, existing != nil && existing.Token != "", poll, renderer)
		case "DENIED":
			return errors.New("the sign-in was denied in the browser")
		case "EXPIRED":
			return errors.New("the code expired before it was approved; run 'kestractl login' again")
		default:
			return fmt.Errorf("the server answered the sign-in with the unexpected status %q", printable(poll.Status))
		}
	}
}

func saveLoginContext(manager *AuthManager, authContext AuthContext, setDefault bool, replacesToken bool, poll deviceAuthorizationPoll, renderer *Renderer) error {
	defaultName, err := manager.SaveContext(authContext, setDefault)
	if err != nil {
		return err
	}

	if replacesToken {
		fmt.Fprintf(renderer.ErrWriter(), "The API token previously saved in the context '%s' is still valid: revoke it in the UI if nothing else uses it.\n", authContext.Name)
	}
	result := loginResult{
		Context:   authContext.Name,
		Host:      authContext.Host,
		Tenant:    authContext.Tenant,
		Username:  printable(poll.Username),
		TokenName: printable(poll.TokenName),
		Default:   defaultName == authContext.Name,
	}
	return renderer.Render(result, func(w *tabwriter.Writer) error {
		fmt.Fprintf(w, "Signed in as %s on the tenant '%s'. The API token %q is saved in the context '%s'.\n", result.Username, result.Tenant, result.TokenName, result.Context)
		if !result.Default {
			fmt.Fprintf(w, "Run 'kestractl config use %s' to make it the default context.\n", result.Context)
		}
		return nil
	})
}

type loginResult struct {
	Context   string `json:"context"`
	Host      string `json:"host"`
	Tenant    string `json:"tenant"`
	Username  string `json:"username"`
	TokenName string `json:"tokenName"`
	Default   bool   `json:"default"`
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
		if saved, existing, ok := findContext(contexts, name); ok {
			name = saved
			existingHost := normalizeHost(existing.Host)
			if opts.hostIsSet && !sameHost(host, existingHost) {
				return "", "", nil, fmt.Errorf("the context '%s' points at %s, not %s: pass another context name, or remove it first with 'kestractl config remove %s'", name, existingHost, host, name)
			}
			if opts.tenant != "" && opts.tenant != existing.Tenant {
				return "", "", nil, fmt.Errorf("the context '%s' is on the tenant '%s', not '%s': pass another context name, or remove it first with 'kestractl config remove %s'", name, existing.Tenant, opts.tenant, name)
			}
			host = existingHost
		} else if !opts.hostIsSet {
			return "", "", nil, fmt.Errorf("the context '%s' does not exist yet: pass --host with the Kestra instance to sign in to", name)
		}
	}
	if host == "" {
		return "", "", nil, errors.New("no Kestra host to sign in to: pass --host, set KESTRACTL_HOST, or configure a default context")
	}
	if !isWebURL(host) {
		return "", "", nil, fmt.Errorf("the host %q is not a valid URL: it needs an http:// or https:// scheme and a host name", host)
	}
	if name == "" {
		name = contextNameForHost(contexts, defaultName, host, opts.tenant)
	}
	if existing, ok := contexts[name]; ok && sameHost(existing.Host, host) {
		return name, host, &existing, nil
	}
	return name, host, nil, nil
}

// findContext matches a context name regardless of case, as the rest of the CLI does, and returns the saved spelling.
func findContext(contexts map[string]AuthContext, name string) (string, AuthContext, bool) {
	for _, saved := range slices.Sorted(maps.Keys(contexts)) {
		if strings.EqualFold(saved, name) {
			return saved, contexts[saved], true
		}
	}
	return "", AuthContext{}, false
}

func sameHost(a string, b string) bool {
	return strings.EqualFold(normalizeHost(a), normalizeHost(b))
}

// contextNameForHost returns the context already signed in to the host, on the tenant when one is given,
// otherwise the first free name among host-port, host-port-tenant and a numbered suffix.
func contextNameForHost(contexts map[string]AuthContext, defaultName string, host string, tenant string) string {
	matches := func(context AuthContext) bool {
		return sameHost(context.Host, host) && ("" == tenant || context.Tenant == tenant)
	}
	if current, ok := contexts[defaultName]; ok && matches(current) {
		return defaultName
	}
	for _, name := range slices.Sorted(maps.Keys(contexts)) {
		if matches(contexts[name]) {
			return name
		}
	}

	base := "default"
	if parsed, err := url.Parse(host); err == nil && parsed.Hostname() != "" {
		base = parsed.Hostname()
		if parsed.Port() != "" {
			base += "-" + parsed.Port()
		}
	}
	candidates := []string{base}
	if tenant != "" {
		candidates = append(candidates, base+"-"+tenant)
	}
	for _, name := range candidates {
		if _, _, taken := findContext(contexts, name); !taken {
			return name
		}
	}
	for i := 2; ; i++ {
		name := candidates[len(candidates)-1] + "-" + strconv.Itoa(i)
		if _, _, taken := findContext(contexts, name); !taken {
			return name
		}
	}
}

type deviceStatusError struct {
	code       int
	body       []byte
	retryAfter time.Duration
}

func (e *deviceStatusError) Error() string {
	return printable(formatErrorBody(e.body, fmt.Sprintf("status %d", e.code)).Error())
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
		retryAfter = min(max(retryAfter, 0), int(maxPollInterval/time.Second))
		return &deviceStatusError{code: resp.StatusCode, body: raw, retryAfter: time.Duration(retryAfter) * time.Second}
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

func sameOrigin(target string, host string) bool {
	a, errA := url.Parse(target)
	b, errB := url.Parse(host)
	return errA == nil && errB == nil && strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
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
