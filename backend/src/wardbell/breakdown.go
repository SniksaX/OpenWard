package wardbell

// FamilyBreakdown is one contributing family in a dry-run or replay report.
type FamilyBreakdown struct {
	ID      string            `json:"id,omitempty"`
	Name    string            `json:"name,omitempty"`
	X       float64           `json:"x"`
	Score   float64           `json:"score"`
	Signals []SignalBreakdown `json:"signals,omitempty"`
}

// SignalBreakdown is one contributing observation. It carries only IDs and
// numbers, never a peer name or IP.
type SignalBreakdown struct {
	ID             string  `json:"id"`
	Value          float64 `json:"value"`
	BaselineMedian float64 `json:"baseline_median"`
	Idf            float64 `json:"idf"`
	Intensity      float64 `json:"intensity"`
	IDFNorm        float64 `json:"idf_norm"`
	Group          string  `json:"group"`
	// X is the contribution of this observation. It is internal to the
	// decision log and is not part of the nested dry-run JSON.
	X float64 `json:"-"`
}

// ContributingBreakdown lists the families and observations that actually
// contributed to the score: families with x > 0 and signals with a positive
// idf_norm * intensity. Raw observations are paired with scored signals in the
// scorer's deterministic order. It is shared by "wardbell once" and the replay
// report so both show the same breakdown.
func ContributingBreakdown(window Window, output Output) []FamilyBreakdown {
	observations := SortedObservations(window)
	families := make([]FamilyBreakdown, 0, len(output.Families))
	for _, family := range output.Families {
		if family.X <= 0 {
			continue
		}
		entry := FamilyBreakdown{ID: family.ID, Name: family.ID, X: family.X, Score: family.Score}
		index := make(map[string]int, len(family.Signals))
		for _, scored := range family.Signals {
			raws := observations[scored.ID]
			position := index[scored.ID]
			raw := Signal{}
			if position < len(raws) {
				raw = raws[position]
				index[scored.ID] = position + 1
			}
			if scored.IDFNorm*scored.Intensity <= 0 {
				continue
			}
			entry.Signals = append(entry.Signals, SignalBreakdown{
				ID:             scored.ID,
				Value:          raw.Value,
				BaselineMedian: raw.BaselineMedian,
				Idf:            scored.Idf,
				Intensity:      scored.Intensity,
				IDFNorm:        scored.IDFNorm,
				Group:          scored.Group,
				X:              scored.X,
			})
		}
		if len(entry.Signals) == 0 {
			continue
		}
		families = append(families, entry)
	}
	return families
}
