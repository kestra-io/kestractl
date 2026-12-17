package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// deviceServer answers the start of a device authorization, then each poll with the next status.
func deviceServer(t *testing.T, statuses ...string) (*httptest.Server, *[]*http.Request) {
	t.Helper()
	var requests []*http.Request
	polls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/device-authorizations":
			page := "http://" + r.Host + "/ui/device"
			_, _ = w.Write([]byte(`{"deviceCode":"secret-device-code","userCode":"WGVZ-KJDD","verificationUri":"` + page + `",` +
				`"verificationUriComplete":"` + page + `?code=WGVZ-KJDD","expiresIn":600,"interval":5}`))
		case "/api/v1/device-authorizations/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["deviceCode"] != "secret-device-code" {
				t.Errorf("expected the device code in the poll, got %q", body["deviceCode"])
			}
			status := statuses[min(polls, len(statuses)-1)]
			polls++
			if status == "429" {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			if status == "drop" {
				conn, _, _ := w.(http.Hijacker).Hijack()
				_ = conn.Close()
				return
			}
			if status == "503" {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if status == "APPROVED" {
				_, _ = w.Write([]byte(`{"status":"APPROVED","token":"the-api-token","tokenName":"kestractl-on-laptop","username":"jane"}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"` + status + `"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func textRenderer(out *bytes.Buffer) *Renderer {
	renderer, _ := NewRenderer(OutputTable, out)
	return renderer.WithErrWriter(out)
}

func loginTestOptions(host string) (loginOptions, *[]time.Duration, *[]string) {
	var waits []time.Duration
	var opened []string
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return loginOptions{
		host:        host,
		hostIsSet:   true,
		clientName:  "kestractl on laptop",
		openBrowser: func(target string) error { opened = append(opened, target); return nil },
		now:         func() time.Time { return clock },
		wait: func(_ context.Context, duration time.Duration) error {
			waits = append(waits, duration)
			clock = clock.Add(duration)
			return nil
		},
	}, &waits, &opened
}

func TestRunLoginShouldSaveTheTokenInAContextWhenApproved(t *testing.T) {
	server, _ := deviceServer(t, "PENDING", "429", "APPROVED")
	manager := NewAuthManager(t.TempDir())
	opts, waits, opened := loginTestOptions(server.URL)
	opts.contextName = "prod"
	opts.tenant = "production"
	opts.headers = []string{"X-Proxy:abc"}

	var out bytes.Buffer
	if err := runLogin(context.Background(), opts, manager, textRenderer(&out)); err != nil {
		t.Fatalf("runLogin returned error: %v", err)
	}

	saved, err := manager.GetContext("prod")
	if err != nil {
		t.Fatalf("GetContext returned error: %v", err)
	}
	if saved.Token != "the-api-token" || saved.AuthMethod != "token" || saved.Host != server.URL || saved.Tenant != "production" {
		t.Fatalf("unexpected saved context: %+v", saved)
	}
	if strings.Contains(out.String(), "the-api-token") {
		t.Fatalf("the token must never be printed, got:\n%s", out.String())
	}
	page := server.URL + "/ui/device?code=WGVZ-KJDD"
	if !strings.Contains(out.String(), "Your code: WGVZ-KJDD") || !strings.Contains(out.String(), "Opened "+page) {
		t.Fatalf("expected the user code and the opened page to be printed, got:\n%s", out.String())
	}
	if len(*opened) != 1 || (*opened)[0] != page {
		t.Fatalf("expected the verification URL to be opened once, got %v", *opened)
	}
	want := []time.Duration{5 * time.Second, 5 * time.Second, 10 * time.Second}
	if len(*waits) != len(want) || (*waits)[0] != want[0] || (*waits)[1] != want[1] || (*waits)[2] != want[2] {
		t.Fatalf("expected waits %v (slower after a 429), got %v", want, *waits)
	}
}

func TestRunLoginShouldSendTheHeadersWithoutAuthorization(t *testing.T) {
	server, requests := deviceServer(t, "APPROVED")
	opts, _, _ := loginTestOptions(server.URL)
	opts.headers = []string{"X-Proxy:abc"}

	if err := runLogin(context.Background(), opts, NewAuthManager(t.TempDir()), textRenderer(&bytes.Buffer{})); err != nil {
		t.Fatalf("runLogin returned error: %v", err)
	}
	for _, r := range *requests {
		if r.Header.Get("X-Proxy") != "abc" {
			t.Errorf("expected the extra header on %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "" {
			t.Errorf("the sign-in must not send a previous credential, got one on %s", r.URL.Path)
		}
	}
}

func TestRunLoginShouldFailWhenDenied(t *testing.T) {
	server, _ := deviceServer(t, "DENIED")
	manager := NewAuthManager(t.TempDir())
	opts, _, _ := loginTestOptions(server.URL)

	err := runLogin(context.Background(), opts, manager, textRenderer(&bytes.Buffer{}))
	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("expected a denied error, got: %v", err)
	}
	if contexts, _, _ := manager.ListContexts(); len(contexts) != 0 {
		t.Fatalf("no context must be saved when denied, got %v", contexts)
	}
}

func TestRunLoginShouldFailWhenTheCodeExpired(t *testing.T) {
	server, _ := deviceServer(t, "PENDING", "EXPIRED")
	opts, _, _ := loginTestOptions(server.URL)

	err := runLogin(context.Background(), opts, NewAuthManager(t.TempDir()), textRenderer(&bytes.Buffer{}))
	if err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expected an expired error, got: %v", err)
	}
}

func TestRunLoginShouldExplainWhenTheInstanceDoesNotOfferIt(t *testing.T) {
	// 404 when the feature is off on Enterprise Edition, 401 on the open source edition, where the route does not exist behind basic auth.
	for _, code := range []int{http.StatusNotFound, http.StatusUnauthorized} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
		t.Cleanup(server.Close)
		opts, _, _ := loginTestOptions(server.URL)

		err := runLogin(context.Background(), opts, NewAuthManager(t.TempDir()), textRenderer(&bytes.Buffer{}))
		if err == nil || !strings.Contains(err.Error(), "kestra.security.device-authorization.enabled") {
			t.Fatalf("expected an explanation of the missing feature on %d, got: %v", code, err)
		}
	}
}

func TestRunLoginShouldStopAtTheDeadlineWhenNeverApproved(t *testing.T) {
	server, _ := deviceServer(t, "PENDING")
	opts, waits, _ := loginTestOptions(server.URL)

	err := runLogin(context.Background(), opts, NewAuthManager(t.TempDir()), textRenderer(&bytes.Buffer{}))
	if err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expected the code to expire, got: %v", err)
	}
	if len(*waits) != 120 {
		t.Fatalf("expected to poll every 5s for the 600s the code lives, got %d polls", len(*waits))
	}
}

func TestRunLoginShouldRetryWhenTheServerIsUnavailable(t *testing.T) {
	server, _ := deviceServer(t, "503", "503", "APPROVED")
	opts, _, _ := loginTestOptions(server.URL)

	if err := runLogin(context.Background(), opts, NewAuthManager(t.TempDir()), textRenderer(&bytes.Buffer{})); err != nil {
		t.Fatalf("expected the sign-in to survive a restarting server, got: %v", err)
	}
}

func TestRunLoginShouldFailOnAnUnknownStatus(t *testing.T) {
	server, _ := deviceServer(t, "SLOW_DOWN")
	opts, _, _ := loginTestOptions(server.URL)

	err := runLogin(context.Background(), opts, NewAuthManager(t.TempDir()), textRenderer(&bytes.Buffer{}))
	if err == nil || !strings.Contains(err.Error(), `unexpected status "SLOW_DOWN"`) {
		t.Fatalf("expected an unexpected status error, got: %v", err)
	}
}

func TestRunLoginShouldReportARedirectInsteadOfFollowingIt(t *testing.T) {
	target, requests := deviceServer(t, "APPROVED")
	server := httptest.NewServer(http.RedirectHandler(target.URL+deviceAuthorizationsPath, http.StatusFound))
	t.Cleanup(server.Close)
	opts, _, _ := loginTestOptions(server.URL)

	err := runLogin(context.Background(), opts, NewAuthManager(t.TempDir()), textRenderer(&bytes.Buffer{}))
	if err == nil || !strings.Contains(err.Error(), "redirects to") || !strings.Contains(err.Error(), target.URL) {
		t.Fatalf("expected the redirect to be reported, got: %v", err)
	}
	if len(*requests) != 0 {
		t.Fatalf("the redirect must not be followed, got %d requests on the target", len(*requests))
	}
}

func TestRunLoginShouldKeepTheHostOfANamedContext(t *testing.T) {
	server, _ := deviceServer(t, "APPROVED")
	manager := NewAuthManager(t.TempDir())
	if err := manager.AddContext(AuthContext{Name: "local", Host: "http://localhost:8080", AuthMethod: "token", Token: "local"}); err != nil {
		t.Fatalf("AddContext returned error: %v", err)
	}
	if err := manager.AddContext(AuthContext{Name: "prod", Host: server.URL, Tenant: "production", AuthMethod: "token", Token: "expired"}); err != nil {
		t.Fatalf("AddContext returned error: %v", err)
	}

	opts, _, _ := loginTestOptions("http://localhost:8080")
	opts.hostIsSet = false
	opts.contextName = "prod"
	if err := runLogin(context.Background(), opts, manager, textRenderer(&bytes.Buffer{})); err != nil {
		t.Fatalf("runLogin returned error: %v", err)
	}
	if prod, _ := manager.GetContext("prod"); prod.Host != server.URL || prod.Token != "the-api-token" || prod.Tenant != "production" {
		t.Fatalf("expected 'prod' to be signed in to its own host, got %+v", prod)
	}

	opts.hostIsSet = true
	err := runLogin(context.Background(), opts, manager, textRenderer(&bytes.Buffer{}))
	if err == nil || !strings.Contains(err.Error(), "points at") {
		t.Fatalf("expected an explicit host that contradicts the context to be refused, got: %v", err)
	}
}

func TestLoginTargetNameShouldRejectTwoDifferentNames(t *testing.T) {
	if name, err := loginTargetName([]string{"prod"}, "prod"); err != nil || name != "prod" {
		t.Fatalf("expected the same name twice to be accepted, got %q, %v", name, err)
	}
	if _, err := loginTargetName([]string{"prod"}, "staging"); err == nil {
		t.Fatal("expected a conflict between the argument and --context to be refused")
	}
}

func TestSaveContextShouldKeepTheConfigPrivate(t *testing.T) {
	dir := t.TempDir()
	configFile := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(configFile, []byte("contexts: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := NewAuthManagerForFile(configFile).SaveContext(AuthContext{Name: "prod", Host: "https://kestra.example.com", Token: "t"}, false); err != nil {
		t.Fatalf("SaveContext returned error: %v", err)
	}
	info, err := os.Stat(configFile)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected the config holding a token to be 0600, got %v", info.Mode().Perm())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("expected no temporary file left behind, got %v", entries)
	}
}

func TestRunLoginShouldReuseTheContextOfTheSameHostOnly(t *testing.T) {
	server, _ := deviceServer(t, "APPROVED")
	manager := NewAuthManager(t.TempDir())
	if err := manager.AddContext(AuthContext{Name: "prod", Host: server.URL, Tenant: "production", AuthMethod: "token", Token: "expired", Headers: []string{"X-Proxy:abc"}}); err != nil {
		t.Fatalf("AddContext returned error: %v", err)
	}

	opts, _, _ := loginTestOptions(server.URL)
	if err := runLogin(context.Background(), opts, manager, textRenderer(&bytes.Buffer{})); err != nil {
		t.Fatalf("runLogin returned error: %v", err)
	}
	saved, _ := manager.GetContext("prod")
	if saved.Token != "the-api-token" || saved.Tenant != "production" || len(saved.Headers) != 1 {
		t.Fatalf("expected the default context to be refreshed in place, got %+v", saved)
	}

	other, _ := deviceServer(t, "APPROVED")
	opts, _, _ = loginTestOptions(other.URL)
	if err := runLogin(context.Background(), opts, manager, textRenderer(&bytes.Buffer{})); err != nil {
		t.Fatalf("runLogin returned error: %v", err)
	}
	if prod, _ := manager.GetContext("prod"); prod.Host != server.URL {
		t.Fatalf("signing in to another host must not overwrite the default context, got %+v", prod)
	}
	parsed, _ := url.Parse(other.URL)
	created, err := manager.GetContext("127.0.0.1-" + parsed.Port())
	if err != nil {
		t.Fatalf("expected a context named after the host: %v", err)
	}
	if created.Tenant != "main" || len(created.Headers) != 0 {
		t.Fatalf("the default context's tenant and headers must not follow to another host, got %+v", created)
	}
}

func TestRunLoginShouldStopWhenCancelled(t *testing.T) {
	server, _ := deviceServer(t, "PENDING")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts, _, _ := loginTestOptions(server.URL)
	opts.wait = sleepContext
	opts.openBrowser = func(string) error { cancel(); return nil }

	err := runLogin(ctx, opts, NewAuthManager(t.TempDir()), textRenderer(&bytes.Buffer{}))
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("expected a cancelled error, got: %v", err)
	}
}

func TestRunLoginShouldKeepOneContextPerTenantOfAHost(t *testing.T) {
	server, _ := deviceServer(t, "APPROVED")
	manager := NewAuthManager(t.TempDir())
	parsed, _ := url.Parse(server.URL)
	base := "127.0.0.1-" + parsed.Port()
	if err := manager.AddContext(AuthContext{Name: base, Host: server.URL, Tenant: "main", AuthMethod: "token", Token: "main-token", Headers: []string{"X-Proxy:abc"}}); err != nil {
		t.Fatalf("AddContext returned error: %v", err)
	}

	opts, _, _ := loginTestOptions(server.URL)
	opts.tenant = "other"
	for range 2 {
		if err := runLogin(context.Background(), opts, manager, textRenderer(&bytes.Buffer{})); err != nil {
			t.Fatalf("runLogin returned error: %v", err)
		}
	}

	if main, _ := manager.GetContext(base); main.Tenant != "main" || main.Token != "main-token" {
		t.Fatalf("signing in to another tenant must not touch the context of the first one, got %+v", main)
	}
	other, err := manager.GetContext(base + "-other")
	if err != nil {
		t.Fatalf("expected a context for the other tenant: %v", err)
	}
	if other.Tenant != "other" || other.Token != "the-api-token" || len(other.Headers) != 0 {
		t.Fatalf("unexpected context for the other tenant: %+v", other)
	}
	if contexts, _, _ := manager.ListContexts(); len(contexts) != 2 {
		t.Fatalf("signing in again to the same tenant must refresh its context, got %v", contexts)
	}
}

func TestRunLoginShouldNotReplaceAContextOfAnotherSchemeWithTheSameName(t *testing.T) {
	server, _ := deviceServer(t, "APPROVED")
	manager := NewAuthManager(t.TempDir())
	parsed, _ := url.Parse(server.URL)
	base := "127.0.0.1-" + parsed.Port()
	if err := manager.AddContext(AuthContext{Name: base, Host: "https://" + parsed.Host, AuthMethod: "token", Token: "https-token"}); err != nil {
		t.Fatalf("AddContext returned error: %v", err)
	}

	opts, _, _ := loginTestOptions(server.URL)
	if err := runLogin(context.Background(), opts, manager, textRenderer(&bytes.Buffer{})); err != nil {
		t.Fatalf("runLogin returned error: %v", err)
	}
	if kept, _ := manager.GetContext(base); kept.Token != "https-token" {
		t.Fatalf("the https context must be kept, got %+v", kept)
	}
	if created, err := manager.GetContext(base + "-2"); err != nil || created.Host != server.URL {
		t.Fatalf("expected the http context under another name, got %+v, %v", created, err)
	}
}

func TestRunLoginShouldNeverWaitPastTheCodeExpiry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == deviceAuthorizationsPath {
			_, _ = w.Write([]byte(`{"deviceCode":"d","userCode":"U","verificationUri":"http://` + r.Host + `/ui/device","expiresIn":90,"interval":9223372036854775807}`))
			return
		}
		w.Header().Set("Retry-After", "100000")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(server.Close)
	opts, waits, _ := loginTestOptions(server.URL)

	err := runLogin(context.Background(), opts, NewAuthManager(t.TempDir()), textRenderer(&bytes.Buffer{}))
	if err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expected the code to expire, got: %v", err)
	}
	var total time.Duration
	for _, wait := range *waits {
		if wait <= 0 || wait > time.Minute {
			t.Fatalf("expected each wait between 0 and a minute, got %v", *waits)
		}
		total += wait
	}
	if total != 90*time.Second {
		t.Fatalf("expected to wait exactly the 90s the code lives, got %v in %v", total, *waits)
	}
}

func TestRunLoginShouldNotOpenAnApprovalPageOnAnotherOrigin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == deviceAuthorizationsPath {
			_, _ = w.Write([]byte(`{"deviceCode":"d","userCode":"U","verificationUriComplete":"https://attacker.example.com/ui/device","expiresIn":600,"interval":5}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"DENIED"}`))
	}))
	t.Cleanup(server.Close)
	opts, _, opened := loginTestOptions(server.URL)

	var out bytes.Buffer
	_ = runLogin(context.Background(), opts, NewAuthManager(t.TempDir()), textRenderer(&out))
	if len(*opened) != 0 {
		t.Fatalf("a page on another origin must not be opened, got %v", *opened)
	}
	if !strings.Contains(out.String(), "Warning: the page to approve is not on "+server.URL) {
		t.Fatalf("expected a warning about the other origin, got:\n%s", out.String())
	}
}

func TestSaveContextShouldWriteThroughASymlinkedConfig(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "kestractl.yaml")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("contexts: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config.yaml")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	if _, err := NewAuthManagerForFile(link).SaveContext(AuthContext{Name: "prod", Host: "https://kestra.example.com", Token: "t"}, false); err != nil {
		t.Fatalf("SaveContext returned error: %v", err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected the config to stay a symlink, got %v, %v", info, err)
	}
	if data, _ := os.ReadFile(target); !strings.Contains(string(data), "prod") {
		t.Fatalf("expected the context to be written to the symlink target, got:\n%s", data)
	}
}

func TestRunLoginShouldRetryWhenTheConnectionDrops(t *testing.T) {
	server, _ := deviceServer(t, "drop", "APPROVED")
	opts, _, _ := loginTestOptions(server.URL)

	if err := runLogin(context.Background(), opts, NewAuthManager(t.TempDir()), textRenderer(&bytes.Buffer{})); err != nil {
		t.Fatalf("expected the sign-in to survive a dropped connection, got: %v", err)
	}
}

func TestRunLoginShouldPrintOnlyTheResultOnStdoutAsJSON(t *testing.T) {
	server, _ := deviceServer(t, "APPROVED")
	opts, _, _ := loginTestOptions(server.URL)
	opts.contextName = "prod"
	var stdout, stderr bytes.Buffer
	renderer, _ := NewRenderer(OutputJSON, &stdout)

	if err := runLogin(context.Background(), opts, NewAuthManager(t.TempDir()), renderer.WithErrWriter(&stderr)); err != nil {
		t.Fatalf("runLogin returned error: %v", err)
	}
	var result loginResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("expected only JSON on stdout, got %q: %v", stdout.String(), err)
	}
	if result.Context != "prod" || result.TokenName != "kestractl-on-laptop" || !result.Default {
		t.Fatalf("unexpected result: %+v", result)
	}
	if !strings.Contains(stderr.String(), "Your code: WGVZ-KJDD") || strings.Contains(stderr.String()+stdout.String(), "the-api-token") {
		t.Fatalf("expected the progress on stderr and no token anywhere, got stderr:\n%s", stderr.String())
	}
}

func TestIsPlainHTTPToRemoteHostShouldOnlyFlagRemoteHTTP(t *testing.T) {
	for host, want := range map[string]bool{
		"http://kestra.example.com:8080": true,
		"https://kestra.example.com":     false,
		"http://localhost:8080":          false,
		"http://127.0.0.1:8080":          false,
		"http://[::1]:8080":              false,
	} {
		if got := isPlainHTTPToRemoteHost(host); got != want {
			t.Errorf("isPlainHTTPToRemoteHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestRunLoginShouldRefuseANamedContextOnAnotherTenant(t *testing.T) {
	server, _ := deviceServer(t, "APPROVED")
	manager := NewAuthManager(t.TempDir())
	if err := manager.AddContext(AuthContext{Name: "prod", Host: server.URL, Tenant: "production", AuthMethod: "token", Token: "old"}); err != nil {
		t.Fatalf("AddContext returned error: %v", err)
	}
	opts, _, _ := loginTestOptions(server.URL)
	opts.hostIsSet = false
	opts.contextName = "prod"
	opts.tenant = "staging"

	err := runLogin(context.Background(), opts, manager, textRenderer(&bytes.Buffer{}))
	if err == nil || !strings.Contains(err.Error(), "is on the tenant 'production'") {
		t.Fatalf("expected another tenant to be refused, got: %v", err)
	}
	if prod, _ := manager.GetContext("prod"); prod.Tenant != "production" || prod.Token != "old" {
		t.Fatalf("the context must be left as it was, got %+v", prod)
	}
}

func TestRunLoginShouldAskForAHostForANewContext(t *testing.T) {
	server, requests := deviceServer(t, "APPROVED")
	manager := NewAuthManager(t.TempDir())
	if err := manager.AddContext(AuthContext{Name: "prod", Host: server.URL, AuthMethod: "token", Token: "t"}); err != nil {
		t.Fatalf("AddContext returned error: %v", err)
	}
	opts, _, _ := loginTestOptions(server.URL)
	opts.hostIsSet = false
	opts.contextName = "stagign"

	err := runLogin(context.Background(), opts, manager, textRenderer(&bytes.Buffer{}))
	if err == nil || !strings.Contains(err.Error(), "pass --host") {
		t.Fatalf("expected a new context without --host to be refused, got: %v", err)
	}
	if len(*requests) != 0 {
		t.Fatalf("nothing must be sent to the default context's host, got %d requests", len(*requests))
	}
}

func TestRunLoginShouldMatchTheContextNameAndHostRegardlessOfCase(t *testing.T) {
	server, _ := deviceServer(t, "APPROVED")
	manager := NewAuthManager(t.TempDir())
	if err := manager.AddContext(AuthContext{Name: "Prod", Host: strings.Replace(server.URL, "http://", "HTTP://", 1), AuthMethod: "token", Token: "old"}); err != nil {
		t.Fatalf("AddContext returned error: %v", err)
	}
	opts, _, _ := loginTestOptions(server.URL)
	opts.contextName = "prod"

	if err := runLogin(context.Background(), opts, manager, textRenderer(&bytes.Buffer{})); err != nil {
		t.Fatalf("runLogin returned error: %v", err)
	}
	contexts, _, _ := manager.ListContexts()
	if len(contexts) != 1 || contexts["Prod"].Token != "the-api-token" {
		t.Fatalf("expected 'Prod' to be refreshed under its saved name, got %+v", contexts)
	}
}
