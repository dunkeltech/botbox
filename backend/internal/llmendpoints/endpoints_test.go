// SPDX-License-Identifier: AGPL-3.0-only

package llmendpoints

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/netguard"
)

func TestNormalizeBaseURL(t *testing.T) {
	for _, tt := range []struct{ raw, want string }{
		{"http://localhost:1234/v1", "http://localhost:1234/v1"},
		{" http://LocalHost:1234/v1/ ", "http://localhost:1234/v1"},
		{"http://127.0.0.1:11434/v1", "http://127.0.0.1:11434/v1"},
		{"http://[::1]:8080/v1", "http://[::1]:8080/v1"},
		{"http://192.168.1.20:1234/v1", "http://192.168.1.20:1234/v1"},
		{"http://host.docker.internal:1234/v1", "http://host.docker.internal:1234/v1"},
		{"http://lmstudio:1234", "http://lmstudio:1234"},
		{"HTTPS://vllm.example.org/openai/v1", "https://vllm.example.org/openai/v1"},
		{"http://100.101.102.103:8000/v1", "http://100.101.102.103:8000/v1"},
	} {
		got, err := NormalizeBaseURL(tt.raw)
		if err != nil || got != tt.want {
			t.Errorf("NormalizeBaseURL(%q) = %q, %v; want %q", tt.raw, got, err, tt.want)
		}
	}
}

func TestNormalizeBaseURLRejectsUnsafeOrAmbiguousURLs(t *testing.T) {
	for _, raw := range []string{
		"",
		"ftp://localhost/v1",
		"file:///etc/passwd",
		"localhost:1234/v1",
		"//localhost:1234/v1",
		"http://user:pass@localhost:1234/v1",
		"http://user@localhost:1234/v1",
		"http://localhost:1234/v1?key=x",
		"http://localhost:1234/v1?",
		"http://localhost:1234/v1#frag",
		"http://localhost:0/v1",
		"http://localhost:65536/v1",
		"http://localhost:/v1",
		"http://localhost:01234/v1",
		"http://169.254.169.254/latest",
		"http://[fe80::1%25en0]:1234/v1",
		"http://[fe80::1]:1234/v1",
		"http://0.0.0.0:1234/v1",
		"http://224.0.0.1:1234/v1",
		"http://[::ffff:169.254.169.254]/v1",
		"http://2130706433:1234/v1",
		"http://bad_host:1234/v1",
		"http://localhost:1234/v1/../admin",
		"http://localhost:1234//v1",
		"http://localhost:1234/v1 /x",
		"http://localhost:1234/v%2f1",
		"http://localhost\\@evil:1234/v1",
		"http://" + strings.Repeat("a", 600) + ".example/v1",
		"http://localhost:1234/" + strings.Repeat("v", 520),
	} {
		if got, err := NormalizeBaseURL(raw); !errors.Is(err, ErrInvalidBaseURL) {
			t.Errorf("NormalizeBaseURL(%q) = %q, %v; want ErrInvalidBaseURL", raw, got, err)
		}
	}
}

func TestTranslateLoopback(t *testing.T) {
	for _, tt := range []struct{ base, alias, want string }{
		{"http://localhost:1234/v1", DefaultLoopbackHost, "http://host.docker.internal:1234/v1"},
		{"http://127.0.0.1:11434/v1", DefaultLoopbackHost, "http://host.docker.internal:11434/v1"},
		{"http://[::1]:8080/v1", DefaultLoopbackHost, "http://host.docker.internal:8080/v1"},
		{"http://localhost/v1", DefaultLoopbackHost, "http://host.docker.internal/v1"},
		{"http://localhost:1234/v1", "", "http://localhost:1234/v1"},
		{"http://192.168.1.20:1234/v1", DefaultLoopbackHost, "http://192.168.1.20:1234/v1"},
		{"https://vllm.example.org/v1", DefaultLoopbackHost, "https://vllm.example.org/v1"},
	} {
		if got := TranslateLoopback(tt.base, tt.alias); got != tt.want {
			t.Errorf("TranslateLoopback(%q, %q) = %q, want %q", tt.base, tt.alias, got, tt.want)
		}
	}
}

