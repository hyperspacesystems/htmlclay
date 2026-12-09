package appcore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// rowShape is the part of a row the rules tests name: its id, the status row's
// kind, and whether it is enabled.
type rowShape struct {
	ID       string
	Kind     string
	Enabled  bool
	Children []rowShape
}

func shapes(rows []MenuRow) []rowShape {
	if len(rows) == 0 {
		return nil
	}
	out := make([]rowShape, 0, len(rows))
	for _, r := range rows {
		out = append(out, rowShape{ID: r.ID, Kind: r.Kind, Enabled: r.Enabled, Children: shapes(r.Children)})
	}
	return out
}

func TestMenuRowsRules(t *testing.T) {
	documents := func(n int) []Document {
		docs := make([]Document, 0, n)
		for i := range n {
			docs = append(docs, Document{ID: fmt.Sprintf("d%d", i)})
		}
		return docs
	}
	cases := []struct {
		name  string
		snap  Snapshot
		phase UpdatePhase
		want  []rowShape
	}{
		{
			// The install row shows only where the host can install and the
			// person has HTML file apps on; with the switch off it would end in a
			// failure.
			name: "install row only with the apps switch on",
			snap: Snapshot{Host: HostState{Can: map[string]bool{"app.install": true}}, Preferences: Preferences{HTMLFileApps: true}},
			want: []rowShape{
				{ID: MenuStatus, Kind: MenuStatusVersion},
				{ID: MenuSeparator},
				{ID: MenuOpenDashboard, Enabled: true},
				{ID: MenuOpenFile, Enabled: true},
				{ID: MenuInstallApp, Enabled: true},
				{ID: MenuRecent, Enabled: true, Children: []rowShape{{ID: MenuNoRecent}}},
				{ID: MenuSeparator},
				{ID: MenuSettings, Enabled: true},
				{ID: MenuCheckUpdates, Enabled: true},
				{ID: MenuSeparator},
				{ID: MenuQuit, Enabled: true},
			},
		},
		{
			name: "no install row with the apps switch off",
			snap: Snapshot{Host: HostState{Can: map[string]bool{"app.install": true}}},
			want: []rowShape{
				{ID: MenuStatus, Kind: MenuStatusVersion},
				{ID: MenuSeparator},
				{ID: MenuOpenDashboard, Enabled: true},
				{ID: MenuOpenFile, Enabled: true},
				{ID: MenuRecent, Enabled: true, Children: []rowShape{{ID: MenuNoRecent}}},
				{ID: MenuSeparator},
				{ID: MenuSettings, Enabled: true},
				{ID: MenuCheckUpdates, Enabled: true},
				{ID: MenuSeparator},
				{ID: MenuQuit, Enabled: true},
			},
		},
		{
			name: "an empty snapshot",
			want: []rowShape{
				{ID: MenuStatus, Kind: MenuStatusVersion},
				{ID: MenuSeparator},
				{ID: MenuOpenDashboard, Enabled: true},
				{ID: MenuOpenFile, Enabled: true},
				{ID: MenuRecent, Enabled: true, Children: []rowShape{{ID: MenuNoRecent}}},
				{ID: MenuSeparator},
				{ID: MenuSettings, Enabled: true},
				{ID: MenuCheckUpdates, Enabled: true},
				{ID: MenuSeparator},
				{ID: MenuQuit, Enabled: true},
			},
		},
		{
			name:  "checking",
			phase: UpdatePhase{Checking: true},
			want: []rowShape{
				{ID: MenuStatus, Kind: MenuStatusChecking},
				{ID: MenuSeparator},
				{ID: MenuOpenDashboard, Enabled: true},
				{ID: MenuOpenFile, Enabled: true},
				{ID: MenuRecent, Enabled: true, Children: []rowShape{{ID: MenuNoRecent}}},
				{ID: MenuSeparator},
				{ID: MenuSettings, Enabled: true},
				{ID: MenuCheckUpdates},
				{ID: MenuSeparator},
				{ID: MenuQuit, Enabled: true},
			},
		},
		{
			name:  "ready",
			phase: UpdatePhase{Ready: "2.0.1"},
			want: []rowShape{
				{ID: MenuStatus, Kind: MenuStatusReady, Enabled: true},
				{ID: MenuSeparator},
				{ID: MenuOpenDashboard, Enabled: true},
				{ID: MenuOpenFile, Enabled: true},
				{ID: MenuRecent, Enabled: true, Children: []rowShape{{ID: MenuNoRecent}}},
				{ID: MenuSeparator},
				{ID: MenuSettings, Enabled: true},
				{ID: MenuCheckUpdates, Enabled: true},
				{ID: MenuSeparator},
				{ID: MenuQuit, Enabled: true},
			},
		},
		{
			name: "synced and pausable",
			snap: Snapshot{Sync: SyncState{Connected: true}, Host: HostState{Can: map[string]bool{"sync.setPaused": true}}},
			want: []rowShape{
				{ID: MenuStatus, Kind: MenuStatusVersion},
				{ID: MenuSeparator},
				{ID: MenuSyncLine},
				{ID: MenuPauseSync, Enabled: true},
				{ID: MenuSeparator},
				{ID: MenuOpenDashboard, Enabled: true},
				{ID: MenuOpenFile, Enabled: true},
				{ID: MenuRecent, Enabled: true, Children: []rowShape{{ID: MenuNoRecent}}},
				{ID: MenuSeparator},
				{ID: MenuSettings, Enabled: true},
				{ID: MenuCheckUpdates, Enabled: true},
				{ID: MenuSeparator},
				{ID: MenuQuit, Enabled: true},
			},
		},
		{
			name: "synced and not pausable",
			snap: Snapshot{Sync: SyncState{Connected: true}},
			want: []rowShape{
				{ID: MenuStatus, Kind: MenuStatusVersion},
				{ID: MenuSeparator},
				{ID: MenuSyncLine},
				{ID: MenuSeparator},
				{ID: MenuOpenDashboard, Enabled: true},
				{ID: MenuOpenFile, Enabled: true},
				{ID: MenuRecent, Enabled: true, Children: []rowShape{{ID: MenuNoRecent}}},
				{ID: MenuSeparator},
				{ID: MenuSettings, Enabled: true},
				{ID: MenuCheckUpdates, Enabled: true},
				{ID: MenuSeparator},
				{ID: MenuQuit, Enabled: true},
			},
		},
		{
			name: "two waiting items",
			snap: Snapshot{Counts: Counts{Total: 2}, Waiting: []WaitingItem{{ID: "w1"}, {ID: "w2"}}},
			want: []rowShape{
				{ID: MenuStatus, Kind: MenuStatusVersion},
				{ID: MenuSeparator},
				{ID: MenuNeedsYou, Enabled: true, Children: []rowShape{{ID: "w1", Enabled: true}, {ID: "w2", Enabled: true}}},
				{ID: MenuSeparator},
				{ID: MenuOpenDashboard, Enabled: true},
				{ID: MenuOpenFile, Enabled: true},
				{ID: MenuRecent, Enabled: true, Children: []rowShape{{ID: MenuNoRecent}}},
				{ID: MenuSeparator},
				{ID: MenuSettings, Enabled: true},
				{ID: MenuCheckUpdates, Enabled: true},
				{ID: MenuSeparator},
				{ID: MenuQuit, Enabled: true},
			},
		},
		{
			name: "ten documents",
			snap: Snapshot{Documents: documents(10)},
			want: []rowShape{
				{ID: MenuStatus, Kind: MenuStatusVersion},
				{ID: MenuSeparator},
				{ID: MenuOpenDashboard, Enabled: true},
				{ID: MenuOpenFile, Enabled: true},
				{ID: MenuRecent, Enabled: true, Children: []rowShape{
					{ID: "d0", Enabled: true}, {ID: "d1", Enabled: true}, {ID: "d2", Enabled: true}, {ID: "d3", Enabled: true},
					{ID: "d4", Enabled: true}, {ID: "d5", Enabled: true}, {ID: "d6", Enabled: true}, {ID: "d7", Enabled: true},
				}},
				{ID: MenuSeparator},
				{ID: MenuSettings, Enabled: true},
				{ID: MenuCheckUpdates, Enabled: true},
				{ID: MenuSeparator},
				{ID: MenuQuit, Enabled: true},
			},
		},
		{
			name: "recovered changes and nothing recent",
			snap: Snapshot{RecoveredChanges: 3},
			want: []rowShape{
				{ID: MenuStatus, Kind: MenuStatusVersion},
				{ID: MenuSeparator},
				{ID: MenuOpenDashboard, Enabled: true},
				{ID: MenuOpenFile, Enabled: true},
				{ID: MenuRecent, Enabled: true, Children: []rowShape{{ID: MenuNoRecent}}},
				{ID: MenuRecovered, Enabled: true},
				{ID: MenuSeparator},
				{ID: MenuSettings, Enabled: true},
				{ID: MenuCheckUpdates, Enabled: true},
				{ID: MenuSeparator},
				{ID: MenuQuit, Enabled: true},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := shapes(MenuRows(tc.snap, tc.phase))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("rows = %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestForSystem(t *testing.T) {
	linux := RefusalText[RefusePortTaken]
	if got, want := ForSystem(linux, "linux"), "Port %s is already being used by another program on this computer. Try another number."; got != want {
		t.Fatalf("ForSystem(linux) = %q, want %q", got, want)
	}
	windows := ForSystem(linux, "windows")
	if want := "Port %s is already being used by another app on this PC. Try another number."; windows != want {
		t.Fatalf("ForSystem(windows) = %q, want %q", windows, want)
	}
}

func TestMenuTitleQuitBySystem(t *testing.T) {
	for goos, want := range map[string]string{
		"darwin":  TextMenuQuitMac,
		"windows": TextMenuQuitWindows,
		"linux":   TextMenuQuitLinux,
	} {
		s := Snapshot{Host: HostState{OS: goos}}
		if got := MenuTitle(MenuRow{ID: MenuQuit, Enabled: true}, s, UpdatePhase{}); got != want {
			t.Errorf("MenuTitle(quit) on %s = %q, want %q", goos, got, want)
		}
	}
}

func TestMenuTitleStatus(t *testing.T) {
	s := Snapshot{Update: UpdateState{Current: "2.0.0"}}
	if got, want := MenuTitle(MenuRow{ID: MenuStatus, Kind: MenuStatusVersion}, s, UpdatePhase{}), fmt.Sprintf(TextMenuVersion, "2.0.0"); got != want {
		t.Fatalf("version row = %q, want %q", got, want)
	}
	s.Update.DownloadURL = "https://hyperclay.com/download"
	if got, want := MenuTitle(MenuRow{ID: MenuStatus, Kind: MenuStatusReady}, s, UpdatePhase{Ready: "2.0.1"}), fmt.Sprintf(TextMenuDownloadUpdate, "2.0.1"); got != want {
		t.Fatalf("download row = %q, want %q", got, want)
	}
}

// menuFixture is testdata/v1/menu.json: the same menu the Mac app's Swift test
// builds, from the same goldens.
type menuFixture struct {
	V     int        `json:"v"`
	Cases []menuCase `json:"cases"`
}

type menuCase struct {
	Name             string      `json:"name"`
	Snapshot         string      `json:"snapshot"`
	Update           UpdatePhase `json:"update"`
	RecoveredChanges int         `json:"recoveredChanges"`
	Rows             []MenuRow   `json:"rows"`
}

func TestMenuRowsMatchFixture(t *testing.T) {
	path := filepath.Join("testdata", "v1", "menu.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fixture menuFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	for i, c := range fixture.Cases {
		snapRaw, err := os.ReadFile(filepath.Join("testdata", "v1", c.Snapshot+".snapshot.json"))
		if err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		var s Snapshot
		if err := json.Unmarshal(snapRaw, &s); err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		s.RecoveredChanges = c.RecoveredChanges
		rows := MenuRows(s, c.Update)
		encoded, err := json.Marshal(rows)
		if err != nil {
			t.Fatal(err)
		}
		var got []MenuRow
		if err := json.Unmarshal(encoded, &got); err != nil {
			t.Fatal(err)
		}
		if *update {
			fixture.Cases[i].Rows = rows
			continue
		}
		if !reflect.DeepEqual(got, c.Rows) {
			t.Errorf("%s: rows differ\n got %s\nwant %s", c.Name, encoded, mustJSON(c.Rows))
		}
	}
	if *update {
		var out bytes.Buffer
		encoder := json.NewEncoder(&out)
		encoder.SetIndent("", "  ")
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(fixture); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func mustJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return err.Error()
	}
	return string(raw)
}

// A running headless service gets its own Running now submenu in the one menu,
// with a Stop row that names the service and the app it belongs to.
func TestMenuRowsRunningService(t *testing.T) {
	s := Snapshot{
		Counts:  Counts{Total: 1},
		Waiting: []WaitingItem{{ID: "w-one", Title: "one"}},
		RunningNow: []RunningItem{
			{ID: "run-command", AppID: "app-command", AppName: "page.html", Kind: "command"},
			{ID: "run-service", AppID: "app-service", AppName: "local-search", Kind: "service"},
		},
	}
	rows := MenuRows(s, UpdatePhase{})
	idx := slices.IndexFunc(rows, func(r MenuRow) bool { return r.ID == MenuRunningNow })
	if idx < 0 {
		t.Fatalf("no %q row in %+v", MenuRunningNow, rows)
	}
	if needs := slices.IndexFunc(rows, func(r MenuRow) bool { return r.ID == MenuNeedsYou }); needs < 0 || idx != needs+1 {
		t.Fatalf("running now at %d, want right after needs you at %d in %+v", idx, needs, rows)
	}
	row := rows[idx]
	if !row.Enabled || len(row.Children) != 1 {
		t.Fatalf("running now row = %+v, want one enabled child", row)
	}
	svc := row.Children[0]
	if svc.ID != MenuRunningServiceRow+"run-service" || !svc.Enabled {
		t.Fatalf("service row = %+v", svc)
	}
	if len(svc.Children) != 1 || svc.Children[0].ID != MenuStopServicePrefix+"run-service" || !svc.Children[0].Enabled {
		t.Fatalf("service row children = %+v", svc.Children)
	}
	if got, want := MenuTitle(svc, s, UpdatePhase{}), "local-search \u00b7 Background service"; got != want {
		t.Fatalf("service title = %q, want %q", got, want)
	}
	if got := MenuTitle(svc.Children[0], s, UpdatePhase{}); got != TextTrayStopService {
		t.Fatalf("stop title = %q, want %q", got, TextTrayStopService)
	}
	if got := MenuTitle(row, s, UpdatePhase{}); got != TextMenuRunningNow {
		t.Fatalf("running now title = %q, want %q", got, TextMenuRunningNow)
	}
}

// A snapshot without running services keeps the menu it always had, so old
// menu.json fixtures stay byte-for-byte the same.
func TestMenuRowsNoRunningServiceRow(t *testing.T) {
	s := Snapshot{RunningNow: []RunningItem{{ID: "run-command", AppID: "app-command", AppName: "page.html", Kind: "command"}}}
	for _, r := range MenuRows(s, UpdatePhase{}) {
		if r.ID == MenuRunningNow {
			t.Fatalf("menu has a %q row with no running service", MenuRunningNow)
		}
	}
}
