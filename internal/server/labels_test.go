package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
	"github.com/taoskydrunk/4pmsave/internal/db/dbtest"
)

func TestFiltersAndLabels(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	h := (&Server{DB: d, Platforms: []string{"tiktok", "instagram"}, Downloads: nopEnqueuer{}}).Handler()
	day := func(s string) time.Time {
		t, _ := time.ParseInLocation(time.DateOnly, s, time.Local)
		return t.Add(12 * time.Hour)
	}
	ids, _, err := d.UpsertItems(ctx, []db.Item{
		{Platform: "tiktok", ExternalID: "1", URL: "u1", Author: "Alice", PostedAt: day("2026-12-01")},
		{Platform: "tiktok", ExternalID: "2", URL: "u2", Author: "bob", PostedAt: day("2026-12-05")},
		{Platform: "instagram", ExternalID: "3", URL: "u3", Author: "alice", PostedAt: day("2026-12-10")},
	})
	if err != nil {
		t.Fatal(err)
	}
	list := func(query string) []db.Item {
		t.Helper()
		rr := call(t, h, "GET", "/api/items?"+query, "")
		if rr.Code != 200 {
			t.Fatalf("%s: %d %s", query, rr.Code, rr.Body)
		}
		var res struct{ Items []db.Item }
		json.Unmarshal(rr.Body.Bytes(), &res)
		return res.Items
	}
	ext := func(items []db.Item) (out string) {
		for _, it := range items {
			out += it.ExternalID
		}
		return
	}
	for q, want := range map[string]string{
		"author=%40ALICE":                           "31",
		"author=alice&platform=tiktok":              "1",
		"from=2026-12-05":                           "32",
		"to=2026-12-05":                             "21", // to includes the whole day
		"from=2026-12-02&to=2026-12-09":             "2",
		"from=2026-12-01&to=2026-12-10&sort=oldest": "123",
	} {
		if got := ext(list(q)); got != want {
			t.Errorf("%s: got %q want %q", q, got, want)
		}
	}
	if rr := call(t, h, "GET", "/api/items?from=12/01/2026", ""); rr.Code != http.StatusBadRequest {
		t.Errorf("bad date: %d", rr.Code)
	}

	// labels: add by name (created on first use, case-insensitive), filter, rename, delete
	item := strconv.FormatInt(ids[0], 10)
	rr := call(t, h, "POST", "/api/items/"+item+"/labels", `{"name":"  Funny   cats "}`)
	var it db.Item
	json.Unmarshal(rr.Body.Bytes(), &it)
	if rr.Code != 200 || len(it.Labels) != 1 || it.Labels[0].Name != "Funny cats" {
		t.Fatalf("add label: %d %s", rr.Code, rr.Body)
	}
	label := it.Labels[0].ID
	call(t, h, "POST", "/api/items/"+strconv.FormatInt(ids[2], 10)+"/labels", `{"name":"funny CATS"}`)
	if rr := call(t, h, "POST", "/api/items/"+item+"/labels", `{"name":" "}`); rr.Code != http.StatusBadRequest {
		t.Errorf("empty label: %d", rr.Code)
	}
	if rr := call(t, h, "POST", "/api/items/999999/labels", `{"name":"x"}`); rr.Code != http.StatusNotFound {
		t.Errorf("missing item: %d", rr.Code)
	}
	ls := strconv.FormatInt(label, 10)
	if got := ext(list("label=" + ls)); got != "31" {
		t.Errorf("label filter: %q", got)
	}
	if got := ext(list("label=none")); got != "2" {
		t.Errorf("no label: %q", got)
	}
	labels, _ := d.ListLabels(ctx)
	if len(labels) != 1 || labels[0].Count != 2 {
		t.Fatalf("labels: %+v", labels)
	}
	call(t, h, "POST", "/api/labels", `{"name":"Later"}`)
	if rr := call(t, h, "PATCH", "/api/labels/"+ls, `{"name":"later"}`); rr.Code != http.StatusConflict {
		t.Errorf("rename to existing: %d", rr.Code)
	}
	if rr := call(t, h, "PATCH", "/api/labels/"+ls, `{"name":"Cats"}`); rr.Code != 200 {
		t.Errorf("rename: %d", rr.Code)
	}
	rr = call(t, h, "DELETE", "/api/items/"+item+"/labels/"+ls, "")
	json.Unmarshal(rr.Body.Bytes(), &it)
	if rr.Code != 200 || len(it.Labels) != 0 {
		t.Fatalf("remove: %d %s", rr.Code, rr.Body)
	}
	if rr := call(t, h, "DELETE", "/api/labels/"+ls, ""); rr.Code != http.StatusNoContent {
		t.Errorf("delete: %d", rr.Code)
	}
	if got := ext(list("label=none")); got != "321" {
		t.Errorf("after delete, items stay: %q", got)
	}

	rr = call(t, h, "GET", "/api/authors", "")
	var au struct{ Authors []string }
	json.Unmarshal(rr.Body.Bytes(), &au)
	if len(au.Authors) != 3 {
		t.Errorf("authors: %v", au.Authors)
	}
}
