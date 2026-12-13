//go:build !unit

package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/logging"
	"github.com/prasenjit/go-virtual/internal/models"
)

// MongoSchemaVersion is the document layout version kept in the meta document.
const MongoSchemaVersion = 1

const (
	// MongoConfigCollection is the collection name, after the configured
	// prefix, that holds every record.
	MongoConfigCollection = "config"

	mongoMetaID   = "meta"
	mongoMetaKind = "_meta"
)

// oldMongoCollections are the per-entity collections of the layout before
// schema version 1. Finding any of them without a meta document means the
// database holds old data, which is not migrated.
var oldMongoCollections = []string{
	"specs", "operations", "responses", "scripts", "ai_scenarios",
	"script_bindings", "tags", "collection_mappings", "validations",
}

// MongoBackend stores records in one MongoDB collection, one document per
// record:
//
//	{ _id: "<kind>/<id>", kind: "<kind>", rev: <int64>, data: <record> }
//
// data is the record's JSON as a BSON sub-document, or as JSON text when it
// has no exact BSON form (see encodeData). A meta document
// { _id: "meta", kind: "_meta", schemaVersion, createdAt } marks the layout.
//
// Each write is guarded by the revision it expects, so concurrent instances
// never overwrite each other silently. On a replica set or sharded cluster a
// Commit runs in a transaction; on a standalone server its writes are applied
// in order after every revision has been checked, and a failure midway
// reports what was applied.
type MongoBackend struct {
	client     *mongo.Client
	db         *mongo.Database
	col        *mongo.Collection
	sync       config.MongoSyncConfig
	replicaSet bool
	log        *slog.Logger

	// commitMu serialises Commit with refresh, so a refresh never pairs a
	// revision it read before a local commit with the state after it.
	commitMu sync.Mutex

	mu       sync.Mutex
	known    map[RecordRef]int64 // revisions this process has seen: loaded, committed or emitted
	loadedAt *bson.Timestamp     // cluster time just before the last Load; nil on a standalone server

	closed  atomic.Bool
	closing chan struct{} // closed by Close, to stop Watch
}

type mongoDoc struct {
	ID   string        `bson:"_id"`
	Kind string        `bson:"kind"`
	Rev  int64         `bson:"rev"`
	Data bson.RawValue `bson:"data"`
}

type mongoMeta struct {
	ID            string    `bson:"_id"`
	Kind          string    `bson:"kind"`
	SchemaVersion int       `bson:"schemaVersion"`
	CreatedAt     time.Time `bson:"createdAt"`
}

// OpenMongoBackend connects to MongoDB and checks the database layout. A new
// or empty database gets a meta document; one holding data in the old layout
// is refused with ErrOldLayout.
func OpenMongoBackend(ctx context.Context, cfg config.MongoConfig) (*MongoBackend, error) {
	client, err := dialMongo(ctx, cfg)
	if err != nil {
		return nil, err
	}
	syncCfg := cfg.Sync
	syncCfg.Normalize()
	db := client.Database(cfg.Database)
	b := &MongoBackend{
		client:  client,
		db:      db,
		col:     db.Collection(cfg.CollectionPrefix + MongoConfigCollection),
		sync:    syncCfg,
		log:     logging.Logger("storage.mongo"),
		known:   map[RecordRef]int64{},
		closing: make(chan struct{}),
	}
	if err := b.init(ctx, cfg.CollectionPrefix); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, err
	}
	return b, nil
}

