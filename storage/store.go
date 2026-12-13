// Package storage stores workflow decisions separately from disposable workers.
package storage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Sparta-AI-Dev/open-factory-runtime/plugin"
	_ "github.com/lib/pq"
	_ "modernc.org/sqlite"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Config struct {
	Type, Path, Bucket, Region, Prefix, Account, Container string
	ConnectionString                                       struct{ Env string } `yaml:"connectionString"`
}
type Store struct {
	DB         *sql.DB
	Artifacts  Config
	Scope      string
	Deployment string
	gen        int
	owner      *sql.Conn
	lock       *sql.DB
}
type Publication = plugin.Publication
type Run struct {
	Approved                                                                                                  bool `json:",omitempty"`
	GateOpen                                                                                                  bool
	GateAnswers                                                                                               map[string]string
	SourceDigest                                                                                              string
	Workers                                                                                                   map[string]string
	Snapshot                                                                                                  json.RawMessage `json:"-"`
	ID, Factory, Digest, Status, Prompt, Worker, Stage, Automation, Output, Error, Gate, GatePrompt, Revision string
	Repository, BaseRef                                                                                       string       `json:",omitempty"`
	Publication                                                                                               *Publication `json:",omitempty"`
	Patch                                                                                                     []byte
	History, Artifacts                                                                                        []string
	Done                                                                                                      bool
	Step, GateIndex, Version                                                                                  int
	GateID, Reviewed, Answers, PatchRef, SourceRef, Attempt, Session, Target, Input, Updated                  string
	Expires, Deadline                                                                                         int64
	HistoryCount, ArtifactCount                                                                               int
	Write                                                                                                     *Write `json:"-"`
}
type Write struct{ Key, Hash, Actor, Decision string }
type Receipt struct {
	ID          string       `json:"id"`
	Status      string       `json:"status"`
	Version     int          `json:"version"`
	Publication *Publication `json:"publication,omitempty"`
}

func ID() string           { return rand.Text() }
func Hash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

const MultiScope = "*"

var Conflict = errors.New("run changed or idempotency key reused, reload before continuing")

const factoriesDDL = `
CREATE TABLE IF NOT EXISTS ofr_factories(repository TEXT PRIMARY KEY,factory TEXT NOT NULL UNIQUE,ref TEXT NOT NULL,revision TEXT NOT NULL,digest TEXT NOT NULL,subdir TEXT NOT NULL,enabled INTEGER NOT NULL,updated TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS ofr_factory_events(repository TEXT NOT NULL,at TEXT NOT NULL,actor TEXT NOT NULL,action TEXT NOT NULL,revision TEXT NOT NULL,digest TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS ofr_factory_events_repo ON ofr_factory_events(repository,at);
CREATE INDEX IF NOT EXISTS ofr_service_ready ON ofr_runs(status,ready,id);
CREATE INDEX IF NOT EXISTS ofr_service_expiry ON ofr_runs(status,expires);`

