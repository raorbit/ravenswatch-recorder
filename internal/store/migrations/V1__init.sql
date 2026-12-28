-- V1: the initial schema. Forward-only, keyed on PRAGMA user_version.
--
-- A row of matches is one recording of a run. run_id is the run's seed. It isn't unique, because one
-- run can give several recordings: an OBS restart mid-run starts a new file and a new row.
-- hero is the id the save knows a hero by. Its name is a setting, so naming a hero names it in every
-- recording at once. enrichment_state says whether the hero and result are known yet: pending until
-- the save written after the run is read, then enriched, or failed if no save told. adopted marks a
-- stray file taken in after a crash, about which nothing is known.

CREATE TABLE matches (
  id                     INTEGER PRIMARY KEY,
  run_id                 INTEGER,
  record_kind            TEXT NOT NULL DEFAULT 'match',
  enrichment_state       TEXT NOT NULL DEFAULT 'pending',
  hero                   TEXT,
  hero_slot              INTEGER,
  result                 TEXT,
  difficulty             INTEGER,
  level                  TEXT,
  chapter                INTEGER,
  duration_s             INTEGER,
  record_started_wall_ms INTEGER,
  played_at              INTEGER,
  video_path             TEXT,
  thumb_path             TEXT,
  file_size_bytes        INTEGER,
  starred                INTEGER NOT NULL DEFAULT 0,
  created_at             INTEGER NOT NULL
);

CREATE INDEX idx_matches_run_id ON matches(run_id);

CREATE TABLE markers (
  id             INTEGER PRIMARY KEY,
  match_id       INTEGER NOT NULL REFERENCES matches(id) ON DELETE CASCADE,
  type           TEXT NOT NULL,
  video_offset_s REAL NOT NULL,
  game_clock     INTEGER,
  label          TEXT,
  source         TEXT NOT NULL DEFAULT 'log'
);

CREATE INDEX idx_markers_match ON markers(match_id);

CREATE TABLE pauses (
  id         INTEGER PRIMARY KEY,
  match_id   INTEGER NOT NULL REFERENCES matches(id) ON DELETE CASCADE,
  start_wall INTEGER NOT NULL,
  end_wall   INTEGER
);

CREATE INDEX idx_pauses_match ON pauses(match_id);

-- The recording in progress, enough of it to finish the job after a crash.
CREATE TABLE recording_session (
  session_id               TEXT PRIMARY KEY,
  surrogate_id             TEXT NOT NULL,
  state                    TEXT NOT NULL,
  run_id                   INTEGER,
  level                    TEXT,
  chapter                  INTEGER,
  record_confirmed_wall_ms INTEGER NOT NULL,
  record_started_wall_ms   INTEGER NOT NULL,
  last_frame_wall_ms       INTEGER,
  last_game_state          TEXT,
  video_path               TEXT,
  thumb_path               TEXT,
  opened_at                INTEGER NOT NULL,
  updated_at               INTEGER NOT NULL
);

CREATE INDEX idx_recording_session_state ON recording_session(state);

CREATE TABLE recording_event (
  id           INTEGER PRIMARY KEY,
  session_id   TEXT NOT NULL REFERENCES recording_session(session_id) ON DELETE CASCADE,
  type         TEXT NOT NULL,
  wall_ms      INTEGER NOT NULL,
  game_clock   INTEGER,
  payload_json TEXT,
  created_at   INTEGER NOT NULL
);

CREATE INDEX idx_recording_event_session ON recording_event(session_id, id);

-- Highlight clips cut out of a recording, each into its own file. generation_started_at anchors the
-- cutoff for a clip whose render died, which created_at can't: a clip can wait long in the queue.
CREATE TABLE clips (
  id                    INTEGER PRIMARY KEY,
  parent_match_id       INTEGER NOT NULL REFERENCES matches(id) ON DELETE CASCADE,
  kind                  TEXT NOT NULL,
  trigger_reason        TEXT,
  start_offset_s        REAL NOT NULL,
  end_offset_s          REAL NOT NULL,
  label                 TEXT,
  video_path            TEXT,
  thumb_path            TEXT,
  file_size_bytes       INTEGER,
  status                TEXT NOT NULL DEFAULT 'pending',
  error                 TEXT,
  created_at            INTEGER NOT NULL,
  starred               INTEGER NOT NULL DEFAULT 0,
  generation_started_at INTEGER
);

CREATE INDEX idx_clips_parent ON clips(parent_match_id);

PRAGMA user_version = 1;
