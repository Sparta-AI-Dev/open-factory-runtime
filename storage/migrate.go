package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

// ImportV1 verifies an offline v1 snapshot. A nil destination is a dry run.
// Legacy work has no verifiable dispatch or approval identity. Never schedule it.
func ImportV1(ctx context.Context, state, art Config, scope string, dst *Store) (map[string]int, error) {
	db, e := connect(state, false, true)
	if e != nil {
		return nil, e
	}
	defer db.Close()
	var version int
	if e = db.QueryRow("SELECT MAX(version) FROM ofr_schema").Scan(&version); e != nil || version != 1 {
		return nil, errors.New("source must be an existing schema v1 store")
	}
	src := Store{DB: db, Scope: scope, Artifacts: art}
	var tx *sql.Tx
	if dst != nil {
		tx, e = dst.begin()
		if e != nil {
			return nil, e
		}
		defer tx.Rollback()
		var n int
		if e = tx.QueryRow("SELECT COUNT(*) FROM ofr_runs WHERE scope=$1", scope).Scan(&n); e != nil {
			return nil, e
		}
		if n != 0 {
			return nil, errors.New("migration destination must have an empty factory scope")
		}
	}
	counts := map[string]int{"runs": 0}
	rows, e := db.QueryContext(ctx, "SELECT id,delivery,data,status FROM ofr_runs WHERE scope=$1", scope)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw, status string
		var delivery sql.NullString
		if e = rows.Scan(&id, &delivery, &raw, &status); e != nil {
			return nil, e
		}
		var r Run
		if json.Unmarshal([]byte(raw), &r) != nil || r.ID != id || r.Factory != scope || r.Status != status {
			return nil, fmt.Errorf("invalid v1 run %s", id)
		}
		counts["runs"]++
		counts[status]++
		for i, ref := range r.Artifacts {
			data, err := src.Read(ctx, id, ref)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", id, err)
			}
			if dst != nil {
				name := filepath.Base(ref)[65:]
				copied, err := dst.Put(ctx, id, name, data)
				if err != nil {
					return nil, err
				}
				if _, err = dst.Read(ctx, id, copied); err != nil {
					return nil, err
				}
				r.Artifacts[i] = copied
			}
			counts["artifacts"]++
		}
		if dst == nil {
			continue
		}
		switch status {
		case "completed", "failed", "cancelled":
		default:
			r.Status = "abandoned"
			r.Error = "archived v1 " + status + " run"
		}
		if len(r.Patch) > 0 {
			r.PatchRef, e = dst.Put(ctx, id, "changes.patch", r.Patch)
			if e != nil {
				return nil, e
			}
			if _, e = dst.Read(ctx, id, r.PatchRef); e != nil {
				return nil, e
			}
		}
		r.Version++
		r.Updated = time.Now().UTC().Format(time.RFC3339Nano)
		r.Write = &Write{Actor: "offline migration", Decision: "v1 " + status}
		if _, e = tx.Exec("INSERT INTO ofr_runs VALUES($1,$2,$3,$4,$5,$6,$7,0,$8)", id, scope, delivery, r.Status, r.Version, r.Updated, r.Digest, cursor(&r)); e != nil {
			return nil, e
		}
		if _, e = tx.Exec("INSERT INTO ofr_inputs VALUES($1,$2)", id, r.Prompt); e != nil {
			return nil, e
		}
		if e = record(tx, dst.Scope, &r, "", ""); e != nil {
			return nil, e
		}
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	rows.Close()
	if dst == nil {
		return counts, nil
	}
	events, e := db.QueryContext(ctx, "SELECT run,e.version,at,e.status FROM ofr_events e JOIN ofr_runs r ON r.id=e.run WHERE r.scope=$1", scope)
	if e != nil {
		return nil, e
	}
	defer events.Close()
	for events.Next() {
		var run, at, status string
		var v int
		if e = events.Scan(&run, &v, &at, &status); e != nil {
			return nil, e
		}
		if _, e = tx.Exec("INSERT INTO ofr_events VALUES($1,$2,$3,$4,'legacy','','','')", run, v, at, status); e != nil {
			return nil, e
		}
	}
	if e = events.Err(); e != nil {
		return nil, e
	}
	return counts, tx.Commit()
}