const schema = `
CREATE TABLE IF NOT EXISTS ofr_schema(version INTEGER PRIMARY KEY);
INSERT INTO ofr_schema VALUES(2) ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS ofr_owner(id INTEGER PRIMARY KEY, deployment TEXT NOT NULL, marker TEXT NOT NULL, generation INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS ofr_sources(revision TEXT PRIMARY KEY,ref TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS ofr_snapshots(digest TEXT PRIMARY KEY,definition TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS ofr_runs(id TEXT PRIMARY KEY,scope TEXT NOT NULL,delivery TEXT,status TEXT NOT NULL,version INTEGER NOT NULL,ready TEXT NOT NULL,plan TEXT NOT NULL,expires BIGINT NOT NULL,data TEXT NOT NULL,UNIQUE(scope,delivery));
CREATE INDEX IF NOT EXISTS ofr_ready ON ofr_runs(scope,status,ready,id);
CREATE INDEX IF NOT EXISTS ofr_expiry ON ofr_runs(scope,status,expires);
CREATE INDEX IF NOT EXISTS ofr_page ON ofr_runs(scope,id);
CREATE TABLE IF NOT EXISTS ofr_inputs(run TEXT PRIMARY KEY,prompt TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS ofr_events(run TEXT,version INTEGER,at TEXT,status TEXT,actor TEXT,decision TEXT,gate TEXT,reviewed TEXT,PRIMARY KEY(run,version));
CREATE TABLE IF NOT EXISTS ofr_segments(run TEXT,version INTEGER,body TEXT,PRIMARY KEY(run,version));
CREATE TABLE IF NOT EXISTS ofr_attempts(id TEXT PRIMARY KEY,run TEXT,step INTEGER,session TEXT,target TEXT,input TEXT,deadline BIGINT,status TEXT,checkpoint TEXT,UNIQUE(run,step));
CREATE TABLE IF NOT EXISTS ofr_receipts(scope TEXT,keyhash TEXT,request TEXT,response TEXT,PRIMARY KEY(scope,keyhash));` + factoriesDDL

func connect(state Config, create, readonly bool) (*sql.DB, error) {
	driver, dsn := "sqlite", state.Path
	switch state.Type {
	case "memory":
		dsn = ":memory:"
	case "sqlite", "":
		if dsn == "" {
			dsn = ".ofr/runtime.db"
		}
		if create {
			if err := os.MkdirAll(filepath.Dir(dsn), 0700); err != nil {
				return nil, err
			}
		}
		abs, err := filepath.Abs(dsn)
		if err != nil {
			return nil, err
		}
		mode := "rw"
		if create {
			mode = "rwc"
		}
		if readonly {
			mode = "ro"
		}
		path := filepath.ToSlash(abs)
		if path[0] != '/' {
			path = "/" + path
		}
		dsn = (&url.URL{Scheme: "file", Path: path}).String() + "?mode=" + mode + "&_pragma=busy_timeout(5000)"
	case "postgres":
		driver = "postgres"
		dsn = os.Getenv(state.ConnectionString.Env)
		if dsn == "" {
			return nil, errors.New("database credentials unavailable")
		}
	default:
		return nil, errors.New("unknown state store")
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}
func Open(state, art Config, scope string, init bool) (*Store, error) {
	return OpenMode(state, art, scope, "", init || state.Type != "postgres", false)
}
func serviceIdentity(deployment, scope string) string {
	data, _ := json.Marshal([2]string{deployment, scope})
	return "ofr/v2/" + Hash(data) + "/"
}

func OpenMode(state, art Config, scope, deployment string, create, readonly bool) (*Store, error) {
	db, err := connect(state, create, readonly)
	if err != nil {
		return nil, err
	}
	s := &Store{DB: db, Artifacts: art, Scope: scope, Deployment: deployment}
	ok := false
	defer func() {
		if !ok {
			s.Close()
		}
	}()
	var v int
	if create {
		tx, err := db.Begin()
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		if _, err = tx.Exec("CREATE TABLE IF NOT EXISTS ofr_schema(version INTEGER PRIMARY KEY)"); err != nil {
			return nil, err
		}
		if err = tx.QueryRow("SELECT COALESCE(MAX(version),0) FROM ofr_schema").Scan(&v); err != nil {
			return nil, err
		}
		if v == 0 {
			if _, err = tx.Exec(schema); err != nil {
				return nil, err
			}
			marker := ""
			if deployment != "" {
				marker, err = s.Put(context.Background(), "deployment", "identity", []byte(serviceIdentity(deployment, scope)+ID()))
				if err != nil {
					return nil, err
				}
			}
			if _, err = tx.Exec("INSERT INTO ofr_owner VALUES(1,$1,$2,0)", deployment, marker); err != nil {
				return nil, err
			}
		} else if v == 2 {
			if _, err = tx.Exec(factoriesDDL); err != nil {
				return nil, err
			}
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
	}
	if err = db.QueryRow("SELECT max(version) FROM ofr_schema").Scan(&v); err != nil {
		return nil, fmt.Errorf("cannot open initialized store: %w", err)
	}
	if v != 2 {
		return nil, fmt.Errorf("schema v%d unsupported, migrate offline to a separate destination", v)
	}
	var actual, marker string
	if err = db.QueryRow("SELECT deployment,marker FROM ofr_owner WHERE id=1").Scan(&actual, &marker); err != nil {
		return nil, err
	}
	if deployment != actual {
		return nil, errors.New("deployment mismatch or service-owned store: use the authenticated API")
	}
	if deployment != "" {
		identity, err := s.Read(context.Background(), "deployment", marker)
		if err != nil {
			return nil, fmt.Errorf("artifact store identity: %w", err)
		}
		if !strings.HasPrefix(string(identity), serviceIdentity(deployment, scope)) {
			// Early v2 markers only included the deployment. Never allow MultiScope fallback.
			if scope == MultiScope || !strings.HasPrefix(string(identity), deployment+"-") {
				return nil, errors.New("service factory identity mismatch")
			}
			var other bool
			if err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM ofr_runs WHERE scope<>$1)", scope).Scan(&other); err != nil {
				return nil, err
			}
			if other {
				return nil, errors.New("service factory identity mismatch")
			}
		}
	}
	ok = true
	return s, nil
}

