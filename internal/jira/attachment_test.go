package jira

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDownloadNetworkErrorKeepsCausePrivate(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	client := NewClient(Config{BaseURL: server.URL, BearerToken: "fixture"})
	_, _, err := client.DownloadAttachment(Attachment{ID: "42"}, 4)
	var networkError net.Error
	if !errors.As(err, &networkError) || strings.Contains(err.Error(), server.URL) {
		t.Fatalf("expected redacted network error, got %v", err)
	}
}

func TestUploadStopsAtRedirect(t *testing.T) {
	var received atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { received.Add(1) }))
	defer destination.Close()
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, destination.URL, status) }))
		client := NewClient(Config{BaseURL: source.URL, BearerToken: "fixture"})
		_, err := client.UploadAttachment("A-1", "empty.txt", nil)
		source.Close()
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != status || received.Load() != 0 {
			t.Fatalf("status %d: err=%v, forwarded=%d", status, err, received.Load())
		}
	}
}

func TestDownloadAttachmentBoundsActualBytes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		w.WriteHeader(http.StatusOK)
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
			return
		}
		_, _ = io.WriteString(w, "%PDF")
	}))
	defer server.Close()
	client := NewClient(Config{BaseURL: server.URL, BearerToken: "synthetic-test-token"})
	attachment := Attachment{ID: "42"}
	data, contentType, err := client.DownloadAttachment(attachment, 4)
	if err != nil || string(data) != "%PDF" || contentType != "application/pdf" {
		t.Fatalf("download at limit: data = %q, type = %q, err = %v", data, contentType, err)
	}
	data, _, err = client.DownloadAttachment(attachment, 3)
	if !errors.Is(err, ErrAttachmentTooLarge) || data != nil {
		t.Fatalf("download over limit: data = %q, err = %v", data, err)
	}
}

func TestDownloadAttachmentKeepsDataCenterCredentialsOnConfiguredOrigin(t *testing.T) {
	var externalRequests atomic.Int32
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		externalRequests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer external.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, external.URL, http.StatusFound)
	}))
	defer server.Close()
	client := NewClient(Config{BaseURL: server.URL, Deployment: DeploymentServer, PersonalAccessToken: "synthetic-test-token"})
	for _, contentURL := range []string{external.URL, server.URL + "/secure/attachment/42/test.pdf"} {
		if _, _, err := client.DownloadAttachment(Attachment{ID: "42", Content: contentURL}, 4); err == nil {
			t.Error("expected download to reject external origin")
		}
	}
	if requests := externalRequests.Load(); requests != 0 {
		t.Errorf("made %d requests to external origin", requests)
	}
}
