package servise

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"example/mymodule/internal/model"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestLookupAcoustIDOnlyRequestsMissingGenre(t *testing.T) {
	tests := []struct {
		name      string
		needGenre bool
		wantGenre string
		wantCalls int
	}{
		{name: "genre missing", needGenre: true, wantGenre: "Rock", wantCalls: 2},
		{name: "genre already present", needGenre: false, wantCalls: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			service := &MusicService{
				appKey: "test-app-key",
				client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					calls++
					switch req.URL.Host {
					case "api.acoustid.org":
						if req.Method != http.MethodPost {
							t.Errorf("AcoustID method = %q, want POST", req.Method)
						}
						if got := req.Header.Get("Acoustid-App-Key"); got != "test-app-key" {
							t.Errorf("AcoustID app key header = %q, want configured key", got)
						}
						if got := req.Header.Get("Acoustid-User-Key"); got != "" {
							t.Errorf("AcoustID user key header = %q, want empty", got)
						}
						if err := req.ParseForm(); err != nil {
							t.Fatalf("parse AcoustID form: %v", err)
						}
						if got := req.PostForm.Get("client"); got != "" {
							t.Errorf("AcoustID client was sent in request body, want app-key header only")
						}
						if got := req.PostForm.Get("fingerprint"); got != "AQIDBA==" {
							t.Errorf("AcoustID fingerprint = %q, want encoded Chromaprint", got)
						}
						if got := req.PostForm.Get("duration"); got != "180" {
							t.Errorf("AcoustID duration = %q, want 180", got)
						}
						if got := req.PostForm.Get("meta"); got != "recordings" {
							t.Errorf("AcoustID meta = %q, want recordings", got)
						}
						return jsonResponse(`{"status":"ok","results":[{"recordings":[{"id":"recording-id","title":"API title","artists":[{"name":"API artist"}]}]}]}`), nil
					case "musicbrainz.org":
						return jsonResponse(`{"genres":[{"name":"Rock"}]}`), nil
					default:
						t.Fatalf("unexpected request host %q", req.URL.Host)
						return nil, nil
					}
				})},
			}

			metadata, err := service.lookupAcoustID(context.Background(), "AQIDBA==", 180, tt.needGenre)
			if err != nil {
				t.Fatalf("lookupAcoustID() error = %v", err)
			}
			if metadata.Name != "API title" || metadata.Artist != "API artist" {
				t.Fatalf("lookupAcoustID() metadata = %+v", metadata)
			}
			if metadata.Genre != tt.wantGenre {
				t.Errorf("lookupAcoustID() genre = %q, want %q", metadata.Genre, tt.wantGenre)
			}
			if calls != tt.wantCalls {
				t.Errorf("request count = %d, want %d", calls, tt.wantCalls)
			}
		})
	}
}

func TestDecodeFingerprintOutput(t *testing.T) {
	gotFingerprint, gotDuration, err := decodeFingerprintOutput([]byte(`{"duration":180.4,"fingerprint":"AQIDBA=="}`))
	if err != nil {
		t.Fatalf("decodeFingerprintOutput() error = %v", err)
	}
	if gotFingerprint != "AQIDBA==" {
		t.Errorf("fingerprint = %q, want API-encoded fingerprint", gotFingerprint)
	}
	if gotDuration != 180 {
		t.Errorf("duration = %d, want 180", gotDuration)
	}
}

func TestDecodeFingerprintOutputRejectsInvalidData(t *testing.T) {
	for _, input := range []string{
		`not json`,
		`{"duration":180,"fingerprint":""}`,
		`{"duration":0,"fingerprint":"AQIDBA=="}`,
	} {
		t.Run(input, func(t *testing.T) {
			_, _, err := decodeFingerprintOutput([]byte(input))
			if err == nil {
				t.Fatal("decodeFingerprintOutput() error = nil, want error")
			}
		})
	}
}

func TestMissingMetadataTreatsWhitespaceAsMissing(t *testing.T) {
	metadata := model.NewMusicRequest{
		Name:   "  ",
		Artist: "Artist",
		Genre:  "Rock",
	}

	if !missingMetadata(metadata) {
		t.Fatal("missingMetadata() = false, want true")
	}
}

func jsonResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}
