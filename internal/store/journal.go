package store

import (
	"context"
	"database/sql"
	"fmt"
)

// The journal is the durable record of a recording in progress. A row exists from the moment OBS
// confirms the start until a finalize or crash recovery deletes it, so every surviving row is
// unfinished. Nothing ever marks one complete.

// Session is one row of recording_session.
type Session struct {
	SessionID             string
	SurrogateID           string
	State                 string
	RunID                 *int64
	Level                 string
	Chapter               *int
	RecordConfirmedWallMs int64
	RecordStartedWallMs   int64
	LastFrameWallMs       *int64
	LastGameState         string
	VideoPath             string
	ThumbPath             string
	OpenedAt              int64
	UpdatedAt             int64
}

// Snapshot is the part of a session that changes as a recording runs.
type Snapshot struct {
	State           string
	RunID           *int64
	Level           string
	Chapter         *int
	LastFrameWallMs *int64
	LastGameState   string
	VideoPath       string
	ThumbPath       string
	UpdatedAt       int64
}

// Event is one journaled event of a session.
type Event struct {
	Type        string
	WallMs      int64
	GameClock   *int
	PayloadJSON string
	CreatedAt   int64
}

// EventRow is an Event as stored.
type EventRow struct {
	ID        int64
	SessionID string
	Event
}

const sessionColumns = `session_id, surrogate_id, state, run_id, level, chapter,
	record_confirmed_wall_ms, record_started_wall_ms, last_frame_wall_ms,
	last_game_state, video_path, thumb_path,
	opened_at, updated_at`

// OpenSession writes the journal row for a recording that just started.
func (s *Store) OpenSession(ctx context.Context, row Session) error {
	_, err := s.writer.ExecContext(ctx, `INSERT INTO recording_session (`+sessionColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		row.SessionID, row.SurrogateID, row.State, nullableInt64(row.RunID), nullableString(row.Level), nullableInt(row.Chapter),
		row.RecordConfirmedWallMs, row.RecordStartedWallMs, nullableInt64(row.LastFrameWallMs),
		nullableString(row.LastGameState),
		nullableString(row.VideoPath), nullableString(row.ThumbPath), row.OpenedAt, row.UpdatedAt)
	if err != nil {
		return fmt.Errorf("open recording session %s: %w", row.SessionID, err)
	}
	return nil
}

// UpdateSnapshot rewrites a session's mutable fields and returns the rows changed.
func (s *Store) UpdateSnapshot(ctx context.Context, sessionID string, snapshot Snapshot) (int64, error) {
	result, err := s.writer.ExecContext(ctx, `UPDATE recording_session SET
			state = ?, run_id = ?, level = ?, chapter = ?, last_frame_wall_ms = ?,
			last_game_state = ?,
			video_path = ?, thumb_path = ?, updated_at = ?
		WHERE session_id = ?`,
		snapshot.State, nullableInt64(snapshot.RunID), nullableString(snapshot.Level), nullableInt(snapshot.Chapter),
		nullableInt64(snapshot.LastFrameWallMs), nullableString(snapshot.LastGameState),
		nullableString(snapshot.VideoPath), nullableString(snapshot.ThumbPath), snapshot.UpdatedAt, sessionID)
	if err != nil {
		return 0, fmt.Errorf("update recording session %s: %w", sessionID, err)
	}
	return result.RowsAffected()
}

// AppendEvent adds an event to a session and returns its id.
func (s *Store) AppendEvent(ctx context.Context, sessionID string, event Event) (int64, error) {
	result, err := s.writer.ExecContext(ctx, `INSERT INTO recording_event
			(session_id, type, wall_ms, game_clock, payload_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		sessionID, event.Type, event.WallMs, nullableInt(event.GameClock), nullableString(event.PayloadJSON), event.CreatedAt)
	if err != nil {
		return 0, fmt.Errorf("append a recording event for %s: %w", sessionID, err)
	}
	return result.LastInsertId()
}

// FindUnfinished returns every journaled session, oldest first.
func (s *Store) FindUnfinished(ctx context.Context) ([]Session, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT `+sessionColumns+` FROM recording_session ORDER BY opened_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("query unfinished recording sessions: %w", err)
	}
	defer rows.Close()

	var out []Session
	for rows.Next() {
		session, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("read an unfinished recording session: %w", err)
		}
		out = append(out, session)
	}
	return out, rows.Err()
}

func scanSession(rows *sql.Rows) (Session, error) {
	var (
		out                                        Session
		level, lastGameState, videoPath, thumbPath sql.NullString
		runID, chapter, lastFrameWallMs            sql.NullInt64
	)
	err := rows.Scan(&out.SessionID, &out.SurrogateID, &out.State, &runID, &level, &chapter,
		&out.RecordConfirmedWallMs, &out.RecordStartedWallMs, &lastFrameWallMs,
		&lastGameState, &videoPath, &thumbPath,
		&out.OpenedAt, &out.UpdatedAt)
	if err != nil {
		return Session{}, err
	}
	out.RunID = int64OrNil(runID)
	out.Level = level.String
	out.Chapter = intOrNil(chapter)
	out.LastFrameWallMs = int64OrNil(lastFrameWallMs)
	out.LastGameState = lastGameState.String
	out.VideoPath = videoPath.String
	out.ThumbPath = thumbPath.String
	return out, nil
}

// FindEvents returns a session's events in the order they were appended.
func (s *Store) FindEvents(ctx context.Context, sessionID string) ([]EventRow, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT id, session_id, type, wall_ms, game_clock, payload_json, created_at
		FROM recording_event WHERE session_id = ? ORDER BY id ASC`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("query recording events for %s: %w", sessionID, err)
	}
	defer rows.Close()

	var out []EventRow
	for rows.Next() {
		var (
			row       EventRow
			gameClock sql.NullInt64
			payload   sql.NullString
		)
		if err := rows.Scan(&row.ID, &row.SessionID, &row.Type, &row.WallMs, &gameClock, &payload, &row.CreatedAt); err != nil {
			return nil, fmt.Errorf("read a recording event for %s: %w", sessionID, err)
		}
		row.GameClock = intOrNil(gameClock)
		row.PayloadJSON = payload.String
		out = append(out, row)
	}
	return out, rows.Err()
}

// DeleteSession removes a session and, by cascade, its events.
func (s *Store) DeleteSession(ctx context.Context, sessionID string) (int64, error) {
	return deleteSession(ctx, s.writer, sessionID)
}

// DeleteSession removes a session as part of the transaction.
func (t *Tx) DeleteSession(ctx context.Context, sessionID string) (int64, error) {
	return deleteSession(ctx, t.tx, sessionID)
}

func deleteSession(ctx context.Context, db dbtx, sessionID string) (int64, error) {
	result, err := db.ExecContext(ctx, `DELETE FROM recording_session WHERE session_id = ?`, sessionID)
	if err != nil {
		return 0, fmt.Errorf("delete recording session %s: %w", sessionID, err)
	}
	return result.RowsAffected()
}
