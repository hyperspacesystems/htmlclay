package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestServiceCallRefusesAnAnswerPastItsLimit(t *testing.T) {
	answer := `{"kind":"edited","tag":"` + strings.Repeat("x", 2<<20) + `"}`
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(answer))
	}))
	defer peer.Close()
	r := &serviceRunner{peer: serviceClient{URL: peer.URL, Secret: "s"}}
	var out struct{ Kind string }
	if err := r.callLimited(context.Background(), "/v1/blockeditor/catch-up", struct{}{}, &out, 1<<20); !errors.Is(err, errAnswerTooLarge) {
		t.Fatalf("a 2 MiB answer under a 1 MiB limit = %v, want errAnswerTooLarge", err)
	}
	if err := r.callLimited(context.Background(), "/v1/blockeditor/catch-up", struct{}{}, &out, catchUpBodyLimit); err != nil || out.Kind != "edited" {
		t.Fatalf("a 2 MiB answer under the catch-up limit = %v %+v", err, out)
	}
}

func TestCatchUpLeaseHoldsTheService(t *testing.T) {
	r := &serviceRunner{}
	if r.catchUpHeld() {
		t.Fatal("a runner that caught nothing up holds the service")
	}
	r.mu.Lock()
	r.catchUpUntil = r.catchUpUntil.Add(1)
	r.mu.Unlock()
	if r.catchUpHeld() {
		t.Fatal("a lease in the past holds the service")
	}
}
