package store

import (
	"database/sql"
	"errors"

	failed "github.com/ghokun/coyote/error"
	"github.com/ghokun/coyote/internal/api"
	_ "modernc.org/sqlite"
)

// WriteDSN opens path read-write for the daemon's single writer. WAL lets the
// API read the store while the writer is inserting; busy_timeout makes any
// remaining lock contention wait instead of failing with SQLITE_BUSY.
func WriteDSN(path string) string {
	return path + "?_txlock=exclusive&mode=rwc&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
}

// ReadDSN opens path read-only for the API.
func ReadDSN(path string) string {
	return path + "?mode=ro&_pragma=busy_timeout(5000)"
}

// SidecarFiles lists the WAL files SQLite keeps next to a store.
func SidecarFiles(path string) []string { return []string{path + "-wal", path + "-shm"} }

const schema = `CREATE TABLE IF NOT EXISTS event
(
  "id"             INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
  "timestamp"      TIMESTAMP DEFAULT (DATETIME(CURRENT_TIMESTAMP, 'localtime')),
  "exchange"       TEXT,
  "routing_key"    TEXT,
  "correlation_id" TEXT,
  "reply_to"       TEXT,
  "headers"        TEXT,
  "body"           TEXT
);
CREATE INDEX IF NOT EXISTS event_timestamp ON event("timestamp");`

const insertSQL = `INSERT INTO event(exchange, routing_key, correlation_id, reply_to, headers, body)
VALUES (?, ?, ?, ?, ?, ?)`

// Store is a thin wrapper around a per-task SQLite event DB.
// All methods return errors — callers (daemon tasks) must propagate them to
// the supervisor instead of calling log.Fatal.
type Store struct {
	db     *sql.DB
	insert *sql.Stmt
}

// Open creates/opens path (mode=rwc) and ensures the schema.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", WriteDSN(path))
	if err != nil {
		return nil, failed.Because("failed to open store:", err)
	}
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, failed.Because("failed to create event table:", err)
	}
	insert, err := db.Prepare(insertSQL)
	if err != nil {
		_ = db.Close()
		return nil, failed.Because("failed to prepare insert:", err)
	}
	return &Store{db: db, insert: insert}, nil
}

// Insert records one message.
func (s *Store) Insert(exchange, routingKey, correlationID, replyTo, headers, body string) error {
	if s == nil || s.insert == nil {
		return failed.Because("store is not open", nil)
	}
	if _, err := s.insert.Exec(exchange, routingKey, correlationID, replyTo, headers, body); err != nil {
		return failed.Because("failed to insert event:", err)
	}
	return nil
}

// Query returns the filtered total count plus one page (id ascending).
// Every non-empty filter field is a case-sensitive substring match (INSTR,
// so there are no LIKE wildcard surprises); fields combine with AND.
func (s *Store) Query(q api.MessagesQuery) (total int, msgs []api.Message, err error) {
	limit, offset := q.Limit, q.Offset
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	if offset < 0 {
		offset = 0
	}
	where, args := filterWhere(q.Filter)
	countSQL := `SELECT COUNT(*) FROM event` + where
	if err := s.db.QueryRow(countSQL, args...).Scan(&total); err != nil {
		return 0, nil, failed.Because("failed to count events:", err)
	}
	pageSQL := selectCols + where + ` ORDER BY id ASC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := s.db.Query(pageSQL, args...)
	if err != nil {
		return 0, nil, failed.Because("failed to query events:", err)
	}
	defer func() { _ = rows.Close() }()
	msgs = []api.Message{}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return 0, nil, err
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return 0, nil, failed.Because("failed to iterate events:", err)
	}
	return total, msgs, nil
}

const selectCols = `SELECT id, timestamp, exchange, routing_key, correlation_id, reply_to, headers, body FROM event`

type scanner interface{ Scan(dest ...any) error }

func scanMessage(sc scanner) (api.Message, error) {
	var m api.Message
	var ts, ex, rk, cid, rt, hd, body sql.NullString
	if err := sc.Scan(&m.ID, &ts, &ex, &rk, &cid, &rt, &hd, &body); err != nil {
		return api.Message{}, failed.Because("failed to scan event:", err)
	}
	m.Timestamp, m.Exchange, m.RoutingKey = ts.String, ex.String, rk.String
	m.CorrelationID, m.ReplyTo, m.Headers, m.Body = cid.String, rt.String, hd.String, body.String
	return m, nil
}

// Get returns one message by id, or api.ErrMessageNotFound.
func (s *Store) Get(id int64) (api.Message, error) {
	row := s.db.QueryRow(selectCols+` WHERE id = ?`, id)
	m, err := scanMessage(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return api.Message{}, api.ErrMessageNotFound(id)
		}
		return api.Message{}, err
	}
	return m, nil
}

// HasIndex reports whether the named index exists (used by tests).
func (s *Store) HasIndex(name string) bool {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, name).Scan(&n)
	return err == nil && n > 0
}

func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	if s.insert != nil {
		_ = s.insert.Close()
	}
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

// filterWhere builds a parameterized WHERE clause for the filter.
// INSTR gives literal, case-sensitive substring matching with no wildcard
// escaping concerns (unlike LIKE).
func filterWhere(f api.MessageFilter) (string, []any) {
	var conds []string
	var args []any
	add := func(col, val string) {
		if val != "" {
			conds = append(conds, "INSTR("+col+", ?) > 0")
			args = append(args, val)
		}
	}
	add("exchange", f.Exchange)
	add("routing_key", f.RoutingKey)
	add("correlation_id", f.CorrelationID)
	add("reply_to", f.ReplyTo)
	add("headers", f.Headers)
	add("body", f.Body)
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + joinConds(conds), args
}

func joinConds(conds []string) string {
	out := conds[0]
	for _, c := range conds[1:] {
		out += " AND " + c
	}
	return out
}

// QueryFile is a convenience for the daemon: open read-only, query, close.
func QueryFile(path string, q api.MessagesQuery) (int, []api.Message, error) {
	db, err := sql.Open("sqlite", ReadDSN(path))
	if err != nil {
		return 0, nil, failed.Because("failed to open store for reading:", err)
	}
	defer func() { _ = db.Close() }()
	s := &Store{db: db}
	return s.Query(q)
}

// GetFile is a convenience for the daemon: open read-only, fetch one, close.
func GetFile(path string, id int64) (api.Message, error) {
	db, err := sql.Open("sqlite", ReadDSN(path))
	if err != nil {
		return api.Message{}, failed.Because("failed to open store for reading:", err)
	}
	defer func() { _ = db.Close() }()
	return (&Store{db: db}).Get(id)
}
