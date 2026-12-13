package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/proxy"
	"github.com/prasenjit/go-virtual/internal/stats"
	"github.com/prasenjit/go-virtual/internal/tracing"
)

const petsV1 = `{"openapi":"3.0.3","info":{"title":"Pets","version":"1","description":"v1 docs"},"paths":{
"/pets":{"get":{"responses":{"200":{"description":"ok"}}}},
"/pets/{id}":{
  "get":{"parameters":[{"name":"id","in":"path","required":true,"schema":{"type":"string"}}],"responses":{"200":{"description":"ok"}}},
  "delete":{"parameters":[{"name":"id","in":"path","required":true,"schema":{"type":"string"}}],"responses":{"204":{"description":"gone"}}}}}}`

// petsV2 renames {id} to {petId} on GET, removes DELETE, adds POST /pets
// and a query parameter on GET /pets.
const petsV2 = `{"openapi":"3.0.3","info":{"title":"Pets","version":"2","description":"v2 docs"},"paths":{
"/pets":{
  "get":{"parameters":[{"name":"page","in":"query","schema":{"type":"integer"}}],"responses":{"200":{"description":"ok"}}},
  "post":{"responses":{"201":{"description":"created"}}}},
"/pets/{petId}":{
  "get":{"parameters":[{"name":"petId","in":"path","required":true,"schema":{"type":"string"}}],"responses":{"200":{"description":"ok"}}}}}}`

// reimportSetup creates the v1 spec with a response on GET /pets/{id} and
// one on DELETE /pets/{id}, and returns the spec ID.
func reimportSetup(t *testing.T, a *apiClient) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"content": petsV1, "basePath": "/p"})
	spec := a.expect(a.do("POST", "/specs", string(body), ""), http.StatusCreated)
	specID := spec["id"].(string)
	get := catalogtest.OpID(specID, "GET", "/pets/{id}")
	del := catalogtest.OpID(specID, "DELETE", "/pets/{id}")
	a.expect(a.do("POST", "/operations/"+get+"/responses", `{"name":"moved","statusCode":200,"body":"moved","enabled":true}`, ""), http.StatusCreated)
	a.expect(a.do("POST", "/operations/"+del+"/responses", `{"name":"gone","statusCode":204,"enabled":true}`, ""), http.StatusCreated)
	return specID
}

