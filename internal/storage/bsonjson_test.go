package storage

import (
	"encoding/json"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/prasenjit/go-virtual/internal/models"
)

// roundTrip stores data the way the MongoDB backend does and reads it back.
func roundTrip(t *testing.T, data []byte) (out []byte, asDoc bool) {
	t.Helper()
	v := encodeData(data)
	_, asDoc = v.(bson.D)
	raw, err := bson.Marshal(bson.D{{Key: "data", Value: v}})
	if err != nil {
		t.Fatalf("bson.Marshal: %v", err)
	}
	out, err = decodeData(bson.Raw(raw).Lookup("data"))
	if err != nil {
		t.Fatalf("decodeData: %v", err)
	}
	return out, asDoc
}

func TestBSONRoundTripModels(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 30, 0, 123456789, time.UTC)
	yes := true
	def := "fallback"
	tree := &models.ConditionNode{Operator: "AND", Children: []*models.ConditionNode{
		{Condition: &models.Condition{Source: "header", Key: "X-Id", Operator: "eq", Value: "<b>&amp;"}},
		{Operator: "NOT", Children: []*models.ConditionNode{{Condition: &models.Condition{Source: "body", Key: "$.items[0].price", Operator: "gt", Value: "9.5"}}}},
	}}
	entities := []models.Entity{
		&models.Spec{ID: "s1", Name: "Pets", Content: "openapi: 3.0.0\npaths:\n  /p:\n    $ref: '#/x'\n", BasePath: "/v1", Enabled: true, CreatedAt: now, UpdatedAt: now, Rev: 3},
		&models.OperationSettings{ID: "op1", SpecID: "s1", SignatureConfig: &models.SignatureConfig{PathParams: []string{"id"}, IncludeBody: &yes, BodyJsonPaths: []string{"$.a.b"}}, Rev: 1},
		&models.ResponseConfig{ID: "r1", OperationID: "op1", SpecID: "s1", Name: "ok", Priority: -2, Conditions: []models.Condition{{Source: "query", Key: "q", Operator: "regex", Value: `^\d+$`}},
			ConditionTree: tree, StatusCode: 200, Headers: map[string]string{"Content-Type": "application/json", "X-Unicode": "é—✓\u2028"}, Body: `{"price": 1.0, "n": 12345678901234567890}`, Delay: 1500, Enabled: true,
			CollectionResponse: &models.CollectionResponseConfig{Overrides: []models.FieldOverride{
				{TargetPath: "a", Value: models.ValueBinding{Source: "literal", Value: json.RawMessage(`1.0`)}},
				{TargetPath: "b", Value: models.ValueBinding{Source: "literal", Value: json.RawMessage(`{"$oid":"x","a.b":[1,2.5,-0.001,1e21,true,null]}`)}},
				{TargetPath: "c", Value: models.ValueBinding{Source: "request", Key: "body.x", DefaultValue: json.RawMessage(`12345678901234567890`)}},
			}}, Rev: 2},
		&models.Script{ID: "sc1", Name: "calc", Source: "def main(ctx):\n    return {\"x\": 1.5}\n", Enabled: true, CreatedAt: now, Rev: 9},
		&models.ScriptBinding{ID: "b1", ResponseConfigID: "r1", ScriptID: "sc1", OutputKey: "calc", Order: 2, Rev: 1},
		&models.CollectionMapping{ID: "m1", OperationID: "op1", CollectionName: "pets", Name: "find", Operation: "find-one",
			FilterRules: []models.FieldMappingRule{{TargetField: "id", SourceType: "path", SourceKey: "id", DefaultValue: &def}}, OutputKey: "pet", Order: 1, Enabled: true, Rev: 4},
		&models.ValidationRule{ID: "v1", SpecID: "s1", Name: "auth", ConditionTree: tree, OnSuccess: map[string]string{"msg": "ok"}, OnFailure: map[string]string{"a.b": "dotted key"}, CreatedAt: now, Rev: 1},
		&models.Tag{Name: "default", Rev: 1},
		&models.AIScenario{ID: "ai1", Name: "Slow", Instructions: "Respond slowly, with \"quotes\" and \\ backslashes", StatusCode: 503, Enabled: true, Rev: 2},
	}
	for _, e := range entities {
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := roundTrip(t, data)
		if string(out) != string(data) {
			t.Errorf("%s changed in the round trip:\n got %s\nwant %s", e.EntityKind(), out, data)
		}
	}
}

func TestBSONPrefersDocuments(t *testing.T) {
	for _, s := range []string{
		`{}`,
		`{"a":1,"b":-2.5,"c":[],"d":{},"e":null,"f":true,"g":"x"}`,
		`{"z":1,"a":2}`, // key order is kept
		`{"t":"2026-12-12T10:30:00.123456789Z","big":9223372036854775807,"f":1e+21,"tiny":1e-7}`,
		`{"html":"\u003cb\u003e \u0026"}`,
		`{"a":-0}`,
	} {
		out, asDoc := roundTrip(t, []byte(s))
		if !asDoc {
			t.Errorf("%s stored as text, want a document", s)
		}
		if string(out) != s {
			t.Errorf("round trip %s -> %s", s, out)
		}
	}
}

func TestBSONFallsBackToText(t *testing.T) {
	for _, s := range []string{
		`{"a":1.0}`,
		`{"a":12345678901234567890}`,
		`{"a":1E2}`,
		`{"$oid":"x"}`,
		`{"a":{"$set":1}}`,
		`{"a.b":1}`,
		`{"":1}`,
		`{"a\u0000b":1}`,
		`{"a": 1}`,      // not compact
		`{"a":"<b>"}`,   // encoding/json would escape < and >
		`{"a":"\/"}`,    // escape encoding/json does not write
		`{"a":1,"a":2}`, // duplicate keys
		`[1,2]`,
		`"text"`,
		`42`,
		`null`,
	} {
		out, asDoc := roundTrip(t, []byte(s))
		if asDoc {
			t.Errorf("%s stored as a document, want text", s)
		}
		if string(out) != s {
			t.Errorf("round trip %s -> %s", s, out)
		}
	}
}

func TestDecodeDataRejectsOtherTypes(t *testing.T) {
	for name, v := range map[string]any{
		"int":      int32(5),
		"bad text": "{nope",
	} {
		raw, _ := bson.Marshal(bson.D{{Key: "data", Value: v}})
		if _, err := decodeData(bson.Raw(raw).Lookup("data")); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	raw, _ := bson.Marshal(bson.D{{Key: "data", Value: bson.D{{Key: "when", Value: bson.DateTime(0)}}}})
	if _, err := decodeData(bson.Raw(raw).Lookup("data")); err == nil {
		t.Error("date inside a document: no error")
	}
}
