import { describe, expect, it } from 'vitest';
import type { MatchSummary } from '../api/client';
import { BUCKET_LABELS, matchesBucket, type Bucket } from './buckets';

const run = (over: Partial<MatchSummary>): MatchSummary =>
  ({ recordKind: 'match', enrichmentState: 'enriched', starred: false, ...over }) as MatchSummary;

const bucketsOf = (match: MatchSummary): Bucket[] =>
  (Object.keys(BUCKET_LABELS) as Bucket[]).filter((b) => matchesBucket(match, b));

describe('matchesBucket', () => {
  it('lists every run under Runs, and again where it also belongs', () => {
    expect(bucketsOf(run({}))).toEqual(['runs']);
    expect(bucketsOf(run({ starred: true }))).toEqual(['runs', 'starred']);
    for (const enrichmentState of ['pending', 'failed', 'adopted']) {
      expect(bucketsOf(run({ enrichmentState }))).toEqual(['runs', 'unsorted']);
    }
  });
});
