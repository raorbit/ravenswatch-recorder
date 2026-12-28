import type { MatchSummary } from '../api/client';

// The library buckets the sidebar lists. They mirror the core's (internal/store/buckets.go) and are not
// a partition: a starred run is under Runs too.
export type Bucket = 'runs' | 'starred' | 'unsorted' | 'clips';

export const BUCKET_LABELS: Record<Bucket, string> = {
  runs: 'Runs',
  starred: 'Starred',
  unsorted: 'No result',
  clips: 'Clips',
};

const isRun = (match: MatchSummary): boolean => match.recordKind === 'match';

const BUCKET_PREDICATES: Record<Bucket, (match: MatchSummary) => boolean> = {
  runs: isRun,
  starred: (match) => isRun(match) && match.starred,
  unsorted: (match) => isRun(match) && match.enrichmentState !== 'enriched',
  // Clips have a table of their own (see ClipTable), so no run is one.
  clips: () => false,
};

export function matchesBucket(match: MatchSummary, bucket: Bucket): boolean {
  return BUCKET_PREDICATES[bucket](match);
}
