//go:build !unit

package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/models"
)

const mongoStatesCollection = "states"

// stateDoc is one instance in MongoDB. The instance itself is kept as JSON in
// Data, so its numbers and nulls read back exactly as written; the other
// fields exist to query on.
type stateDoc struct {
	ID        string     `bson:"_id"`
	MachineID string     `bson:"machineId"`
	Scope     string     `bson:"scope"`
	Key       string     `bson:"key"`
	State     string     `bson:"state"`
	Version   int64      `bson:"version"`
	ExpiresAt *time.Time `bson:"expiresAt,omitempty"`
	Data      string     `bson:"data"`
}

// MongoStateBackend keeps state machine instances in the collection
// <prefix>states, one document per instance. Compare-and-set is a filter on
// the version, so it holds across server instances sharing the database.
type MongoStateBackend struct {
	col    *mongo.Collection
	client *mongo.Client // set when the backend owns its connection
	now    func() time.Time
}

// NewMongoStateBackend returns an instance store on the database db.
func NewMongoStateBackend(db *mongo.Database, prefix string) *MongoStateBackend {
	return &MongoStateBackend{col: db.Collection(prefix + mongoStatesCollection), now: time.Now}
}

// NewMongoStateBackendFromConfig connects to MongoDB using cfg.
func NewMongoStateBackendFromConfig(cfg config.MongoConfig) (*MongoStateBackend, error) {
	if cfg.URI == "" {
		return nil, fmt.Errorf("mongo state backend: URI must not be empty")
	}
	timeout := time.Duration(cfg.ConnectTimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	client, err := mongo.Connect(options.Client().ApplyURI(cfg.URI).SetConnectTimeout(timeout))
	if err != nil {
		return nil, fmt.Errorf("mongo state backend: connect: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, fmt.Errorf("mongo state backend: ping: %w", err)
	}
	b := NewMongoStateBackend(client.Database(cfg.Database), cfg.CollectionPrefix)
	b.client = client
	return b, nil
}

// Close disconnects a backend made by NewMongoStateBackendFromConfig.
func (m *MongoStateBackend) Close() error {
	if m.client == nil {
		return nil
	}
	return m.client.Disconnect(context.Background())
}

// EnsureStateIndexes connects with cfg and creates the instance store's
// indexes. It is for "go-virtual init" and "serve --setup".
func EnsureStateIndexes(ctx context.Context, cfg config.MongoConfig) error {
	b, err := NewMongoStateBackendFromConfig(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = b.Close() }()
	return b.EnsureIndexes(ctx)
}

// EnsureIndexes creates the indexes List, counts and the expiry sweep use,
// and a TTL index on expiresAt. Like the config index it is run by
// "go-virtual init" or "serve --setup", never at normal startup; everything
// works without it.
func (m *MongoStateBackend) EnsureIndexes(ctx context.Context) error {
	_, err := m.col.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "machineId", Value: 1}, {Key: "key", Value: 1}, {Key: "scope", Value: 1}}},
		{Keys: bson.D{{Key: "scope", Value: 1}}},
		{Keys: bson.D{{Key: "expiresAt", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)},
	})
	return err
}

func stateDocID(machineID, scope, key string) string {
	// Hashing keeps the ID unambiguous whatever the parts contain.
	return machineID + "/" + hashName(scope, key)
}

func (m *MongoStateBackend) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 10*time.Second)
}

// liveState is the filter part that hides expired instances.
func liveState(now time.Time) bson.D {
	return bson.D{{Key: "$or", Value: bson.A{
		bson.D{{Key: "expiresAt", Value: nil}},
		bson.D{{Key: "expiresAt", Value: bson.D{{Key: "$gt", Value: now}}}},
	}}}
}

func allOf(parts ...bson.D) bson.D {
	all := bson.A{}
	for _, p := range parts {
		all = append(all, p)
	}
	return bson.D{{Key: "$and", Value: all}}
}

func decodeStateDoc(d *stateDoc) (*models.StateInstance, error) {
	var inst models.StateInstance
	if err := json.Unmarshal([]byte(d.Data), &inst); err != nil {
		return nil, fmt.Errorf("mongo state backend: instance %s: %w", d.ID, err)
	}
	return &inst, nil
}

func (m *MongoStateBackend) Get(machineID, scope, key string) (*models.StateInstance, bool, error) {
	ctx, cancel := m.ctx()
	defer cancel()
	var d stateDoc
	err := m.col.FindOne(ctx, allOf(bson.D{{Key: "_id", Value: stateDocID(machineID, scope, key)}}, liveState(m.now()))).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	inst, err := decodeStateDoc(&d)
	return inst, err == nil, err
}

func (m *MongoStateBackend) CompareAndSwap(inst *models.StateInstance, expected int64) error {
	if err := checkSwap(inst, expected); err != nil {
		return err
	}
	data, err := json.Marshal(inst)
	if err != nil {
		return err
	}
	id := stateDocID(inst.MachineID, inst.Scope, inst.Key)
	doc := stateDoc{
		ID: id, MachineID: inst.MachineID, Scope: inst.Scope, Key: inst.Key,
		State: inst.State, Version: inst.Version, ExpiresAt: inst.ExpiresAt, Data: string(data),
	}
	ctx, cancel := m.ctx()
	defer cancel()
	now := m.now()

	if expected == 0 {
		// An expired instance counts as missing: clear it out of the way.
		if _, err := m.col.DeleteOne(ctx, bson.D{{Key: "_id", Value: id}, {Key: "expiresAt", Value: bson.D{{Key: "$lte", Value: now}}}}); err != nil {
			return err
		}
		_, err := m.col.InsertOne(ctx, doc)
		if mongo.IsDuplicateKeyError(err) {
			return ErrVersionConflict
		}
		return err
	}
	res, err := m.col.ReplaceOne(ctx, allOf(bson.D{{Key: "_id", Value: id}, {Key: "version", Value: expected}}, liveState(now)), doc)
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return ErrVersionConflict
	}
	return nil
}

