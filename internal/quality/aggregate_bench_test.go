package quality

import "testing"

func benchWays() ScoredWays {
	ways := make(ScoredWays, 50)
	for i := range ways {
		segs := make([]ScoredSegment, 40)
		for j := range segs {
			segs[j] = ScoredSegment{Tier: j % 3, Length: 50}
		}
		ways[i] = ScoredWay{WayID: int64(i + 1), Segments: segs}
	}
	return ways
}

func BenchmarkFlattenWaySegments(b *testing.B) {
	ways := benchWays()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		FlattenWaySegments(ways)
	}
}

func BenchmarkSplitAtStraightGaps(b *testing.B) {
	ways := benchWays()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		SplitAtStraightGaps(ways, StraightGapSplitM)
	}
}