// Acquire is only for the single service controller or offline maintenance.
func (s *Store) Acquire(ctx context.Context, state Config) error {
	if s.Deployment == "" {
		return errors.New("explicit deployment required")
	}
	var err error
	if state.Type == "postgres" {
		conns := 2
		if s.Scope == MultiScope {
			conns = 8
		}
		s.DB.SetMaxOpenConns(conns)
		s.owner, err = s.DB.Conn(ctx)
		if err != nil {
			return err
		}
		var held bool
		if err = s.owner.QueryRowContext(ctx, "SELECT pg_try_advisory_lock(771804202)").Scan(&held); err != nil || !held {
			return errors.New("cannot own controller session")
		}
	} else {
		l := state
		l.Path += ".lock"
		s.lock, err = connect(l, true, false)
		if err != nil {
			return err
		}
		s.owner, err = s.lock.Conn(ctx)
		if err != nil {
			return err
		}
		if _, err = s.owner.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
			return fmt.Errorf("controller lock: %w", err)
		}
	}
	return s.DB.QueryRow("UPDATE ofr_owner SET generation=generation+1 WHERE id=1 RETURNING generation").Scan(&s.gen)
}
func (s *Store) Alive() error {
	if s.Deployment == "" {
		return nil
	}
	if s.owner == nil || s.gen == 0 {
		return errors.New("controller has no ownership")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return s.owner.PingContext(ctx)
}
func (s *Store) Close() {
	if s.owner != nil {
		s.owner.Close()
	}
	if s.lock != nil {
		s.lock.Close()
	}
	s.DB.Close()
}
func (s *Store) begin() (*sql.Tx, error) {
	if e := s.Alive(); e != nil {
		return nil, e
	}
	tx, e := s.DB.Begin()
	if e != nil {
		return nil, e
	}
	if s.Deployment != "" {
		var g int
		e = tx.QueryRow("UPDATE ofr_owner SET generation=generation WHERE id=1 AND deployment=$1 RETURNING generation", s.Deployment).Scan(&g)
		if e != nil || g != s.gen {
			tx.Rollback()
			return nil, errors.New("controller ownership lost")
		}
	}
	return tx, nil
}
func (s *Store) ReplayRaw(w *Write) ([]byte, error) {
	var h, b string
	e := s.DB.QueryRow("SELECT request,response FROM ofr_receipts WHERE scope=$1 AND keyhash=$2", s.Scope, w.Key).Scan(&h, &b)
	if e != nil {
		return nil, e
	}
	if h != w.Hash {
		return nil, Conflict
	}
	return []byte(b), nil
}
func (s *Store) Replay(w *Write) (Receipt, error) {
	var got Receipt
	b, e := s.ReplayRaw(w)
	if e != nil {
		return got, e
	}
	e = json.Unmarshal(b, &got)
	return got, e
}
func cursor(r *Run) string {
	c := *r
	c.Prompt = ""
	c.Output = ""
	c.Patch = nil
	c.History = nil
	c.Artifacts = nil
	c.HistoryCount = len(r.History)
	c.ArtifactCount = len(r.Artifacts)
	b, _ := json.Marshal(c)
	return string(b)
}
func (s *Store) runScope(r *Run) string {
	if s.Scope == MultiScope && r.Factory != "" {
		return r.Factory
	}
	return s.Scope
}
func (s *Store) Create(r *Run, delivery string) (bool, error) {
	r.ID = ID()
	scope := s.runScope(r)
	if scope == "" || scope == MultiScope {
		return false, errors.New("run requires a factory scope")
	}
	r.Factory = scope
	r.Status = "queued"
	r.Updated = time.Now().UTC().Format(time.RFC3339Nano)
	tx, e := s.begin()
	if e != nil {
		return false, e
	}
	defer tx.Rollback()
	if r.SourceDigest != "" {
		if _, e = tx.Exec("INSERT INTO ofr_snapshots VALUES($1,$2) ON CONFLICT DO NOTHING", r.SourceDigest, string(r.Snapshot)); e != nil {
			return false, e
		}
	}
	res, e := tx.Exec("INSERT INTO ofr_runs VALUES($1,$2,NULLIF($3,''),$4,0,$5,$6,0,$7) ON CONFLICT(scope,delivery) DO NOTHING", r.ID, scope, delivery, r.Status, r.Updated, r.Digest, cursor(r))
	if e != nil {
		return false, e
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	if _, e = tx.Exec("INSERT INTO ofr_inputs VALUES($1,$2)", r.ID, r.Prompt); e != nil {
		return false, e
	}
	if e = record(tx, s.Scope, r, "", ""); e != nil {
		return false, e
	}
	return true, tx.Commit()
}

type segment struct {
	History, Artifacts []string
	Output             string `json:",omitempty"` // Older checkpoints and imported history.
	OutputStart        *int   `json:",omitempty"`
}

func saveReceipt(tx *sql.Tx, scope string, w *Write, response any) error {
	if w == nil || w.Key == "" {
		return nil
	}
	b, err := json.Marshal(response)
	if err != nil {
		return err
	}
	res, err := tx.Exec("INSERT INTO ofr_receipts VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING", scope, w.Key, w.Hash, string(b))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return Conflict
	}
	return nil
}

func record(tx *sql.Tx, receiptScope string, r *Run, gate, reviewed string) error {
	var w Write
	if r.Write != nil {
		w = *r.Write
	}
	if err := saveReceipt(tx, receiptScope, r.Write, Receipt{ID: r.ID, Status: r.Status, Version: r.Version, Publication: r.Publication}); err != nil {
		return err
	}
	if r.HistoryCount < len(r.History) || r.ArtifactCount < len(r.Artifacts) {
		d := segment{History: r.History[r.HistoryCount:], Artifacts: r.Artifacts[r.ArtifactCount:]}
		if len(d.History) > 0 && !strings.HasPrefix(d.History[0], "human ") {
			// A worker transcript already includes its output after the stage label.
			last := d.History[len(d.History)-1]
			if strings.HasSuffix(last, r.Output) {
				start := len(last) - len(r.Output)
				d.OutputStart = &start
			} else {
				d.Output = r.Output
			}
		}
		b, _ := json.Marshal(d)
		if _, e := tx.Exec("INSERT INTO ofr_segments VALUES($1,$2,$3)", r.ID, r.Version, string(b)); e != nil {
			return e
		}
		r.HistoryCount = len(r.History)
		r.ArtifactCount = len(r.Artifacts)
	}
	r.Write = nil
	_, e := tx.Exec("INSERT INTO ofr_events VALUES($1,$2,$3,$4,$5,$6,$7,$8)", r.ID, r.Version, r.Updated, r.Status, w.Actor, w.Decision, gate, reviewed)
	return e
}
func (s *Store) Save(r *Run, status, effect string) error {
	if len(r.History) < r.HistoryCount || len(r.Artifacts) < r.ArtifactCount {
		return errors.New("incomplete checkpoint")
	}
	tx, e := s.begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	next := *r
	next.Status = status
	if effect == "finished" {
		next.Attempt = ""
	}
	if status == "queued" {
		next.GateID = ""
		next.Reviewed = ""
	}
	next.Version++
	next.Updated = time.Now().UTC().Format(time.RFC3339Nano)
	if effect == "started" && next.Attempt == "" {
		next.Attempt = ID()
	}
	query := "UPDATE ofr_runs SET status=$1,data=$2,version=$3,ready=$4,expires=$5 WHERE id=$6 AND scope=$7 AND version=$8"
	args := []any{status, cursor(&next), next.Version, next.Updated, next.Expires, next.ID, s.runScope(r), r.Version}
	// Artifact verification can outlast the approval window.
	if r.Status == "waiting" && status == "queued" {
		query += " AND status='waiting' AND (expires=0 OR expires>$9)"
		args = append(args, time.Now().Unix())
	}
	res, e := tx.Exec(query, args...)
	if e != nil {
		return e
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return Conflict
	}
	switch effect {
	case "started":
		_, e = tx.Exec("INSERT INTO ofr_attempts VALUES($1,$2,$3,$4,$5,$6,$7,'started','')", next.Attempt, r.ID, r.Step, r.Session, r.Target, r.Input, r.Deadline)
	case "finished", "unknown", "failed":
		_, e = tx.Exec("UPDATE ofr_attempts SET status=$1,checkpoint=$2 WHERE id=$3 AND run=$4", effect, next.PatchRef, r.Attempt, r.ID)
	}
	if e != nil {
		return e
	}
	if e = record(tx, s.Scope, &next, r.GateID, r.Reviewed); e != nil {
		return e
	}
	if e = tx.Commit(); e == nil {
		*r = next
	}
	return e
}

// Summary reads only the workflow cursor. Use Get before modifying a run.
func (s *Store) Summary(id string) (*Run, error) {
	var r Run
	var data []byte
	var err error
	if s.Scope == MultiScope {
		err = s.DB.QueryRow("SELECT data FROM ofr_runs WHERE id=$1", id).Scan(&data)
	} else {
		err = s.DB.QueryRow("SELECT data FROM ofr_runs WHERE id=$1 AND scope=$2", id, s.Scope).Scan(&data)
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) Get(id string) (*Run, error) {
	var b string
	r := new(Run)
	var e error
	if s.Scope == MultiScope {
		e = s.DB.QueryRow("SELECT data,prompt FROM ofr_runs JOIN ofr_inputs ON id=run WHERE id=$1", id).Scan(&b, &r.Prompt)
	} else {
		e = s.DB.QueryRow("SELECT data,prompt FROM ofr_runs JOIN ofr_inputs ON id=run WHERE id=$1 AND scope=$2", id, s.Scope).Scan(&b, &r.Prompt)
	}
	if e != nil {
		return nil, e
	}
	prompt := r.Prompt
	if e = json.Unmarshal([]byte(b), r); e != nil {
		return nil, e
	}
	r.Prompt = prompt
	rows, e := s.DB.Query("SELECT body FROM ofr_segments WHERE run=$1 AND version<=$2 ORDER BY version", id, r.Version)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var d segment
		if e = rows.Scan(&b); e != nil {
			return nil, e
		}
		if e = json.Unmarshal([]byte(b), &d); e != nil {
			return nil, e
		}
		r.History = append(r.History, d.History...)
		r.Artifacts = append(r.Artifacts, d.Artifacts...)
		if d.OutputStart != nil {
			n := *d.OutputStart
			if len(d.History) == 0 || n < 0 || n > len(d.History[len(d.History)-1]) {
				return nil, errors.New("invalid output offset")
			}
			r.Output = d.History[len(d.History)-1][n:]
		} else if d.Output != "" {
			r.Output = d.Output
		}
	}
	if len(r.History) != r.HistoryCount || len(r.Artifacts) != r.ArtifactCount {
		return nil, errors.New("incomplete checkpoint")
	}
	return r, rows.Err()
}
func (s *Store) SaveSource(revision, ref string) error {
	tx, e := s.begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.Exec("INSERT INTO ofr_sources VALUES($1,$2) ON CONFLICT DO NOTHING", revision, ref); e != nil {
		return e
	}
	return tx.Commit()
}
func (s *Store) Status(id string) (string, error) {
	var st string
	if s.Scope == MultiScope {
		return st, s.DB.QueryRow("SELECT status FROM ofr_runs WHERE id=$1", id).Scan(&st)
	}
	return st, s.DB.QueryRow("SELECT status FROM ofr_runs WHERE id=$1 AND scope=$2", id, s.Scope).Scan(&st)
}
func (s *Store) Page(after string, n int) ([]Run, error) {
	return s.PageScope("", after, n)
}
func (s *Store) PageScope(scope, after string, n int) ([]Run, error) {
	if s.Scope != MultiScope && scope != "" && scope != s.Scope {
		return []Run{}, nil
	}
	var rows *sql.Rows
	var e error
	switch {
	case scope != "":
		rows, e = s.DB.Query("SELECT data FROM ofr_runs WHERE scope=$1 AND id>$2 ORDER BY id LIMIT $3", scope, after, n)
	case s.Scope == MultiScope:
		rows, e = s.DB.Query("SELECT data FROM ofr_runs WHERE id>$1 ORDER BY id LIMIT $2", after, n)
	default:
		rows, e = s.DB.Query("SELECT data FROM ofr_runs WHERE scope=$1 AND id>$2 ORDER BY id LIMIT $3", s.Scope, after, n)
	}
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	list := []Run{}
	for rows.Next() {
		var r Run
		var b string
		if e = rows.Scan(&b); e != nil {
			return nil, e
		}
		if e = json.Unmarshal([]byte(b), &r); e != nil {
			return nil, e
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

const readyQuery = "SELECT id FROM ofr_runs WHERE scope=$1 AND status=$2 ORDER BY ready,id LIMIT $3"
const serviceReadyQuery = "SELECT id FROM ofr_runs WHERE status=$1 ORDER BY ready,id LIMIT $2"

func (s *Store) IDs(status string, limit int, expired int64) ([]string, error) {
	var q string
	var args []any
	if s.Scope == MultiScope {
		q = serviceReadyQuery
		args = []any{status, limit}
		if expired > 0 {
			q = "SELECT id FROM ofr_runs WHERE status=$1 AND expires>0 AND expires<=$2 ORDER BY expires LIMIT $3"
			args = []any{status, expired, limit}
		}
	} else {
		q = readyQuery
		args = []any{s.Scope, status, limit}
		if expired > 0 {
			q = "SELECT id FROM ofr_runs WHERE scope=$1 AND status=$2 AND expires>0 AND expires<=$3 ORDER BY expires LIMIT $4"
			args = []any{s.Scope, status, expired, limit}
		}
	}
	rows, e := s.DB.Query(q, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			return nil, e
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
