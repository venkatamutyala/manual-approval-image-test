package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestNewGithubClientBaseURL(t *testing.T) {
	testCases := []struct {
		name      string
		apiURL    string
		serverURL string
		want      string
	}{
		{name: "github.com defaults", want: "https://api.github.com/"},
		{name: "api url used as-is", apiURL: "https://api.github.com", want: "https://api.github.com/"},
		{name: "forgejo api path kept", apiURL: "https://forgejo.example.com/api/v1", want: "https://forgejo.example.com/api/v1/"},
		{name: "ghes from server url only", serverURL: "https://ghes.example.com", want: "https://ghes.example.com/api/v3/"},
		{name: "api url wins over server url", apiURL: "https://ghes.example.com/api/v3/", serverURL: "https://ghes.example.com", want: "https://ghes.example.com/api/v3/"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envVarToken, "fake-token")
			setOrUnset(t, "GITHUB_API_URL", tc.apiURL)
			setOrUnset(t, "GITHUB_SERVER_URL", tc.serverURL)

			client, err := newGithubClient()
			if err != nil {
				t.Fatal(err)
			}
			if got := client.BaseURL(); got != tc.want {
				t.Errorf("BaseURL = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNewGithubClientSendsTokenToAPIHost(t *testing.T) {
	var got string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"number":1}`))
	}))
	defer server.Close()
	t.Setenv(envVarToken, "fake-token")
	t.Setenv("GITHUB_API_URL", server.URL+"/api/v1")
	setOrUnset(t, "GITHUB_SERVER_URL", "")

	client, err := newGithubClient()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.Issues.Get(context.Background(), "owner", "repo", 1); err != nil {
		t.Fatal(err)
	}
	if got != "Bearer fake-token" {
		t.Errorf("Authorization = %q, want %q", got, "Bearer fake-token")
	}
}

// The client checks presence, not emptiness, so unset variables must really be unset.
func setOrUnset(t *testing.T, key, value string) {
	t.Helper()
	t.Setenv(key, value)
	if value == "" {
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
}
