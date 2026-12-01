package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-print-farm/internal/config"
)

// newRecordsApp is newApp behind a Pocket Core that vouches for link tokens
// pcx_<alice|bob>_<records|out> (pocket:records / move:export) from Pocket Insights.
func newRecordsApp(t *testing.T) *app {
	t.Helper()
	coreSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/v1/auth/introspect" {
			io.WriteString(w, `{}`)
			return
		}
		var in struct{ Token string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		parts := strings.Split(in.Token, "_")
		scope := map[string]string{"records": core.ScopeRecords, "out": core.ScopeMoveExport}
		if len(parts) != 3 || parts[0] != "pcx" || scope[parts[2]] == "" {
			io.WriteString(w, `{"active":false}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"active": true, "kind": "delegated", "audience": "printfarm", "scope": scope[parts[2]],
			"user": map[string]any{"id": 1, "sub": parts[1] + "@example.com", "email": parts[1] + "@example.com", "name": parts[1], "role": "member"},
			"app":  map[string]any{"id": 12, "slug": "insights", "name": "Pocket Insights"}})
	}))
	t.Cleanup(coreSrv.Close)
	return newApp(t, func(c *config.Config) { c.CoreURL = coreSrv.URL; noPoll(c) })
}

// recordsAnswer reads the route as that token.
func (a *app) recordsAnswer(tok string) (core.RecordList, string) {
	a.t.Helper()
	code, raw := a.moveRaw(tok, "GET", core.RecordsPath, "", nil)
	if code != 200 {
		a.t.Fatalf("GET %s → %d %s", core.RecordsPath, code, raw)
	}
	var out core.RecordList
	if err := json.Unmarshal(raw, &out); err != nil {
		a.t.Fatal(err)
	}
	return out, string(raw)
}

func TestRecordsContract(t *testing.T) {
	a := newRecordsApp(t)
	ctx := context.Background()
	const private = "PRIVATE-c0ffee"
	al, bo := a.seedFarm(a.alice), a.seedFarm(a.bob)
	// fill every listed field, and put private things where they must not go out
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE printers SET price = 79900, bought_on = '2025-02-01', home_ref = 'home:appliance:4', url = 'http://10.0.0.9/` + private + `', api_key = ?, notes = ? WHERE id = ?`, []any{private, private, al["printer"]}},
		{`UPDATE spools SET opened_on = '2026-03-01', bought_on = '2026-02-20', money_ref = 'money:tx:88', inventory_ref = 'inventory:item:5', notes = ?, location = ? WHERE id = ?`, []any{private, private, al["spool"]}},
		{`UPDATE jobs SET printer_id = ?, due_on = '2026-04-01', contact_ref = 'contacts:7', price = 1500, invoice_ref = 'invoicing:invoice:3', task_ref = 'tasks:task:9',
			finished_at = '2026-03-11T10:00:00Z', notes = ? WHERE id = ?`, []any{al["printer"], private, al["job"]}},
		{`UPDATE prints SET job_id = ?, spool_id = ?, status = 'failed', fail_reason = 'adhesion', fail_note = ?, notes = ?, rating = 4, ended_at = '2026-03-10T11:00:00Z',
			inventory_ref = 'inventory:item:6', calendar_ref = 'calendar:event:2', file_name = ?, settings = ? WHERE id = ?`,
			[]any{al["job"], al["spool"], private, private, private + ".gcode", `{"layer":"` + private + `"}`, al["print"]}},
		{`UPDATE filaments SET color = '#101010' WHERE id = ?`, []any{al["filament"]}},
	} {
		if _, err := a.st.DB.ExecContext(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}

	out, raw := a.recordsAnswer("pcx_alice_records")
	if out.Format != "pocket-records/1" || out.Meta["schema_version"] != "1" || !out.Filtered || !out.Full || out.Meta["app"] != "pocket-printfarm" || out.Meta["currency"] != "EUR" {
		t.Fatalf("answer: %+v", out)
	}
	contract := a.s.records().Contract()
	seen := map[string]map[string]bool{}
	ids := map[string]map[string]bool{}
	filled := map[string]map[string]bool{}
	for _, c := range out.Changes {
		if seen[c.Kind] == nil {
			seen[c.Kind], ids[c.Kind], filled[c.Kind] = map[string]bool{}, map[string]bool{}, map[string]bool{}
		}
		ids[c.Kind][c.ID] = true
		for _, p := range core.RecordPaths(c.Record) {
			seen[c.Kind][p] = true
		}
		for k, v := range c.Record.(map[string]any) {
			if v != nil && v != "" {
				filled[c.Kind][k] = true
			}
		}
	}
	for kind, fields := range contract {
		for _, f := range fields {
			if !seen[kind][f] || !filled[kind][f] {
				t.Errorf("%s.%s is listed but not sent with a value", kind, f)
			}
		}
	}
	// only Alice's
	for kind, id := range map[string]string{"printer": "printer", "spool": "spool", "job": "job", "print": "print"} {
		if !ids[kind][al[id]] || ids[kind][bo[id]] || len(ids[kind]) != 1 {
			t.Errorf("%s: %v (alice %s, bob %s)", kind, ids[kind], al[id], bo[id])
		}
	}
	for _, bad := range []string{private, "for the shelf", "api_key", "notes", "settings", "file_name", "url"} {
		if strings.Contains(raw, bad) {
			t.Errorf("%q went out: %s", bad, raw)
		}
	}

	// pocket:records reaches the route and nothing else; move:export does not reach it
	for _, c := range []struct {
		tok, method, path string
		want              int
	}{
		{"pcx_alice_records", "GET", core.RecordsPath, 200},
		{"pcx_alice_records", "POST", core.RecordsPath, 405},
		{"pcx_alice_records", "GET", "/api/v1/export.json", 403},
		{"pcx_alice_records", "GET", "/api/v1/export.csv", 403},
		{"pcx_alice_records", "GET", core.PortablePath, 403},
		{"pcx_alice_records", "GET", "/api/v1/prints", 403},
		{"pcx_alice_records", "GET", "/api/v1/pocket/search?q=cube", 403},
		{"pcx_alice_out", "GET", core.RecordsPath, 403},
		{"pcx_alice_out", "GET", "/api/v1/export.json", 200},
		{"", "GET", core.RecordsPath, 401},
	} {
		if code, body := a.moveRaw(c.tok, c.method, c.path, "", nil); code != c.want {
			t.Errorf("%s %s %s → %d, want %d (%s)", c.tok, c.method, c.path, code, c.want, body)
		}
	}
	// a person signed in reads their own
	if got, _ := a.recordsAnswer(a.bob); got.Meta["count"].(float64) != 4 {
		t.Errorf("bob: %v", got.Meta)
	}
}

func TestRecordsOffer(t *testing.T) {
	a, fc := newCapApp(t)
	if err := a.s.registerWithCore(context.Background()); err != nil {
		t.Fatal(err)
	}
	fc.mu.Lock()
	defer fc.mu.Unlock()
	offers, _ := fc.manifest["offers"].([]any)
	for _, o := range offers {
		if o.(map[string]any)["scope"] == core.ScopeRecords {
			return
		}
	}
	t.Fatalf("no pocket:records offer in %v", offers)
}
