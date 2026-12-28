// How a run is described to people: its hero, difficulty and chapter. Pure, so it can be unit-tested.
import type { MatchSummary } from '../api/client';

type Hero = Pick<MatchSummary, 'heroName' | 'heroSlot'>;

// The hero's name, or the slot it was picked from until someone names it. The core sends the name.
export function heroLabel({ heroName, heroSlot }: Hero): string {
  if (heroName !== null) return heroName;
  return heroSlot !== null ? `Hero ${heroSlot}` : 'Unknown hero';
}

// The save counts difficulties from 0. One a later update adds shows as its number.
const DIFFICULTIES: Record<number, string> = {
  0: 'Adventure',
  1: 'Twilight',
  2: 'Darkness',
  3: 'Nightmare',
};

export function difficultyLabel(difficulty: number | null): string | null {
  if (difficulty === null) return null;
  return DIFFICULTIES[difficulty] ?? `Difficulty ${difficulty}`;
}

// The last chapter reached, e.g. "2 · Storm Island".
export function chapterLabel({
  chapter,
  levelName,
}: Pick<MatchSummary, 'chapter' | 'levelName'>): string | null {
  if (chapter === null) return levelName;
  return levelName === null ? String(chapter) : `${chapter} · ${levelName}`;
}

// The hero stays unknown until the game saves, a few seconds to a few minutes after the run.
export function runLabel(match: MatchSummary): string {
  if (match.enrichmentState === 'pending') return 'Waiting for the result';
  return heroLabel(match);
}