func TestDenyFromAddresses(t *testing.T) {
	got := DenyFromAddresses(
		"postgres://botbox:secret@host.docker.internal:15432/botbox?sslmode=disable",
		"postgres://db/botbox",
		"nats://127.0.0.1:4222",
		"http://auth-broker:8085",
		"https://broker.internal",
		"127.0.0.1:8080",
		":8086",
		"",
		"::not a url",
	)
	want := []netguard.HostPort{
		{Host: "host.docker.internal", Port: "15432"},
		{Host: "db", Port: "5432"},
		{Host: "127.0.0.1", Port: "4222"},
		{Host: "auth-broker", Port: "8085"},
		{Host: "broker.internal", Port: "443"},
		{Host: "127.0.0.1", Port: "8080"},
		{Host: "", Port: "8086"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("DenyFromAddresses = %v, want %v", got, want)
	}
}

type loopbackResolver struct{}

func (loopbackResolver) LookupNetIP(_ context.Context, _ string, host string) ([]netip.Addr, error) {
	if host == "localhost" {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	return nil, errors.New("no such host")
}

func testClient(deny ...netguard.HostPort) *http.Client {
	return NewHTTPClient(loopbackResolver{}, deny, 2*time.Second, time.Second)
}

func TestListModelsReturnsSortedValidIDsAndSendsKeyAsBearer(t *testing.T) {
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		_, _ = fmt.Fprint(w, `{"object":"list","data":[
			{"id":"thinkingmachines/inkling-2-mini"},{"id":"qwen2.5-coder:7b"},
			{"id":"qwen2.5-coder:7b"},{"id":"bad model"},{"id":""},{"object":"model"}]}`)
	}))
	defer srv.Close()
	models, err := ListModels(context.Background(), testClient(), srv.URL+"/v1", "sk-local-secret", "")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(models) != "[qwen2.5-coder:7b thinkingmachines/inkling-2-mini]" {
		t.Fatalf("models = %v", models)
	}
	if gotAuth != "Bearer sk-local-secret" || gotPath != "/v1/models" {
		t.Fatalf("request auth=%q path=%q", gotAuth, gotPath)
	}
}

func TestListModelsWithoutKeySendsNoAuthorization(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected Authorization header")
		}
		_, _ = fmt.Fprint(w, `{"data":[{"id":"llama-3.3-70b"}]}`)
	}))
	defer srv.Close()
	if models, err := ListModels(context.Background(), testClient(), srv.URL+"/v1", "", ""); err != nil || len(models) != 1 {
		t.Fatalf("models=%v err=%v", models, err)
	}
}

func TestListModelsCapsTheList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		ids := make([]string, 0, MaxModels+20)
		for i := range MaxModels + 20 {
			ids = append(ids, fmt.Sprintf(`{"id":"model-%04d"}`, i))
		}
		_, _ = fmt.Fprintf(w, `{"data":[%s]}`, strings.Join(ids, ","))
	}))
	defer srv.Close()
	models, err := ListModels(context.Background(), testClient(), srv.URL, "", "")
	if err != nil || len(models) != MaxModels {
		t.Fatalf("len=%d err=%v", len(models), err)
	}
}

func TestListModelsFailuresHideUpstreamDetails(t *testing.T) {
	const secret = "sk-never-echo" //nolint:gosec // synthetic fixture key
	for _, tt := range []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"unauthorized", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "bad key "+secret, http.StatusUnauthorized)
		}},
		{"server error", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}},
		{"invalid json", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, "<html>"+secret)
		}},
		{"oversized", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprintf(w, `{"data":[{"id":"%s"}]}`, strings.Repeat("x", maxModelListBytes))
		}},
		{"redirect", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://169.254.169.254/latest", http.StatusFound)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(tt.handler)
			defer srv.Close()
			models, err := ListModels(context.Background(), testClient(), srv.URL, secret, "")
			if !errors.Is(err, ErrUnreachable) || models != nil {
				t.Fatalf("models=%v err=%v", models, err)
			}
			if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "169.254") {
				t.Fatalf("error leaks upstream details: %v", err)
			}
		})
	}
}

func TestListModelsHonorsTimeoutAndCancellation(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ListModels(ctx, testClient(), srv.URL, "", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: err=%v", err)
	}
	ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := ListModels(ctx, testClient(), srv.URL, "", ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: err=%v", err)
	}
}

func TestListModelsRefusesControlPlaneAndMetadataTargets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("denied endpoint was reached")
	}))
	defer srv.Close()
	_, port, _ := strings.Cut(strings.TrimPrefix(srv.URL, "http://127.0.0.1"), ":")
	if _, err := ListModels(context.Background(), testClient(netguard.HostPort{Host: "localhost", Port: port}), srv.URL, "", ""); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("control plane: err=%v", err)
	}
	if _, err := ListModels(context.Background(), testClient(), "http://169.254.169.254", "", ""); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("metadata: err=%v", err)
	}
}