func reimportBody(t *testing.T, fields map[string]any) string {
	t.Helper()
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func summaryOf(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	s, ok := body["summary"].(map[string]any)
	if !ok {
		t.Fatalf("no summary in %v", body)
	}
	return s
}

func TestReimportPreviewWritesNothing(t *testing.T) {
	cat := catalogtest.NewCatalog(t)
	a := newAPIClient(t, cat)
	specID := reimportSetup(t, a)
	before := mustSnapshotLen(t, a)
	spec := a.expect(a.do("GET", "/specs/"+specID, "", ""), http.StatusOK)

	p := a.expect(a.do("POST", "/specs/"+specID+"/reimport/preview", reimportBody(t, map[string]any{"content": petsV2}), ""), http.StatusOK)
	s := summaryOf(t, p)
	for k, want := range map[string]float64{"unchanged": 0, "modified": 1, "renamed": 1, "added": 1, "removed": 1} {
		if s[k] != want {
			t.Errorf("summary %s = %v, want %v", k, s[k], want)
		}
	}
	if !strings.HasPrefix(p["planHash"].(string), "sha256:") || p["rev"] != spec["rev"] {
		t.Fatalf("preview = %v", p)
	}
	if lost := p["lost"].(map[string]any); lost["responses"] != float64(1) {
		t.Errorf("lost = %v, want 1 response", lost)
	}
	var renamed map[string]any
	for _, e := range p["operations"].([]any) {
		if e := e.(map[string]any); e["kind"] == "renamed" {
			renamed = e
		}
	}
	if renamed == nil || renamed["attached"].(map[string]any)["responses"] != float64(1) || renamed["paramRenames"].(map[string]any)["id"] != "petId" {
		t.Fatalf("renamed entry = %v", renamed)
	}

	if after := mustSnapshotLen(t, a); after != before {
		t.Fatalf("preview wrote: %d records before, %d after", before, after)
	}
	again := a.expect(a.do("GET", "/specs/"+specID, "", ""), http.StatusOK)
	if again["rev"] != spec["rev"] || again["content"] != petsV1 {
		t.Fatal("preview changed the spec")
	}
}

func TestReimportApply(t *testing.T) {
	cat := catalogtest.NewCatalog(t)
	a := newAPIClient(t, cat)
	specID := reimportSetup(t, a)
	p := a.expect(a.do("POST", "/specs/"+specID+"/reimport/preview", reimportBody(t, map[string]any{"content": petsV2}), ""), http.StatusOK)
	rev := revOf(t, p)

	// A plan hash that does not match: 409 with the current preview.
	stale := a.expect(a.do("POST", "/specs/"+specID+"/reimport", reimportBody(t, map[string]any{"content": petsV2, "rev": rev, "planHash": "sha256:00"}), ""), http.StatusConflict)
	if stale["kind"] != "plan" || stale["preview"].(map[string]any)["planHash"] != p["planHash"] {
		t.Fatalf("plan conflict = %v", stale)
	}
	// A stale revision: the usual 409.
	a.expect(a.do("POST", "/specs/"+specID+"/reimport", reimportBody(t, map[string]any{"content": petsV2, "planHash": p["planHash"]}), quoted(rev+1)), http.StatusConflict)

	w := a.do("POST", "/specs/"+specID+"/reimport", reimportBody(t, map[string]any{"content": petsV2, "rev": rev, "planHash": p["planHash"]}), "")
	got := a.expect(w, http.StatusOK)
	if got["version"] != "2" || got["description"] != "v2 docs" || got["content"] != petsV2 {
		t.Fatalf("spec after = %v", got)
	}
	if w.Header().Get("ETag") != quoted(revOf(t, got)) || revOf(t, got) != rev+1 {
		t.Fatalf("ETag %q, rev %d", w.Header().Get("ETag"), revOf(t, got))
	}
	if summaryOf(t, got)["renamed"] != float64(1) {
		t.Fatalf("applied summary = %v", got["summary"])
	}
	orphans := got["orphanedOperations"].([]any)
	if len(orphans) != 1 || orphans[0].(map[string]any)["method"] != "DELETE" {
		t.Fatalf("orphans = %v", orphans)
	}

	// The response moved with the renamed operation and is served there.
	newGet := catalogtest.OpID(specID, "GET", "/pets/{petId}")
	if list := cat.View().Responses(newGet); len(list) != 1 || list[0].Name != "moved" {
		t.Fatalf("responses on the renamed operation = %v", list)
	}
	engine := proxy.NewEngine(cat, stats.NewCollector(), tracing.NewService(10))
	defer engine.Close()
	mock := httptest.NewRecorder()
	engine.ServeHTTP(mock, httptest.NewRequest("GET", "/p/pets/7", nil))
	if mock.Code != http.StatusOK || mock.Body.String() != "moved" {
		t.Fatalf("mock GET /p/pets/7 = %d %q", mock.Code, mock.Body.String())
	}

	// The orphan keeps its response and can be viewed.
	orphanID := catalogtest.OpID(specID, "DELETE", "/pets/{id}")
	view := a.expect(a.do("GET", "/specs/"+specID+"/orphans/"+orphanID, "", ""), http.StatusOK)
	if rs := view["responses"].([]any); len(rs) != 1 || rs[0].(map[string]any)["name"] != "gone" {
		t.Fatalf("orphan view = %v", view)
	}
	a.expect(a.do("GET", "/specs/"+specID+"/orphans/nope", "", ""), http.StatusNotFound)
}

func TestReimportKeepsEditedTitle(t *testing.T) {
	a := newAPIClient(t, catalogtest.NewCatalog(t))
	specID := reimportSetup(t, a)
	a.expect(a.do("PUT", "/specs/"+specID, `{"name":"My pets","description":"mine"}`, ""), http.StatusOK)
	v2 := strings.Replace(petsV2, `"title":"Pets"`, `"title":"Pets API"`, 1)
	got := a.expect(a.do("POST", "/specs/"+specID+"/reimport", reimportBody(t, map[string]any{"content": v2}), ""), http.StatusOK)
	if got["name"] != "My pets" || got["description"] != "mine" || got["version"] != "2" {
		t.Fatalf("spec after = %v", got)
	}

	// Without changes by the user, the title follows the document; with
	// updateInfo false, nothing does.
	a2 := newAPIClient(t, catalogtest.NewCatalog(t))
	id2 := reimportSetup(t, a2)
	got = a2.expect(a2.do("POST", "/specs/"+id2+"/reimport", reimportBody(t, map[string]any{"content": v2}), ""), http.StatusOK)
	if got["name"] != "Pets API" || got["description"] != "v2 docs" {
		t.Fatalf("spec after = %v, want the new title and description", got)
	}
	v3 := strings.Replace(strings.Replace(v2, `"version":"2"`, `"version":"3"`, 1), `"title":"Pets API"`, `"title":"Pets v3"`, 1)
	got = a2.expect(a2.do("POST", "/specs/"+id2+"/reimport", reimportBody(t, map[string]any{"content": v3, "updateInfo": false}), ""), http.StatusOK)
	if got["version"] != "2" || got["name"] != "Pets API" {
		t.Fatalf("updateInfo false changed %v", got)
	}
}

func TestReimportRemovedPolicyDelete(t *testing.T) {
	cat := catalogtest.NewCatalog(t)
	a := newAPIClient(t, cat)
	specID := reimportSetup(t, a)
	del := catalogtest.OpID(specID, "DELETE", "/pets/{id}")
	resp := cat.View().Responses(del)[0]
	a.expect(a.do("POST", "/operations/"+del+"/validations", `{"name":"auth","enabled":true}`, ""), http.StatusCreated)
	a.expect(a.do("POST", "/operations/"+del+"/responses/"+resp.ID+"/mappings", `{"collectionName":"c","operation":"find-one","outputKey":"o"}`, ""), http.StatusCreated)

	got := a.expect(a.do("POST", "/specs/"+specID+"/reimport", reimportBody(t, map[string]any{"content": petsV2, "removedPolicy": "delete"}), ""), http.StatusOK)
	if len(got["orphanedOperations"].([]any)) != 0 {
		t.Fatalf("orphans = %v", got["orphanedOperations"])
	}
	v := cat.View()
	if _, ok := v.Response(resp.ID); ok {
		t.Error("response of a removed operation kept")
	}
	if len(v.Validations(models.Scope{OperationID: del})) != 0 || len(v.Mappings(models.ResponseScope(resp.ID))) != 0 {
		t.Error("configuration of a removed operation kept")
	}
}

func TestReimportOverridesAndErrors(t *testing.T) {
	cat := catalogtest.NewCatalog(t)
	a := newAPIClient(t, cat)
	specID := reimportSetup(t, a)
	path := "/specs/" + specID + "/reimport"
	oldGet := catalogtest.OpID(specID, "GET", "/pets/{id}")
	del := catalogtest.OpID(specID, "DELETE", "/pets/{id}")

	a.expect(a.do("POST", path, `{"content":"not a spec"}`, ""), http.StatusBadRequest)
	a.expect(a.do("POST", path, `{}`, ""), http.StatusBadRequest)
	a.expect(a.do("POST", path, reimportBody(t, map[string]any{"content": petsV2, "removedPolicy": "drop"}), ""), http.StatusBadRequest)
	a.expect(a.do("POST", path, reimportBody(t, map[string]any{"content": petsV2, "rejectRenames": []string{"nope"}}), ""), http.StatusBadRequest)
	a.expect(a.do("POST", "/specs/nope/reimport/preview", reimportBody(t, map[string]any{"content": petsV2}), ""), http.StatusNotFound)

	// Reject the automatic rename, and pair DELETE /pets/{id} with the new
	// GET /pets/{petId} by hand instead.
	ov := map[string]any{
		"content":       petsV2,
		"rejectRenames": []string{oldGet},
		"renames":       []map[string]string{{"fromId": del, "toMethod": "GET", "toPath": "/pets/{petId}"}},
	}
	p := a.expect(a.do("POST", "/specs/"+specID+"/reimport/preview", reimportBody(t, ov), ""), http.StatusOK)
	if s := summaryOf(t, p); s["renamed"] != float64(1) || s["removed"] != float64(1) {
		t.Fatalf("summary = %v", s)
	}
	ov["planHash"] = p["planHash"]
	a.expect(a.do("POST", path, reimportBody(t, ov), ""), http.StatusOK)
	newGet := catalogtest.OpID(specID, "GET", "/pets/{petId}")
	if list := cat.View().Responses(newGet); len(list) != 1 || list[0].Name != "gone" {
		t.Fatalf("responses on GET /pets/{petId} = %v", list)
	}
	if _, _, ok := cat.View().Orphan(oldGet); !ok {
		t.Fatal("rejected rename did not leave an orphan")
	}
}

func TestOrphanReattachAndDelete(t *testing.T) {
	cat := catalogtest.NewCatalog(t)
	a := newAPIClient(t, cat)
	specID := reimportSetup(t, a)
	got := a.expect(a.do("POST", "/specs/"+specID+"/reimport", reimportBody(t, map[string]any{"content": petsV2}), ""), http.StatusOK)
	rev := revOf(t, got)
	orphanID := catalogtest.OpID(specID, "DELETE", "/pets/{id}")
	target := catalogtest.OpID(specID, "POST", "/pets")
	base := "/specs/" + specID + "/orphans/" + orphanID

	a.expect(a.do("POST", base+"/reattach", `{}`, ""), http.StatusBadRequest)
	a.expect(a.do("POST", base+"/reattach", `{"operationId":"nope"}`, ""), http.StatusBadRequest)
	a.expect(a.do("POST", base+"/reattach", `{"operationId":"`+target+`","rev":`+strconv.FormatInt(rev+5, 10)+`}`, ""), http.StatusConflict)
	got = a.expect(a.do("POST", base+"/reattach", `{"operationId":"`+target+`"}`, quoted(rev)), http.StatusOK)
	if len(got["orphanedOperations"].([]any)) != 0 {
		t.Fatalf("orphans = %v", got["orphanedOperations"])
	}
	if list := cat.View().Responses(target); len(list) != 1 || list[0].Name != "gone" {
		t.Fatalf("responses on POST /pets = %v", list)
	}
	a.expect(a.do("POST", base+"/reattach", `{"operationId":"`+target+`"}`, ""), http.StatusNotFound)

	// Remove POST /pets again, orphaning it, then delete the orphan.
	a.expect(a.do("POST", "/specs/"+specID+"/reimport", reimportBody(t, map[string]any{"content": petsV1}), ""), http.StatusOK)
	if _, _, ok := cat.View().Orphan(target); !ok {
		t.Fatal("POST /pets not orphaned")
	}
	a.expect(a.do("DELETE", "/specs/"+specID+"/orphans/"+target+"?rev=1", "", ""), http.StatusConflict)
	got = a.expect(a.do("DELETE", "/specs/"+specID+"/orphans/"+target, "", ""), http.StatusOK)
	if len(got["orphanedOperations"].([]any)) != 0 || len(cat.View().Responses(target)) != 0 {
		t.Fatalf("orphan not deleted: %v", got["orphanedOperations"])
	}
}

// mustSnapshotLen counts the catalog's records through the API's catalog.
func mustSnapshotLen(t *testing.T, a *apiClient) int {
	t.Helper()
	snap, err := a.cat.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range snap.Records {
		n += int(r.Rev)
	}
	return n
}

// TestReimportRewritePathParams renames {id} to {petId} with and without
// rewritePathParams, on a response whose condition and body read {id}.
func TestReimportRewritePathParams(t *testing.T) {
	for _, rewrite := range []bool{false, true} {
		cat := catalogtest.NewCatalog(t)
		a := newAPIClient(t, cat)
		body, _ := json.Marshal(map[string]string{"content": petsV1, "basePath": "/p"})
		specID := a.expect(a.do("POST", "/specs", string(body), ""), http.StatusCreated)["id"].(string)
		get := catalogtest.OpID(specID, "GET", "/pets/{id}")
		resp := a.expect(a.do("POST", "/operations/"+get+"/responses",
			`{"name":"seven","statusCode":200,"enabled":true,"body":"pet {{.Path.id}}","conditions":[{"source":"path","key":"id","operator":"eq","value":"7"}]}`, ""), http.StatusCreated)

		p := a.expect(a.do("POST", "/specs/"+specID+"/reimport/preview", reimportBody(t, map[string]any{"content": petsV2}), ""), http.StatusOK)
		ws := p["warnings"].([]any)
		if len(ws) != 1 {
			t.Fatalf("warnings = %v", ws)
		}
		w := ws[0].(map[string]any)
		refs := w["refs"].([]any)
		if w["kind"] != "staleParamRef" || w["param"] != "id" || w["renamedTo"] != "petId" || len(refs) != 2 || refs[0].(map[string]any)["id"] != resp["id"] {
			t.Fatalf("warning = %v", w)
		}

		got := a.expect(a.do("POST", "/specs/"+specID+"/reimport", reimportBody(t, map[string]any{
			"content": petsV2, "rev": revOf(t, p), "planHash": p["planHash"], "rewritePathParams": rewrite,
		}), ""), http.StatusOK)
		wantRewritten := 0.0
		if rewrite {
			wantRewritten = 1
		}
		if got["rewritten"] != wantRewritten {
			t.Fatalf("rewrite %v: rewritten = %v", rewrite, got["rewritten"])
		}

		engine := proxy.NewEngine(cat, stats.NewCollector(), tracing.NewService(10))
		mock := httptest.NewRecorder()
		engine.ServeHTTP(mock, httptest.NewRequest("GET", "/p/pets/7", nil))
		engine.Close()
		if served := mock.Body.String() == "pet 7"; served != rewrite {
			t.Errorf("rewrite %v: GET /p/pets/7 = %d %q", rewrite, mock.Code, mock.Body.String())
		}
		if rewrite {
			// Nothing is left to warn about.
			again := a.expect(a.do("POST", "/specs/"+specID+"/reimport/preview", reimportBody(t, map[string]any{"content": petsV2}), ""), http.StatusOK)
			if ws := again["warnings"].([]any); len(ws) != 0 {
				t.Errorf("warnings after rewrite = %v", ws)
			}
		}
	}
}

func TestReimportServerWarning(t *testing.T) {
	a := newAPIClient(t, catalogtest.NewCatalog(t))
	withServer := func(url string) string {
		return strings.Replace(petsV1, `"paths":`, `"servers":[{"url":"`+url+`"}],"paths":`, 1)
	}
	body, _ := json.Marshal(map[string]string{"content": withServer("https://a.example"), "basePath": "/p"})
	specID := a.expect(a.do("POST", "/specs", string(body), ""), http.StatusCreated)["id"].(string)

	p := a.expect(a.do("POST", "/specs/"+specID+"/reimport/preview", reimportBody(t, map[string]any{"content": withServer("https://b.example")}), ""), http.StatusOK)
	ws := p["warnings"].([]any)
	if len(ws) != 1 || ws[0].(map[string]any)["kind"] != "serverUrlChanged" || !strings.Contains(ws[0].(map[string]any)["message"].(string), `kept as "https://a.example"`) {
		t.Fatalf("warnings = %v", ws)
	}
	got := a.expect(a.do("POST", "/specs/"+specID+"/reimport", reimportBody(t, map[string]any{"content": withServer("https://b.example"), "planHash": p["planHash"]}), ""), http.StatusOK)
	if got["backendUri"] != "https://a.example" {
		t.Fatalf("backend URI = %v", got["backendUri"])
	}
}

// TestReimportUndo re-imports the previous content to undo an update: the
// renamed operation's configuration moves back, and the orphan is restored.
func TestReimportUndo(t *testing.T) {
	cat := catalogtest.NewCatalog(t)
	a := newAPIClient(t, cat)
	specID := reimportSetup(t, a)
	if spec := a.expect(a.do("GET", "/specs/"+specID, "", ""), http.StatusOK); spec["previousContent"] != "" || spec["previousContentAt"] != nil {
		t.Fatalf("new spec has previous content: %v", spec)
	}

	got := a.expect(a.do("POST", "/specs/"+specID+"/reimport", reimportBody(t, map[string]any{"content": petsV2}), ""), http.StatusOK)
	if got["previousContent"] != petsV1 || got["previousContentAt"] == nil {
		t.Fatalf("after update: previousContent %v, at %v", got["previousContent"], got["previousContentAt"])
	}
	if list := a.do("GET", "/specs", "", ""); list.Code != http.StatusOK || strings.Contains(list.Body.String(), `"previousContent":`) {
		t.Fatalf("spec list: %d, includes previous content: %v", list.Code, strings.Contains(list.Body.String(), `"previousContent":`))
	}

	// Undo: re-import the previous content.
	p := a.expect(a.do("POST", "/specs/"+specID+"/reimport/preview", reimportBody(t, map[string]any{"content": got["previousContent"]}), ""), http.StatusOK)
	if s := summaryOf(t, p); s["renamed"] != float64(1) || s["restored"] != float64(1) || s["removed"] != float64(1) {
		t.Fatalf("undo summary = %v", s)
	}
	undone := a.expect(a.do("POST", "/specs/"+specID+"/reimport", reimportBody(t, map[string]any{"content": petsV1, "planHash": p["planHash"]}), ""), http.StatusOK)
	if undone["content"] != petsV1 || undone["previousContent"] != petsV2 || undone["version"] != "1" {
		t.Fatalf("after undo: %v", undone)
	}
	if orphans := undone["orphanedOperations"].([]any); len(orphans) != 0 {
		t.Fatalf("orphans after undo = %v", orphans)
	}
	for path, name := range map[string]string{"GET /pets/{id}": "moved", "DELETE /pets/{id}": "gone"} {
		method, p, _ := strings.Cut(path, " ")
		if list := cat.View().Responses(catalogtest.OpID(specID, method, p)); len(list) != 1 || list[0].Name != name {
			t.Errorf("%s responses after undo = %v", path, list)
		}
	}

	// Re-importing the same content keeps the previous content.
	same := a.expect(a.do("POST", "/specs/"+specID+"/reimport", reimportBody(t, map[string]any{"content": petsV1}), ""), http.StatusOK)
	if same["previousContent"] != petsV2 {
		t.Fatalf("same content replaced previous content: %v", same["previousContent"])
	}
}
