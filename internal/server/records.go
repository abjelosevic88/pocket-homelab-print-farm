package server

import (
	"net/http"
	"strconv"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-print-farm/internal/store"
)

// Listed fields only (docs/records.md in pocket-homelab-core): a reader that
// analyses, such as Pocket Insights, reads the person's printers, spools, queue
// and prints through GET /api/v1/pocket/records under its own scope
// pocket:records, cut down to the fields below. Never notes, why-it-failed
// notes, slicer settings, file names, photos, printer addresses or keys.

// records is the route's contract (scope, offer); the lists come from
// (*Server).records, bound to the store.
var records = &core.Records{Schema: "1"}

var recordKinds = []struct {
	kind   string
	fields []string
}{
	{"printer", []string{"id", "name", "model", "kind", "price", "bought_on", "archived", "home_ref", "created_at"}},
	{"spool", []string{"id", "filament_id", "brand", "material", "name", "color", "initial_g", "used_g", "left_g", "price", "bought_on", "opened_on",
		"archived", "money_ref", "inventory_ref", "created_at"}},
	{"job", []string{"id", "title", "model_id", "model_name", "printer_id", "printer", "material", "quantity", "done_count", "status", "due_on", "for_whom",
		"contact_ref", "price", "invoice_ref", "task_ref", "created_at", "finished_at"}},
	{"print", []string{"id", "title", "printer_id", "printer", "job_id", "model_id", "spool_id", "material", "color", "status", "fail_reason", "started_at",
		"ended_at", "seconds", "grams", "copies", "rating", "filament_cost", "power_cost", "wear_cost", "cost", "inventory_ref", "calendar_ref", "created_at"}},
}

func (s *Server) records() *core.Records {
	byID := func(n int, id func(i int) int64, v func(i int) any) map[string]any {
		out := make(map[string]any, n)
		for i := 0; i < n; i++ {
			out[strconv.FormatInt(id(i), 10)] = v(i)
		}
		return out
	}
	lists := map[string]func(r *http.Request) (map[string]any, error){
		"printer": func(r *http.Request) (map[string]any, error) {
			l, err := s.store.ListPrinters(r.Context(), actorID(r.Context()), true)
			return byID(len(l), func(i int) int64 { return l[i].ID }, func(i int) any { return l[i] }), err
		},
		"spool": func(r *http.Request) (map[string]any, error) {
			l, err := s.store.ListSpools(r.Context(), actorID(r.Context()), store.SpoolFilter{Archived: true})
			return byID(len(l), func(i int) int64 { return l[i].ID }, func(i int) any { return l[i] }), err
		},
		"job": func(r *http.Request) (map[string]any, error) {
			l, err := s.store.ListJobs(r.Context(), actorID(r.Context()))
			return byID(len(l), func(i int) int64 { return l[i].ID }, func(i int) any { return l[i] }), err
		},
		"print": func(r *http.Request) (map[string]any, error) {
			l, _, err := s.store.ListPrints(r.Context(), actorID(r.Context()), store.PrintFilter{Limit: 1000000})
			return byID(len(l), func(i int) int64 { return l[i].ID }, func(i int) any { return l[i] }), err
		},
	}
	rs := &core.Records{Schema: records.Schema,
		Meta: func(r *http.Request) (map[string]any, error) {
			st, err := s.store.GetSettings(r.Context(), actorID(r.Context()))
			if err != nil {
				return nil, err
			}
			return map[string]any{"app": "pocket-printfarm", "version": Version, "exported_at": store.Now(), "currency": st.Currency,
				"money": "minor units (cents) of the currency"}, nil
		}}
	for _, k := range recordKinds {
		rs.Kinds = append(rs.Kinds, core.RecordKind{Kind: k.kind, Fields: k.fields, List: lists[k.kind]})
	}
	return rs
}
