import { describe, expect, it } from 'vitest';
import type { MatchSummary } from '../api/client';
import { chapterLabel, difficultyLabel, heroLabel, runLabel } from './runs';

describe('heroLabel', () => {
  it('uses the name, then the slot, then says it is unknown', () => {
    expect(heroLabel({ heroName: 'Geppetto', heroSlot: 6 })).toBe('Geppetto');
    expect(heroLabel({ heroName: null, heroSlot: 0 })).toBe('Hero 0');
    expect(heroLabel({ heroName: null, heroSlot: null })).toBe('Unknown hero');
  });
});

describe('difficultyLabel', () => {
  it('names the known difficulties and shows any other as its number', () => {
    expect(difficultyLabel(3)).toBe('Nightmare');
    expect(difficultyLabel(1)).toBe('Twilight');
    expect(difficultyLabel(4)).toBe('Difficulty 4');
    expect(difficultyLabel(null)).toBeNull();
  });
});

describe('chapterLabel', () => {
  it('joins what is known', () => {
    expect(chapterLabel({ chapter: 2, levelName: 'Storm Island' })).toBe('2 · Storm Island');
    expect(chapterLabel({ chapter: 2, levelName: null })).toBe('2');
    expect(chapterLabel({ chapter: null, levelName: null })).toBeNull();
  });
});

describe('runLabel', () => {
  it('says a run is waiting only while it is', () => {
    const row = { heroName: null, heroSlot: null } as MatchSummary;
    expect(runLabel({ ...row, enrichmentState: 'pending' })).toBe('Waiting for the result');
    expect(runLabel({ ...row, enrichmentState: 'failed' })).toBe('Unknown hero');
  });
});
