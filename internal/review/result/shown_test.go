package result

import "testing"

// A shown claim carries no "how"; it still parses and counts as shown, a claim that is not shown counts as a gap.
func TestShownClaimWithoutHowCountsAsShown(t *testing.T) {
	r := Of(Facts{Findings: `{"evidence": [{"claim": "a", "shown": true}, {"claim": "b", "shown": false, "how": "no test"}],
 "correctness": [], "push_back": [{"point": "p", "evidence": "e"}]}`})
	if r.Counts.EvidenceShown != 1 || r.Counts.EvidenceGaps != 1 || r.Counts.PushBack != 1 {
		t.Fatalf("counts = %+v", r.Counts)
	}
}
