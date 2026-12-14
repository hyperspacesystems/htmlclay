package remotesend

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const sendA = "6f1c2a3b-4d5e-4f60-8a1b-2c3d4e5f6a7b"

func onDisk(t *testing.T, s *Store) string {
	t.Helper()
	data, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatalf("read receipts: %v", err)
	}
	return string(data)
}

// TestBeginIsOnDiskBeforeItAnswers guards the order a relay depends on: the
// Send is recorded as delivering in the file before Begin returns. Bug it
// catches: saving after the relay, which lets a crash mid relay replay it.
func TestBeginIsOnDiskBeforeItAnswers(t *testing.T) {
	s := Open(t.TempDir())
	r, begun, err := s.Begin(sendA)
	if err != nil || !begun || r.State != StateDelivering {
		t.Fatalf("Begin = %+v %v %v, want a begun delivering receipt", r, begun, err)
	}
	if text := onDisk(t, s); !strings.Contains(text, sendA) || !strings.Contains(text, StateDelivering) {
		t.Fatalf("receipts file = %s, want the Send recorded as delivering", text)
	}
	info, err := os.Stat(s.Path())
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("receipts file mode = %v %v, want 0600", info.Mode().Perm(), err)
	}
}

// TestBeginTwiceRelaysOnce guards at most once: a Send that already has a
// receipt is never begun again, whatever state it is in. Bug it catches: Begin
// adding a second row for the same id.
func TestBeginTwiceRelaysOnce(t *testing.T) {
	s := Open(t.TempDir())
	if _, begun, err := s.Begin(sendA); err != nil || !begun {
		t.Fatalf("first Begin = %v %v", begun, err)
	}
	r, begun, err := s.Begin(sendA)
	if err != nil || begun || r.State != StateDelivering {
		t.Fatalf("second Begin = %+v %v %v, want the existing receipt and no new begin", r, begun, err)
	}
	if err := s.Settle(sendA, StateDelivered, ""); err != nil {
		t.Fatalf("Settle: %v", err)
	}
	r, begun, err = s.Begin(sendA)
	if err != nil || begun || r.State != StateDelivered {
		t.Fatalf("Begin after delivery = %+v %v %v, want the delivered receipt", r, begun, err)
	}
}

// TestCrashMidRelayBecomesUncertain guards the crash rule: a receipt left
// delivering by a process that stopped is uncertain in the next one, on disk
// too, and a delivered one stays delivered. Bug it catches: reading a
// delivering receipt as free to relay again.
func TestCrashMidRelayBecomesUncertain(t *testing.T) {
	dir := t.TempDir()
	before := Open(dir)
	const sendB = "0b1c2d3e-4f50-4a61-9b72-c3d4e5f60718"
	if _, _, err := before.Begin(sendA); err != nil {
		t.Fatal(err)
	}
	if _, _, err := before.Begin(sendB); err != nil {
		t.Fatal(err)
	}
	if err := before.Settle(sendB, StateDelivered, ""); err != nil {
		t.Fatal(err)
	}
	after := Open(dir)
	r, begun, err := after.Begin(sendA)
	if err != nil || begun || r.State != StateUncertain || r.Code != CodeUncertain {
		t.Fatalf("Begin after a restart = %+v %v %v, want uncertain and not begun", r, begun, err)
	}
	if r, ok, _ := after.Get(sendB); !ok || r.State != StateDelivered {
		t.Fatalf("delivered receipt after a restart = %+v %v, want delivered", r, ok)
	}
	if text := onDisk(t, after); strings.Contains(text, StateDelivering) {
		t.Fatalf("receipts file still says delivering after a restart: %s", text)
	}
}