// dialMongo connects and retries the first ping for the configured startup
// budget, for deployments where the replica set is still electing a primary.
func dialMongo(ctx context.Context, cfg config.MongoConfig) (*mongo.Client, error) {
	if cfg.URI == "" {
		return nil, errors.New("mongo storage: URI must not be empty")
	}
	pingTimeout := time.Duration(cfg.ConnectTimeoutSeconds) * time.Second
	if pingTimeout <= 0 {
		pingTimeout = time.Duration(config.DefaultMongoConnectTimeoutSeconds) * time.Second
	}
	budget := time.Duration(cfg.StartupRetrySeconds) * time.Second
	switch {
	case cfg.StartupRetrySeconds == -1:
		budget = 0
	case budget <= 0:
		budget = time.Duration(config.DefaultMongoStartupRetrySeconds) * time.Second
	}

	client, err := mongo.Connect(options.Client().ApplyURI(cfg.URI).SetConnectTimeout(pingTimeout))
	if err != nil {
		return nil, fmt.Errorf("mongo storage: connect: %w", err)
	}
	log := logging.Logger("storage.mongo")
	deadline := time.Now().Add(budget)
	for attempt := 1; ; attempt++ {
		pctx, cancel := context.WithTimeout(ctx, pingTimeout)
		err = client.Ping(pctx, nil)
		cancel()
		if err == nil {
			return client, nil
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			_ = client.Disconnect(context.Background())
			return nil, fmt.Errorf("mongo storage: ping: %w (gave up after %d attempt(s) over %s)", err, attempt, budget)
		}
		log.Warn("MongoDB ping failed; retrying", "event", "mongo_ping_retry", "attempt", attempt, "error", err)
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}
}

func (b *MongoBackend) init(ctx context.Context, prefix string) error {
	var hello struct {
		SetName string `bson:"setName"`
		Msg     string `bson:"msg"`
	}
	if err := b.db.RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&hello); err != nil {
		return fmt.Errorf("mongo storage: hello: %w", err)
	}
	b.replicaSet = hello.SetName != "" || hello.Msg == "isdbgrid"

	for attempt := 0; attempt < 2; attempt++ {
		var meta mongoMeta
		err := b.col.FindOne(ctx, bson.D{{Key: "_id", Value: mongoMetaID}}).Decode(&meta)
		if err == nil {
			if meta.Kind != mongoMetaKind || meta.SchemaVersion != MongoSchemaVersion {
				return fmt.Errorf("storage: %s has schema version %d; this build supports %d", b.where(), meta.SchemaVersion, MongoSchemaVersion)
			}
			return nil
		}
		if !errors.Is(err, mongo.ErrNoDocuments) {
			return fmt.Errorf("mongo storage: read meta: %w", err)
		}

		names := make([]string, len(oldMongoCollections))
		for i, n := range oldMongoCollections {
			names[i] = prefix + n
		}
		old, err := b.db.ListCollectionNames(ctx, bson.D{{Key: "name", Value: bson.D{{Key: "$in", Value: names}}}})
		if err != nil {
			return fmt.Errorf("mongo storage: list collections: %w", err)
		}
		if len(old) > 0 {
			return fmt.Errorf("%w: database %q has collections %s; drop them or use another database or collection prefix",
				ErrOldLayout, b.db.Name(), strings.Join(old, ", "))
		}
		n, err := b.col.CountDocuments(ctx, bson.D{})
		if err != nil {
			return fmt.Errorf("mongo storage: count: %w", err)
		}
		if n > 0 {
			return fmt.Errorf("storage: %s holds %d document(s) but no meta document; refusing to guess its layout", b.where(), n)
		}
		_, err = b.col.InsertOne(ctx, mongoMeta{ID: mongoMetaID, Kind: mongoMetaKind, SchemaVersion: MongoSchemaVersion, CreatedAt: time.Now().UTC()})
		if err == nil {
			return nil
		}
		if !mongo.IsDuplicateKeyError(err) {
			return fmt.Errorf("mongo storage: write meta: %w", err)
		}
		// Another instance created it first: read and check theirs.
	}
	return fmt.Errorf("storage: %s: could not read or create the meta document", b.where())
}

func (b *MongoBackend) where() string {
	return fmt.Sprintf("MongoDB collection %s.%s", b.db.Name(), b.col.Name())
}

