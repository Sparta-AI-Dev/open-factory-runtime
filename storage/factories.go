package storage

import (
	"database/sql"
	"errors"
	"time"
)

// FactoryRecord persists the 1:1 mapping from a canonical repository to its synced OFS factory snapshot.
type FactoryRecord struct {
	Repository string `json:"repository"`
	Factory    string `json:"factory"`
	Ref        string `json:"ref,omitempty"`
	Revision   string `json:"revision,omitempty"`
	Digest     string `json:"digest"`
	Subdir     string `json:"subdir"`
	Enabled    bool   `json:"enabled"`
	Updated    string `json:"updated"`
}

// FactoryEvent records an audited registration, sync, or disable mutation on ofr_factories.
type FactoryEvent struct {
	Repository string `json:"repository"`
	At         string `json:"at"`
	Actor      string `json:"actor"`
	Action     string `json:"action"`
	Revision   string `json:"revision,omitempty"`
	Digest     string `json:"digest"`
}

func actorOf(w *Write) string {
	if w != nil && w.Actor != "" {
		return w.Actor
	}
	return "operator"
}

func (s *Store) SaveFactory(rec FactoryRecord, snapshot []byte, w *Write) (FactoryRecord, error) {
	if rec.Repository == "" || rec.Factory == "" || rec.Digest == "" || len(snapshot) == 0 {
		return rec, errors.New("incomplete factory registration")
	}
	rec.Updated = time.Now().UTC().Format(time.RFC3339Nano)
	enabled := 0
	if rec.Enabled {
		enabled = 1
	}
	tx, err := s.begin()
	if err != nil {
		return rec, err
	}
	defer tx.Rollback()

	var other string
	err = tx.QueryRow("SELECT repository FROM ofr_factories WHERE factory=$1 AND repository<>$2", rec.Factory, rec.Repository).Scan(&other)
	if err == nil {
		return rec, Conflict
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return rec, err
	}
	if _, err = tx.Exec("INSERT INTO ofr_snapshots VALUES($1,$2) ON CONFLICT DO NOTHING", rec.Digest, string(snapshot)); err != nil {
		return rec, err
	}
	_, err = tx.Exec(`INSERT INTO ofr_factories VALUES($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT(repository) DO UPDATE SET
			factory=excluded.factory,ref=excluded.ref,revision=excluded.revision,
			digest=excluded.digest,subdir=excluded.subdir,enabled=excluded.enabled,updated=excluded.updated`,
		rec.Repository, rec.Factory, rec.Ref, rec.Revision, rec.Digest, rec.Subdir, enabled, rec.Updated)
	if err != nil {
		return rec, err
	}
	if _, err = tx.Exec("INSERT INTO ofr_factory_events VALUES($1,$2,$3,$4,$5,$6)",
		rec.Repository, rec.Updated, actorOf(w), "sync", rec.Revision, rec.Digest); err != nil {
		return rec, err
	}
	if err = saveReceipt(tx, s.Scope, w, rec); err != nil {
		return rec, err
	}
	return rec, tx.Commit()
}

func (s *Store) GetFactory(key string) (FactoryRecord, []byte, error) {
	var rec FactoryRecord
	var enabled int
	var def string
	err := s.DB.QueryRow(`SELECT f.repository,f.factory,f.ref,f.revision,f.digest,f.subdir,f.enabled,f.updated,s.definition
		FROM ofr_factories f JOIN ofr_snapshots s ON f.digest=s.digest
		WHERE f.repository=$1 OR f.factory=$1`, key).Scan(
		&rec.Repository, &rec.Factory, &rec.Ref, &rec.Revision, &rec.Digest, &rec.Subdir, &enabled, &rec.Updated, &def)
	if err != nil {
		return rec, nil, err
	}
	rec.Enabled = enabled != 0
	return rec, []byte(def), nil
}

func (s *Store) ListFactories(onlyEnabled bool) ([]FactoryRecord, error) {
	q := "SELECT repository,factory,ref,revision,digest,subdir,enabled,updated FROM ofr_factories"
	if onlyEnabled {
		q += " WHERE enabled=1"
	}
	q += " ORDER BY repository"
	rows, err := s.DB.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []FactoryRecord{}
	for rows.Next() {
		var rec FactoryRecord
		var enabled int
		if err = rows.Scan(&rec.Repository, &rec.Factory, &rec.Ref, &rec.Revision, &rec.Digest, &rec.Subdir, &enabled, &rec.Updated); err != nil {
			return nil, err
		}
		rec.Enabled = enabled != 0
		list = append(list, rec)
	}
	return list, rows.Err()
}

func (s *Store) LoadEnabledFactories() ([]FactoryRecord, [][]byte, error) {
	rows, err := s.DB.Query(`SELECT f.repository,f.factory,f.ref,f.revision,f.digest,f.subdir,f.enabled,f.updated,s.definition
		FROM ofr_factories f JOIN ofr_snapshots s ON f.digest=s.digest
		WHERE f.enabled=1 ORDER BY f.repository`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var recs []FactoryRecord
	var defs [][]byte
	for rows.Next() {
		var rec FactoryRecord
		var enabled int
		var def string
		if err = rows.Scan(&rec.Repository, &rec.Factory, &rec.Ref, &rec.Revision, &rec.Digest, &rec.Subdir, &enabled, &rec.Updated, &def); err != nil {
			return nil, nil, err
		}
		rec.Enabled = enabled != 0
		recs = append(recs, rec)
		defs = append(defs, []byte(def))
	}
	return recs, defs, rows.Err()
}

func (s *Store) DisableFactory(key string, w *Write) (FactoryRecord, error) {
	var rec FactoryRecord
	var enabled int
	tx, err := s.begin()
	if err != nil {
		return rec, err
	}
	defer tx.Rollback()
	err = tx.QueryRow(`SELECT repository,factory,ref,revision,digest,subdir,enabled,updated
		FROM ofr_factories WHERE repository=$1 OR factory=$1`, key).Scan(
		&rec.Repository, &rec.Factory, &rec.Ref, &rec.Revision, &rec.Digest, &rec.Subdir, &enabled, &rec.Updated)
	if err != nil {
		return rec, err
	}
	rec.Enabled = false
	rec.Updated = time.Now().UTC().Format(time.RFC3339Nano)
	if _, err = tx.Exec("UPDATE ofr_factories SET enabled=0,updated=$1 WHERE repository=$2", rec.Updated, rec.Repository); err != nil {
		return rec, err
	}
	if _, err = tx.Exec("INSERT INTO ofr_factory_events VALUES($1,$2,$3,$4,$5,$6)",
		rec.Repository, rec.Updated, actorOf(w), "disable", rec.Revision, rec.Digest); err != nil {
		return rec, err
	}
	if err = saveReceipt(tx, s.Scope, w, rec); err != nil {
		return rec, err
	}
	return rec, tx.Commit()
}

func (s *Store) FactoryEvents(repository string) ([]FactoryEvent, error) {
	rows, err := s.DB.Query("SELECT repository,at,actor,action,revision,digest FROM ofr_factory_events WHERE repository=$1 ORDER BY at", repository)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []FactoryEvent{}
	for rows.Next() {
		var ev FactoryEvent
		if err = rows.Scan(&ev.Repository, &ev.At, &ev.Actor, &ev.Action, &ev.Revision, &ev.Digest); err != nil {
			return nil, err
		}
		list = append(list, ev)
	}
	return list, rows.Err()
}