// TestSettleNeverRewritesAFinalReceipt guards the receipt a relay wrote: a
// later Settle for the same Send leaves it, and a Send that was never begun
// gets no receipt. Bugs it catches: a rate limit answer overwriting a delivered
// receipt, or a Send that never relayed recorded as delivered or refused.
func TestSettleNeverRewritesAFinalReceipt(t *testing.T) {
	s := Open(t.TempDir())
	if err := s.Settle(sendA, StateDelivered, ""); err != nil {
		t.Fatal(err)
	}
	if r, ok, _ := s.Get(sendA); ok {
		t.Fatalf("a Send never begun has the receipt %+v", r)
	}
	if _, _, err := s.Begin(sendA); err != nil {
		t.Fatal(err)
	}
	if err := s.Settle(sendA, StateDelivered, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Settle(sendA, StateRefused, "rate_limited"); err != nil {
		t.Fatal(err)
	}
	if r, _, _ := s.Get(sendA); r.State != StateDelivered {
		t.Fatalf("receipt = %+v, want delivered kept", r)
	}
	if err := s.Settle(sendA, StateDelivering, ""); err == nil {
		t.Fatal("Settle accepted delivering as a final state")
	}
}

// TestUnreadableFileRefusesEverySend guards the failure direction: a file this
// build cannot read never lets a Send begin. Bug it catches: treating an
// unreadable file as empty, which forgets every delivered Send.
func TestUnreadableFileRefusesEverySend(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent", "remote-receipts.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, begun, err := Open(dir).Begin(sendA); err == nil || begun {
		t.Fatalf("Begin on an unreadable file = %v %v, want an error and no begin", begun, err)
	}
}

// TestPruneKeepsNewestAndEveryDelivering guards the bound on the file: old
// final receipts go, the newest stay, and a delivering one is never dropped.
// Bug it catches: a cap that drops the newest rows or a delivering row.
func TestPruneKeepsNewestAndEveryDelivering(t *testing.T) {
	s := Open(t.TempDir())
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	s.loaded = true
	s.rows = []Receipt{
		{ID: "old-delivering", State: StateDelivering, At: now.Add(-30 * 24 * time.Hour).Format(time.RFC3339)},
		{ID: "old-final", State: StateDelivered, At: now.Add(-9 * 24 * time.Hour).Format(time.RFC3339)},
	}
	for i := 0; i < keepMax; i++ {
		s.rows = append(s.rows, Receipt{ID: "row-" + time.Duration(i).String(), State: StateRefused, At: now.Format(time.RFC3339)})
	}
	if _, _, err := s.Begin("newest"); err != nil {
		t.Fatal(err)
	}
	if err := s.Settle("newest", StateDelivered, ""); err != nil {
		t.Fatal(err)
	}
	if len(s.rows) != keepMax {
		t.Fatalf("kept %d receipts, want %d", len(s.rows), keepMax)
	}
	if _, ok := s.findLocked("old-final"); ok {
		t.Fatal("a final receipt older than 8 days was kept")
	}
	if _, ok := s.findLocked("old-delivering"); !ok {
		t.Fatal("a delivering receipt was dropped")
	}
	if _, ok := s.findLocked("newest"); !ok {
		t.Fatal("the newest receipt was dropped")
	}
	if _, ok := s.findLocked("row-0s"); ok {
		t.Fatal("the oldest final receipt over the cap was kept")
	}
}

// TestAbandonFreesAStartedSend guards a Send whose relay sent nothing: its
// receipt goes, so a later pass relays it, while a delivered receipt stays.
// Bug it catches: Abandon dropping a final receipt, which relays a Send twice.
func TestAbandonFreesAStartedSend(t *testing.T) {
	s := Open(t.TempDir())
	if _, begun, err := s.Begin(sendA); err != nil || !begun {
		t.Fatalf("Begin = %v %v", begun, err)
	}
	if err := s.Abandon(sendA); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	if r, ok, _ := s.Get(sendA); ok {
		t.Fatalf("receipt after Abandon = %+v, want none", r)
	}
	if text := onDisk(t, s); strings.Contains(text, sendA) {
		t.Fatalf("receipts file still names the Send: %s", text)
	}
	if _, begun, err := s.Begin(sendA); err != nil || !begun {
		t.Fatalf("Begin after Abandon = %v %v, want a fresh begin", begun, err)
	}
	if err := s.Settle(sendA, StateDelivered, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Abandon(sendA); err != nil {
		t.Fatalf("Abandon on a delivered receipt: %v", err)
	}
	if r, ok, _ := s.Get(sendA); !ok || r.State != StateDelivered {
		t.Fatalf("receipt = %+v %v, want delivered kept", r, ok)
	}
}