// EnsureIndexes creates the indexes the backend benefits from. It is run by
// `go-virtual init`, not at startup, since the runtime user may lack the
// createIndex privilege. Every query the backend makes works without it.
func (b *MongoBackend) EnsureIndexes(ctx context.Context) error {
	_, err := b.col.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "kind", Value: 1}}})
	return err
}

// Capabilities reports AtomicCommit only on deployments with transactions.
func (b *MongoBackend) Capabilities() Capabilities {
	return Capabilities{AtomicCommit: b.replicaSet, Persistent: true}
}

func (b *MongoBackend) Close() error {
	if !b.closed.CompareAndSwap(false, true) {
		return ErrClosed
	}
	close(b.closing)
	return b.client.Disconnect(context.Background())
}

func (b *MongoBackend) Load(ctx context.Context) ([]Record, error) {
	if b.closed.Load() {
		return nil, ErrClosed
	}
	recs, at, err := b.scan(ctx)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.known = make(map[RecordRef]int64, len(recs))
	for _, r := range recs {
		b.known[r.Ref()] = r.Rev
	}
	b.loadedAt = at
	b.mu.Unlock()
	return recs, nil
}

// scan reads every record. at is the cluster time from just before the read
// (nil on a standalone server): a change stream started there misses nothing
// the scan did not see.
func (b *MongoBackend) scan(ctx context.Context) (recs []Record, at *bson.Timestamp, err error) {
	sess, err := b.client.StartSession()
	if err != nil {
		return nil, nil, fmt.Errorf("mongo storage: %w", err)
	}
	defer sess.EndSession(context.Background())
	sctx := mongo.NewSessionContext(ctx, sess)
	if err := b.col.FindOne(sctx, bson.D{{Key: "_id", Value: mongoMetaID}}).Err(); err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil, fmt.Errorf("mongo storage: load: %w", err)
	}
	at = sess.OperationTime()

	cur, err := b.col.Find(sctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$ne", Value: mongoMetaID}}}})
	if err != nil {
		return nil, nil, fmt.Errorf("mongo storage: load: %w", err)
	}
	defer cur.Close(context.Background())
	var problems []error
	for cur.Next(sctx) {
		rec, err := decodeMongoDoc(cur.Current)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		recs = append(recs, rec)
	}
	if err := cur.Err(); err != nil {
		return nil, nil, fmt.Errorf("mongo storage: load: %w", err)
	}
	if len(problems) > 0 {
		return nil, nil, fmt.Errorf("storage: %d unreadable document(s) in %s: %w", len(problems), b.where(), errors.Join(problems...))
	}
	SortRecords(recs)
	return recs, at, nil
}

func decodeMongoDoc(raw bson.Raw) (Record, error) {
	var doc mongoDoc
	if err := bson.Unmarshal(raw, &doc); err != nil {
		return Record{}, fmt.Errorf("document %s: %w", raw.Lookup("_id"), err)
	}
	ref, err := parseMongoID(doc.ID)
	if err != nil {
		return Record{}, err
	}
	if string(ref.Kind) != doc.Kind {
		return Record{}, fmt.Errorf("document %q: kind %q does not match its _id", doc.ID, doc.Kind)
	}
	if doc.Rev < 1 {
		return Record{}, fmt.Errorf("document %q: invalid rev %d", doc.ID, doc.Rev)
	}
	data, err := decodeData(doc.Data)
	if err != nil {
		return Record{}, fmt.Errorf("document %q: %w", doc.ID, err)
	}
	return Record{Kind: ref.Kind, ID: ref.ID, Rev: doc.Rev, Data: data}, nil
}

func mongoID(ref RecordRef) string { return ref.String() }

func parseMongoID(id string) (RecordRef, error) {
	kind, rest, ok := strings.Cut(id, "/")
	ref := RecordRef{Kind: models.Kind(kind), ID: rest}
	if !ok || !ref.Kind.Valid() || ValidateID(rest) != nil {
		return RecordRef{}, fmt.Errorf("document %q: _id is not <kind>/<id>", id)
	}
	return ref, nil
}

