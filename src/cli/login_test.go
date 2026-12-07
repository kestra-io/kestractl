package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
			_, _ = w.Write([]byte(`{"deviceCode":"secret-device-code","userCode":"WGVZ-KJDD","verificationUri":"https://kestra.example.com/ui/device",` +
				`"verificationUriComplete":"https://kestra.example.com/ui/device?code=WGVZ-KJDD","expiresIn":600,"interval":5}`))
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

func loginTestOptions(host string) (loginOptions, *[]time.Duration, *[]string) {
	var waits []time.Duration
	var opened []string
	return loginOptions{
		host:        host,
		clientName:  "kestractl on laptop",
		openBrowser: func(target string) error { opened = append(opened, target); return nil },
		wait: func(_ context.Context, duration time.Duration) error {
			waits = append(waits, duration)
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
	if err := runLogin(context.Background(), opts, manager, &out); err != nil {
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
	if !strings.Contains(out.String(), "Your code: WGVZ-KJDD") || !strings.Contains(out.String(), "Opened https://kestra.example.com/ui/device?code=WGVZ-KJDD") {
		t.Fatalf("expected the user code and the opened page to be printed, got:\n%s", out.String())
	}
	if len(*opened) != 1 || (*opened)[0] != "https://kestra.example.com/ui/device?code=WGVZ-KJDD" {
		t.Fatalf("expected the verification URL to be opened once, got %v", *opened)
	}
	want := []time.Duration{5 * time.Second, 5 * time.Second, 10 * time.Second}
	if len(*waits) != len(want) || (*waits)[1] != want[1] || (*waits)[2] != want[2] {
		t.Fatalf("expected waits %v (slower after a 429), got %v", want, *waits)
	}
}

func TestRunLoginShouldSendTheHeadersWithoutAuthorization(t *testing.T) {
	server, requests := deviceServer(t, "APPROVED")
	opts, _, _ := loginTestOptions(server.URL)
	opts.headers = []string{"X-Proxy:abc"}

	if err := runLogin(context.Background(), opts, NewAuthManager(t.TempDir()), &bytes.Buffer{}); err != nil {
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

	err := runLogin(context.Background(), opts, manager, &bytes.Buffer{})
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

	err := runLogin(context.Background(), opts, NewAuthManager(t.TempDir()), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expected an expired error, got: %v", err)
	}
}

func TestRunLoginShouldExplainWhenTheInstanceDoesNotOfferIt(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	opts, _, _ := loginTestOptions(server.URL)

	err := runLogin(context.Background(), opts, NewAuthManager(t.TempDir()), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "kestra.security.device-authorization.enabled") {
		t.Fatalf("expected an explanation of the missing feature, got: %v", err)
	}
}

func TestRunLoginShouldReuseTheDefaultContextOfTheSameHostOnly(t *testing.T) {
	server, _ := deviceServer(t, "APPROVED")
	manager := NewAuthManager(t.TempDir())
	if err := manager.AddContext(AuthContext{Name: "prod", Host: server.URL, Tenant: "production", AuthMethod: "token", Token: "expired", Headers: []string{"X-Proxy:abc"}}); err != nil {
		t.Fatalf("AddContext returned error: %v", err)
	}

	opts, _, _ := loginTestOptions(server.URL)
	if err := runLogin(context.Background(), opts, manager, &bytes.Buffer{}); err != nil {
		t.Fatalf("runLogin returned error: %v", err)
	}
	saved, _ := manager.GetContext("prod")
	if saved.Token != "the-api-token" || saved.Tenant != "production" || len(saved.Headers) != 1 {
		t.Fatalf("expected the default context to be refreshed in place, got %+v", saved)
	}

	other, _ := deviceServer(t, "APPROVED")
	opts, _, _ = loginTestOptions(other.URL)
	if err := runLogin(context.Background(), opts, manager, &bytes.Buffer{}); err != nil {
		t.Fatalf("runLogin returned error: %v", err)
	}
	if prod, _ := manager.GetContext("prod"); prod.Host != server.URL {
		t.Fatalf("signing in to another host must not overwrite the default context, got %+v", prod)
	}
	created, err := manager.GetContext("127.0.0.1")
	if err != nil {
		t.Fatalf("expected a context named after the host: %v", err)
	}
	if created.Tenant != "main" || len(created.Headers) != 0 {
		t.Fatalf("the default context's tenant and headers must not follow to another host, got %+v", created)
	}
}

func TestRunLoginShouldStopWhenCancelled(t *testing.T) {
	server, _ := deviceServer(t, "PENDING")
	opts, _, _ := loginTestOptions(server.URL)
	opts.wait = func(context.Context, time.Duration) error { return context.Canceled }

	err := runLogin(context.Background(), opts, NewAuthManager(t.TempDir()), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("expected a cancelled error, got: %v", err)
	}
}
