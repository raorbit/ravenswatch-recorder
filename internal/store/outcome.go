package store

import (
	"context"
	"fmt"
)

// Outcome is what the save tells about a run once it is over.
type Outcome struct {
	Hero       string
	HeroSlot   *int
	Result     string // "win", "loss", or blank when the game counted neither
	Difficulty *int
}

// ApplyOutcome writes a run's outcome to its recordings and returns the rows changed. A run split by
// an OBS restart has several, and each gets it. One that already has its outcome is left alone, so
// applying it again is harmless.
func (s *Store) ApplyOutcome(ctx context.Context, runID int64, o Outcome) (int64, error) {
	result, err := s.writer.ExecContext(ctx, `UPDATE matches
		SET hero = ?, hero_slot = ?, result = ?, difficulty = ?, enrichment_state = 'enriched'
		WHERE run_id = ? AND enrichment_state IN ('pending', 'failed')`,
		nullableString(o.Hero), nullableInt(o.HeroSlot), nullableString(o.Result), nullableInt(o.Difficulty), runID)
	if err != nil {
		return 0, fmt.Errorf("apply the outcome of run %d: %w", runID, err)
	}
	return result.RowsAffected()
}

// GiveUpOnOutcomes marks every recording still waiting for its outcome as failed, except those of the
// run keepRunID, and returns the rows changed. An outcome is read by comparing the save from before a
// run with the one after it, so once a later run has begun it can't be told any more.
func (s *Store) GiveUpOnOutcomes(ctx context.Context, keepRunID int64) (int64, error) {
	result, err := s.writer.ExecContext(ctx, `UPDATE matches SET enrichment_state = 'failed'
		WHERE enrichment_state = 'pending' AND (run_id IS NULL OR run_id <> ?)`, keepRunID)
	if err != nil {
		return 0, fmt.Errorf("give up on the outcomes still missing: %w", err)
	}
	return result.RowsAffected()
}

// HeroSlots returns the slot each hero in the library was last played in.
func (s *Store) HeroSlots(ctx context.Context) (map[string]int, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT hero, hero_slot FROM matches
		WHERE hero IS NOT NULL AND hero_slot IS NOT NULL ORDER BY COALESCE(played_at, created_at) ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("query the hero slots: %w", err)
	}
	defer rows.Close()
	slots := map[string]int{}
	for rows.Next() {
		var hero string
		var slot int
		if err := rows.Scan(&hero, &slot); err != nil {
			return nil, fmt.Errorf("read a hero slot: %w", err)
		}
		slots[hero] = slot
	}
	return slots, rows.Err()
}