// mongoConflict marks a revision check that failed inside Commit. The
// current revision is looked up afterwards, outside any transaction.
type mongoConflict struct {
	ref      RecordRef
	expected int64
}

func (c *mongoConflict) Error() string { return "revision conflict on " + c.ref.String() }

func (b *MongoBackend) Commit(ctx context.Context, muts []Mutation) error {
	if b.closed.Load() {
		return ErrClosed
	}
	if err := ValidateMutations(muts); err != nil {
		return err
	}
	if len(muts) == 0 {
		return nil
	}
	b.commitMu.Lock()
	defer b.commitMu.Unlock()

	var err error
	if b.replicaSet && len(muts) > 1 {
		err = b.commitTx(ctx, muts)
	} else {
		err = b.commitOrdered(ctx, muts)
	}
	if mc := (*mongoConflict)(nil); errors.As(err, &mc) {
		found, ferr := b.currentRev(ctx, mc.ref)
		if ferr != nil {
			return fmt.Errorf("%w: %s (expected rev %d)", ErrConflict, mc.ref, mc.expected)
		}
		conflict := ConflictError(mc.ref, mc.expected, found)
		if msg := strings.TrimPrefix(err.Error(), mc.Error()); msg != "" {
			return fmt.Errorf("%w%s", conflict, msg)
		}
		return conflict
	}
	if err != nil {
		return err
	}

	b.mu.Lock()
	for _, mu := range muts {
		if mu.Put != nil {
			b.known[mu.Ref()] = mu.Put.Rev
		} else {
			delete(b.known, mu.Ref())
		}
	}
	b.mu.Unlock()
	return nil
}