func (m *MongoStateBackend) Touch(machineID, scope, key string, expiresAt time.Time) error {
	ctx, cancel := m.ctx()
	defer cancel()
	id := stateDocID(machineID, scope, key)
	var d stateDoc
	err := m.col.FindOne(ctx, allOf(bson.D{{Key: "_id", Value: id}}, liveState(m.now()))).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil
	}
	if err != nil {
		return err
	}
	inst, err := decodeStateDoc(&d)
	if err != nil {
		return err
	}
	inst.ExpiresAt = &expiresAt
	data, err := json.Marshal(inst)
	if err != nil {
		return err
	}
	// Only if nothing changed it meanwhile: a newer version has its own expiry.
	_, err = m.col.UpdateOne(ctx, bson.D{{Key: "_id", Value: id}, {Key: "version", Value: d.Version}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "expiresAt", Value: expiresAt}, {Key: "data", Value: string(data)}}}})
	return err
}

func (m *MongoStateBackend) Delete(machineID, scope, key string) error {
	ctx, cancel := m.ctx()
	defer cancel()
	_, err := m.col.DeleteOne(ctx, bson.D{{Key: "_id", Value: stateDocID(machineID, scope, key)}})
	return err
}

func (m *MongoStateBackend) List(machineID string, filter StateFilter, cursor string, limit int) ([]*models.StateInstance, string, error) {
	cur, err := decodeCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	limit = clampLimit(limit)
	q := bson.D{{Key: "machineId", Value: machineID}}
	if filter.Scope != "" {
		q = append(q, bson.E{Key: "scope", Value: filter.Scope})
	}
	if filter.State != "" {
		q = append(q, bson.E{Key: "state", Value: filter.State})
	}
	parts := []bson.D{q, liveState(m.now())}
	if filter.KeyPrefix != "" {
		parts = append(parts, bson.D{{Key: "key", Value: bson.D{{Key: "$regex", Value: "^" + regexp.QuoteMeta(filter.KeyPrefix)}}}})
	}
	if cur != nil {
		parts = append(parts, bson.D{{Key: "$or", Value: bson.A{
			bson.D{{Key: "key", Value: bson.D{{Key: "$gt", Value: cur.Key}}}},
			bson.D{{Key: "key", Value: cur.Key}, {Key: "scope", Value: bson.D{{Key: "$gt", Value: cur.Scope}}}},
		}}})
	}
	ctx, cancel := m.ctx()
	defer cancel()
	opts := options.Find().SetSort(bson.D{{Key: "key", Value: 1}, {Key: "scope", Value: 1}}).SetLimit(int64(limit + 1))
	c, err := m.col.Find(ctx, allOf(parts...), opts)
	if err != nil {
		return nil, "", err
	}
	var docs []stateDoc
	if err := c.All(ctx, &docs); err != nil {
		return nil, "", err
	}
	var out []*models.StateInstance
	for i := range docs {
		inst, err := decodeStateDoc(&docs[i])
		if err != nil {
			return nil, "", err
		}
		out = append(out, inst)
	}
	if len(out) <= limit {
		return out, "", nil
	}
	out = out[:limit]
	return out, encodeCursor(out[limit-1]), nil
}

func (m *MongoStateBackend) CountByState(machineID, scope string) (map[string]int, error) {
	q := bson.D{{Key: "machineId", Value: machineID}}
	if scope != "" {
		q = append(q, bson.E{Key: "scope", Value: scope})
	}
	ctx, cancel := m.ctx()
	defer cancel()
	c, err := m.col.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: allOf(q, liveState(m.now()))}},
		{{Key: "$group", Value: bson.D{{Key: "_id", Value: "$state"}, {Key: "n", Value: bson.D{{Key: "$sum", Value: 1}}}}}},
	})
	if err != nil {
		return nil, err
	}
	var rows []struct {
		State string `bson:"_id"`
		N     int    `bson:"n"`
	}
	if err := c.All(ctx, &rows); err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, r := range rows {
		out[r.State] = r.N
	}
	return out, nil
}

func (m *MongoStateBackend) DeleteScope(scope string) error {
	ctx, cancel := m.ctx()
	defer cancel()
	_, err := m.col.DeleteMany(ctx, bson.D{{Key: "scope", Value: scope}})
	return err
}

func (m *MongoStateBackend) DeleteMachine(machineID string) error {
	ctx, cancel := m.ctx()
	defer cancel()
	_, err := m.col.DeleteMany(ctx, bson.D{{Key: "machineId", Value: machineID}})
	return err
}

func (m *MongoStateBackend) SweepExpired(now time.Time) (int, error) {
	ctx, cancel := m.ctx()
	defer cancel()
	res, err := m.col.DeleteMany(ctx, bson.D{{Key: "expiresAt", Value: bson.D{{Key: "$lte", Value: now}}}})
	if err != nil {
		return 0, err
	}
	return int(res.DeletedCount), nil
}

var _ StateBackend = (*MongoStateBackend)(nil)