func (b *MongoBackend) commitTx(ctx context.Context, muts []Mutation) error {
	sess, err := b.client.StartSession()
	if err != nil {
		return fmt.Errorf("mongo storage: %w", err)
	}
	defer sess.EndSession(context.Background())
	_, err = sess.WithTransaction(ctx, func(tctx context.Context) (any, error) {
		for _, mu := range muts {
			if err := b.apply(tctx, mu); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
	return err
}

// commitOrdered checks every revision, then applies the mutations in order.
// Each write is still guarded by its revision, so a concurrent writer that
// gets in between is caught, and a retry after a partial failure is safe.
func (b *MongoBackend) commitOrdered(ctx context.Context, muts []Mutation) error {
	if len(muts) > 1 {
		revs, err := b.currentRevs(ctx, muts)
		if err != nil {
			return err
		}
		if err := checkRevisions(muts, func(r RecordRef) (int64, bool) { rev, ok := revs[r]; return rev, ok }); err != nil {
			return err
		}
	}
	for i, mu := range muts {
		if err := b.apply(ctx, mu); err != nil {
			if i == 0 {
				return err
			}
			applied := make([]string, i)
			for j := range applied {
				applied[j] = muts[j].Ref().String()
			}
			return fmt.Errorf("%w; this server has no transactions, so %d of %d changes were applied (%s) and the rest were not",
				err, i, len(muts), strings.Join(applied, ", "))
		}
	}
	return nil
}

func (b *MongoBackend) apply(ctx context.Context, mu Mutation) error {
	ref := mu.Ref()
	id := mongoID(ref)
	conflict := &mongoConflict{ref: ref, expected: mu.ExpectRev}
	if mu.Delete != nil {
		res, err := b.col.DeleteOne(ctx, bson.D{{Key: "_id", Value: id}, {Key: "rev", Value: mu.ExpectRev}})
		if err != nil {
			return fmt.Errorf("mongo storage: delete %s: %w", ref, err)
		}
		if res.DeletedCount == 0 {
			return conflict
		}
		return nil
	}
	doc := bson.D{
		{Key: "_id", Value: id},
		{Key: "kind", Value: string(ref.Kind)},
		{Key: "rev", Value: mu.Put.Rev},
		{Key: "data", Value: encodeData(mu.Put.Data)},
	}
	if mu.ExpectRev == 0 {
		if _, err := b.col.InsertOne(ctx, doc); err != nil {
			if mongo.IsDuplicateKeyError(err) {
				return conflict
			}
			return fmt.Errorf("mongo storage: insert %s: %w", ref, err)
		}
		return nil
	}
	res, err := b.col.ReplaceOne(ctx, bson.D{{Key: "_id", Value: id}, {Key: "rev", Value: mu.ExpectRev}}, doc)
	if err != nil {
		return fmt.Errorf("mongo storage: replace %s: %w", ref, err)
	}
	if res.MatchedCount == 0 {
		return conflict
	}
	return nil
}

// currentRev returns the stored revision of ref, or -1 if it does not exist.
func (b *MongoBackend) currentRev(ctx context.Context, ref RecordRef) (int64, error) {
	var doc struct {
		Rev int64 `bson:"rev"`
	}
	err := b.col.FindOne(ctx, bson.D{{Key: "_id", Value: mongoID(ref)}}, options.FindOne().SetProjection(bson.D{{Key: "rev", Value: 1}})).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return -1, nil
	}
	return doc.Rev, err
}

func (b *MongoBackend) currentRevs(ctx context.Context, muts []Mutation) (map[RecordRef]int64, error) {
	ids := make(bson.A, len(muts))
	for i, mu := range muts {
		ids[i] = mongoID(mu.Ref())
	}
	cur, err := b.col.Find(ctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}},
		options.Find().SetProjection(bson.D{{Key: "rev", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("mongo storage: read revisions: %w", err)
	}
	defer cur.Close(context.Background())
	revs := map[RecordRef]int64{}
	for cur.Next(ctx) {
		var doc struct {
			ID  string `bson:"_id"`
			Rev int64  `bson:"rev"`
		}
		if err := cur.Decode(&doc); err != nil {
			return nil, err
		}
		ref, err := parseMongoID(doc.ID)
		if err != nil {
			return nil, err
		}
		revs[ref] = doc.Rev
	}
	return revs, cur.Err()
}

// Watch reports changes made by other instances. It uses a change stream or
// polling, as configured; "auto" picks a change stream when the deployment
// supports one. Changes this process committed itself, and changes Load
// already returned, are not reported. Mode "off" returns ErrWatchUnsupported.
func (b *MongoBackend) Watch(ctx context.Context, fn func(Change)) error {
	if b.closed.Load() {
		return ErrClosed
	}
	var err error
	switch b.sync.Mode {
	case config.MongoSyncModeOff:
		return ErrWatchUnsupported
	case config.MongoSyncModePolling:
		err = b.poll(ctx, fn)
	case config.MongoSyncModeChangeStream:
		err = b.stream(ctx, fn)
	default:
		err = b.stream(ctx, fn)
		if errors.Is(err, errStreamUnsupported) {
			b.log.Info("Change streams need a replica set; polling instead",
				"event", "sync_fallback_polling", "interval_seconds", b.sync.PollIntervalSeconds)
			err = b.poll(ctx, fn)
		}
	}
	if b.closed.Load() {
		return ErrClosed
	}
	return err
}

var errStreamUnsupported = errors.New("storage: change streams are not supported by this MongoDB deployment")

func isStreamUnsupported(err error) bool {
	var se mongo.ServerError
	if errors.As(err, &se) && se.HasErrorCode(40573) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "change stream") && strings.Contains(msg, "replica set")
}

// stream follows a change stream. When it breaks for a reason the driver
// cannot resume from, the state is refreshed with a full scan and a new
// stream starts from the time of that scan, so no change is lost.
func (b *MongoBackend) stream(ctx context.Context, fn func(Change)) error {
	b.mu.Lock()
	startAt := b.loadedAt
	b.mu.Unlock()

	const maxBackoff = 30 * time.Second
	backoff := time.Second
	for {
		if startAt == nil {
			at, err := b.refresh(ctx, fn)
			if err != nil {
				if !b.waitRetry(ctx, "refresh", err, &backoff, maxBackoff) {
					return ctx.Err()
				}
				continue
			}
			startAt = at
		}
		err := b.follow(ctx, startAt, fn, &backoff)
		if err != nil && isStreamUnsupported(err) {
			return fmt.Errorf("%w: %v", errStreamUnsupported, err)
		}
		if err == nil {
			err = errors.New("change stream ended")
		}
		// Whatever broke the stream, a refresh brings the state up to date
		// before a new one starts.
		startAt = nil
		if !b.waitRetry(ctx, "change_stream", err, &backoff, maxBackoff) {
			return ctx.Err()
		}
	}
}

// waitRetry logs err and sleeps for the backoff. It returns false when
// watching should stop because ctx is done or the backend is closed.
func (b *MongoBackend) waitRetry(ctx context.Context, stage string, err error, backoff *time.Duration, maxBackoff time.Duration) bool {
	if ctx.Err() != nil || b.closed.Load() {
		return false
	}
	b.log.Warn("Sync error; retrying", "event", "sync_retry", "stage", stage, "error", err, "backoff", *backoff)
	select {
	case <-ctx.Done():
		return false
	case <-b.closing:
		return false
	case <-time.After(*backoff):
	}
	*backoff = min(*backoff*2, maxBackoff)
	return true
}

type changeEvent struct {
	OperationType string        `bson:"operationType"`
	DocumentKey   bson.Raw      `bson:"documentKey"`
	FullDocument  bson.RawValue `bson:"fullDocument"`
}

// follow reads one change stream until it fails. Events already in the
// current server batch are reported together, which usually keeps one
// transaction in one Change.
func (b *MongoBackend) follow(ctx context.Context, startAt *bson.Timestamp, fn func(Change), backoff *time.Duration) error {
	opts := options.ChangeStream().SetFullDocument(options.UpdateLookup)
	if startAt != nil {
		opts.SetStartAtOperationTime(startAt)
	}
	cs, err := b.col.Watch(ctx, mongo.Pipeline{}, opts)
	if err != nil {
		return err
	}
	defer cs.Close(context.Background())
	*backoff = time.Second

	var pending Change
	for cs.Next(ctx) {
		var ev changeEvent
		if err := cs.Decode(&ev); err != nil {
			b.log.Warn("Undecodable change event", "event", "sync_bad_event", "error", err)
		} else if ev.OperationType == "invalidate" {
			b.emit(pending, fn)
			return errors.New("change stream invalidated (collection dropped or renamed)")
		} else {
			b.addEvent(&pending, ev)
		}
		if cs.RemainingBatchLength() == 0 {
			b.emit(pending, fn)
			pending = Change{}
		}
	}
	b.emit(pending, fn)
	return cs.Err()
}

// addEvent adds one event to ch if it is news to this process.
func (b *MongoBackend) addEvent(ch *Change, ev changeEvent) {
	switch ev.OperationType {
	case "insert", "replace", "update":
		if ev.FullDocument.Type != bson.TypeEmbeddedDocument {
			return // deleted before the lookup; its delete event follows
		}
		raw := ev.FullDocument.Document()
		if id, _ := raw.Lookup("_id").StringValueOK(); id == mongoMetaID {
			return
		}
		rec, err := decodeMongoDoc(raw)
		if err != nil {
			b.log.Warn("Ignoring unreadable document from change stream", "event", "sync_bad_document", "error", err)
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		// Lower or equal revisions are this process's own commits or
		// replays of what Load already returned. A record deleted and
		// re-created elsewhere is not affected: its delete came first.
		if rev, ok := b.known[rec.Ref()]; ok && rec.Rev <= rev {
			return
		}
		b.known[rec.Ref()] = rec.Rev
		ch.Put = append(ch.Put, rec)
	case "delete":
		id, _ := ev.DocumentKey.Lookup("_id").StringValueOK()
		ref, err := parseMongoID(id)
		if err != nil {
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.known[ref]; !ok {
			return
		}
		delete(b.known, ref)
		ch.Delete = append(ch.Delete, ref)
	}
}

func (b *MongoBackend) emit(ch Change, fn func(Change)) {
	if len(ch.Put) > 0 || len(ch.Delete) > 0 {
		fn(ch)
	}
}

// poll refreshes on every interval until ctx is cancelled.
func (b *MongoBackend) poll(ctx context.Context, fn func(Change)) error {
	interval := time.Duration(b.sync.PollIntervalSeconds) * time.Second
	if interval <= 0 {
		interval = time.Duration(config.DefaultMongoSyncPollIntervalSeconds) * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if _, err := b.refresh(ctx, fn); err != nil && ctx.Err() == nil && !b.closed.Load() {
			b.log.Warn("Polling failed", "event", "sync_poll_error", "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-b.closing:
			return ErrClosed
		case <-t.C:
		}
	}
}

// refresh compares stored revisions with the ones this process knows, reads
// the records that changed and reports them. It returns the cluster time from
// just before the comparison.
func (b *MongoBackend) refresh(ctx context.Context, fn func(Change)) (*bson.Timestamp, error) {
	ch, at, err := b.diff(ctx)
	if err != nil {
		return nil, err
	}
	b.emit(ch, fn) // outside commitMu: fn may wait for a Commit to finish
	return at, nil
}

func (b *MongoBackend) diff(ctx context.Context) (Change, *bson.Timestamp, error) {
	b.commitMu.Lock()
	defer b.commitMu.Unlock()

	sess, err := b.client.StartSession()
	if err != nil {
		return Change{}, nil, err
	}
	defer sess.EndSession(context.Background())
	sctx := mongo.NewSessionContext(ctx, sess)
	if err := b.col.FindOne(sctx, bson.D{{Key: "_id", Value: mongoMetaID}}).Err(); err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
		return Change{}, nil, err
	}
	at := sess.OperationTime()

	cur, err := b.col.Find(sctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$ne", Value: mongoMetaID}}}},
		options.Find().SetProjection(bson.D{{Key: "rev", Value: 1}}))
	if err != nil {
		return Change{}, nil, err
	}
	stored := map[RecordRef]int64{}
	for cur.Next(sctx) {
		var doc struct {
			ID  string `bson:"_id"`
			Rev int64  `bson:"rev"`
		}
		if cur.Decode(&doc) != nil {
			continue
		}
		if ref, err := parseMongoID(doc.ID); err == nil {
			stored[ref] = doc.Rev
		}
	}
	err = cur.Err()
	_ = cur.Close(context.Background())
	if err != nil {
		return Change{}, nil, err
	}

	b.mu.Lock()
	var changed bson.A
	var ch Change
	for ref, rev := range stored {
		if known, ok := b.known[ref]; !ok || known != rev {
			changed = append(changed, mongoID(ref))
		}
	}
	for ref := range b.known {
		if _, ok := stored[ref]; !ok {
			ch.Delete = append(ch.Delete, ref)
		}
	}
	b.mu.Unlock()

	if len(changed) > 0 {
		cur, err := b.col.Find(sctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: changed}}}})
		if err != nil {
			return Change{}, nil, err
		}
		for cur.Next(sctx) {
			rec, err := decodeMongoDoc(cur.Current)
			if err != nil {
				b.log.Warn("Ignoring unreadable document", "event", "sync_bad_document", "error", err)
				continue
			}
			ch.Put = append(ch.Put, rec)
		}
		err = cur.Err()
		_ = cur.Close(context.Background())
		if err != nil {
			return Change{}, nil, err
		}
	}

	SortRecords(ch.Put)
	b.mu.Lock()
	for _, r := range ch.Put {
		b.known[r.Ref()] = r.Rev
	}
	for _, r := range ch.Delete {
		delete(b.known, r)
	}
	b.mu.Unlock()
	return ch, at, nil
}
